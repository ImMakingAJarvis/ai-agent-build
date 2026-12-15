// Package host is the plugin runtime (plg-4, docs/work-board/plugins-plan.md):
// one consumer goroutine per plugin, per-delivery timeout and panic
// recovery, a per-plugin failure breaker, bindings-file reconciliation
// against the manifest, settings reload on change, and the per-plugin
// counts the /plugins endpoint renders.
//
// The broker side is a seam: Source is faked in tests and wired to
// queue.Conn by plugind (plg-5). The production Env implementation
// lands with plugind too.
package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// Source is the broker side of the host. Ensure reconciles the queue's
// bindings (bind what the manifest listens to, unbind what left it,
// using previous — the patterns remembered in the bindings file);
// Consume returns the delivery channel for queue plugin.<id> with the
// given prefetch. The channel is closed when ctx is cancelled.
type Source interface {
	Ensure(id string, patterns, previous []string) error
	Consume(ctx context.Context, id string, prefetch int) (<-chan Msg, error)
}

// Msg is one delivery from the broker. Ack accepts it; Retry hands it
// back for another attempt — the production implementation is the
// queue's retry-or-dead-letter logic (x-attempts, MaxAttempts 3, then
// dead-letter), so the host only ever sees first attempts and the
// broker owns the retry budget.
type Msg struct {
	D     plugin.Delivery
	Ack   func() error
	Retry func() error
}

// Config is everything New needs. Only Plugins and Source are
// required; the rest have safe defaults (see each field).
type Config struct {
	// Plugins are the registered plugins, in the order Status reports.
	Plugins []plugin.Plugin
	// Source is the broker seam (required).
	Source Source
	// SettingsPath is the settings.json the switches and values live in
	// (the dashboard's data dir). Empty means manifest defaults only.
	SettingsPath string
	// DataDir holds the bindings files: <DataDir>/plugins/<id>.bindings.json.
	// Empty skips bindings reconciliation.
	DataDir string
	// Disabled lists plugin ids that never run (PLUGIND_DISABLE), even
	// when the switch says on.
	Disabled []string
	// EnvFor builds the Env a plugin's Handle receives. The values
	// function resolves the plugin's stored settings on call. Nil
	// gives Handle a nil Env (fine for tests).
	EnvFor func(id string, values func() plugin.Values) plugin.Env
	// Publish sends events (the breaker's tripped notification). Nil
	// skips publishing.
	Publish func(ctx context.Context, e queue.Event) error
	// Notify DMs the owner (the breaker's tripped notification). Nil
	// skips the DM.
	Notify func(ctx context.Context, text string) error
	// Now overrides the clock (breaker window, LastEventAt). Defaults
	// to time.Now.
	Now func() time.Time
	// Logger receives host-level warnings. Defaults to a stderr logger.
	Logger *slog.Logger
}

// State values of Status.State.
const (
	StateRunning  = "running"
	StateDisabled = "disabled"
	StateTripped  = "tripped"
)

// Status is one plugin's row for the /plugins endpoint: the manifest
// declaration, the live switch state and the delivery counts.
type Status struct {
	ID          string
	Name        string
	Summary     string
	Listens     []string
	Settings    []plugin.Field
	Enabled     bool
	Values      map[string]any
	State       string // running | disabled | tripped
	Handled     int64
	Failed      int64
	Skipped     int64
	LastEventAt time.Time
	LastError   string // last failure, first 300 characters
}

// Host runs the plugins. New validates everything up front; Run does
// the bindings reconciliation, starts one consumer goroutine per
// plugin and blocks until ctx is done.
type Host struct {
	cfg Config
	now func() time.Time
	log *slog.Logger

	// mu guards settings and the settings-file stat cache.
	mu           sync.Mutex
	settings     settings.Settings
	settingsSeen bool // the settings file (or its absence) was accounted for
	settingsMod  time.Time
	settingsSize int64
	plugins      []*runtime
}

// runtime is one plugin's live state.
type runtime struct {
	p        plugin.Plugin
	m        plugin.Manifest
	br       *breaker
	cfgBytes string // JSON of the stored plugins.<id> entry at last check

	st struct {
		mu          sync.Mutex
		handled     int64
		failed      int64
		skipped     int64
		lastEventAt time.Time
		lastError   string
	}
}

// New validates every manifest (plugin.ValidateManifest) and rejects
// duplicate ids and a missing Source. It loads the settings file once
// so Status works before Run.
func New(cfg Config) (*Host, error) {
	if cfg.Source == nil {
		return nil, errors.New("host: Source is required")
	}
	seen := map[string]bool{}
	for _, p := range cfg.Plugins {
		m := p.Manifest()
		if err := plugin.ValidateManifest(m); err != nil {
			return nil, err
		}
		if seen[m.ID] {
			return nil, fmt.Errorf("host: duplicate plugin id %q", m.ID)
		}
		seen[m.ID] = true
	}
	h := &Host{cfg: cfg}
	if cfg.Now != nil {
		h.now = cfg.Now
	} else {
		h.now = time.Now
	}
	h.log = cfg.Logger
	if h.log == nil {
		h.log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	}
	if cfg.SettingsPath != "" {
		s, err := settings.Load(cfg.SettingsPath)
		if err != nil {
			return nil, fmt.Errorf("host: load settings: %w", err)
		}
		h.settings = s
		h.settingsSeen = true
		if info, err := os.Stat(cfg.SettingsPath); err == nil {
			h.settingsMod = info.ModTime()
			h.settingsSize = info.Size()
		}
	}
	for _, p := range cfg.Plugins {
		rt := &runtime{p: p, m: p.Manifest(), br: newBreaker(h.now)}
		rt.cfgBytes = pluginEntryBytes(h.settings, rt.m.ID)
		h.plugins = append(h.plugins, rt)
	}
	return h, nil
}

// Run reconciles the bindings of every plugin, starts one consumer
// goroutine per plugin (prefetch = manifest Concurrency, 0 → 1) and
// blocks until ctx is done. A bindings or Consume error fails the whole
// Run — plugind's watchdog restarts it.
func (h *Host) Run(ctx context.Context) error {
	for _, rt := range h.plugins {
		if err := h.syncBindings(rt); err != nil {
			return err
		}
	}
	for _, rt := range h.plugins {
		prefetch := rt.m.Concurrency
		if prefetch <= 0 {
			prefetch = plugin.DefaultConcurrency
		}
		ch, err := h.cfg.Source.Consume(ctx, rt.m.ID, prefetch)
		if err != nil {
			return fmt.Errorf("host: plugin %s: consume: %w", rt.m.ID, err)
		}
		go h.serve(ctx, rt, ch)
	}
	<-ctx.Done()
	return nil
}

// serve reads one plugin's deliveries, keeping at most the manifest's
// Concurrency handlers in flight (a semaphore of that size gates the
// handler goroutines).
func (h *Host) serve(ctx context.Context, rt *runtime, ch <-chan Msg) {
	prefetch := rt.m.Concurrency
	if prefetch <= 0 {
		prefetch = plugin.DefaultConcurrency
	}
	sem := make(chan struct{}, prefetch)
	var wg sync.WaitGroup
	for {
		select {
		case <-ctx.Done():
			h.drain(rt, &wg)
			return
		case m, ok := <-ch:
			if !ok {
				h.drain(rt, &wg)
				return
			}
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				h.drain(rt, &wg)
				return
			}
			wg.Add(1)
			go func(m Msg) {
				defer wg.Done()
				defer func() { <-sem }()
				h.handleOne(ctx, rt, m)
			}(m)
		}
	}
}

// drain waits for the in-flight handlers, bounded so a hung plugin
// cannot wedge the shutdown forever.
func (h *Host) drain(rt *runtime, wg *sync.WaitGroup) {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		h.log.Warn("host: drain timed out, leaving handlers running", "plugin", rt.m.ID)
	}
}

// handleOne runs the per-delivery flow of the plan: reload settings if
// the file changed, skip (ack) when the plugin is off or tripped, else
// Handle inside recover under a timeout context; ack on nil, and on
// error, panic or timeout retry and feed the breaker.
func (h *Host) handleOne(ctx context.Context, rt *runtime, m Msg) {
	h.reload()
	now := h.now()

	// Disabled (switch off, PLUGIND_DISABLE list, or tripped): the
	// delivery is consumed and dropped — enabling never replays it.
	if h.skipDelivery(rt) {
		rt.st.mu.Lock()
		rt.st.skipped++
		rt.st.lastEventAt = now
		rt.st.mu.Unlock()
		_ = m.Ack()
		return
	}

	timeout := rt.m.Timeout
	if timeout <= 0 {
		timeout = plugin.DefaultTimeout
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	err := safeHandle(dctx, rt.p, m.D, h.envFor(rt))
	if err == nil {
		rt.st.mu.Lock()
		rt.st.handled++
		rt.st.lastEventAt = now
		rt.st.mu.Unlock()
		_ = m.Ack()
		return
	}

	rt.st.mu.Lock()
	rt.st.failed++
	rt.st.lastEventAt = now
	rt.st.lastError = truncate(err.Error(), 300)
	rt.st.mu.Unlock()
	_ = m.Retry()
	if rt.br.record() { // this failure tripped the breaker
		h.trip(rt, err)
	}
}

// trip emits the breaker's exactly-once notification: one
// plugin.<id>.tripped event and one Discord DM.
func (h *Host) trip(rt *runtime, cause error) {
	h.log.Warn("plugin breaker tripped", "plugin", rt.m.ID, "error", cause)
	if h.cfg.Publish != nil {
		e := queue.PluginEvent(rt.m.ID, "tripped", map[string]any{"error": cause.Error()})
		if err := h.cfg.Publish(context.Background(), e); err != nil {
			h.log.Warn("host: publish tripped event", "plugin", rt.m.ID, "error", err)
		}
	}
	if h.cfg.Notify != nil {
		text := fmt.Sprintf("plugin %s tripped: %s", rt.m.ID, cause.Error())
		if err := h.cfg.Notify(context.Background(), text); err != nil {
			h.log.Warn("host: notify tripped", "plugin", rt.m.ID, "error", err)
		}
	}
}

// skipDelivery reports whether the delivery must be consumed and
// dropped: the plugin is in PLUGIND_DISABLE, its switch is off, or its
// breaker is tripped.
func (h *Host) skipDelivery(rt *runtime) bool {
	if slices.Contains(h.cfg.Disabled, rt.m.ID) {
		return true
	}
	if rt.br.isTripped() {
		return true
	}
	h.mu.Lock()
	stored := h.settings.Plugins[rt.m.ID].Enabled
	h.mu.Unlock()
	return !plugin.Enabled(rt.m, stored)
}

// reload re-reads settings.json when its mtime or size changed, and
// resets a plugin's breaker when its stored config entry changed (any
// byte of plugins.<id>: "Toggling the switch, or a host restart,
// resets it"). The stat check makes the per-delivery call cheap.
func (h *Host) reload() {
	if h.cfg.SettingsPath == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	info, err := os.Stat(h.cfg.SettingsPath)
	if err != nil {
		// A missing file means "defaults, no entries"; account for it
		// once so a later creation is still noticed.
		if os.IsNotExist(err) && !h.settingsSeen {
			h.settings = settings.Default()
			h.settingsSeen = true
		}
		return
	}
	if h.settingsSeen && info.ModTime().Equal(h.settingsMod) && info.Size() == h.settingsSize {
		return
	}
	s, err := settings.Load(h.cfg.SettingsPath)
	if err != nil {
		h.log.Warn("host: settings reload failed, keeping previous", "error", err)
		return
	}
	h.settings = s
	h.settingsSeen = true
	h.settingsMod = info.ModTime()
	h.settingsSize = info.Size()

	for _, rt := range h.plugins {
		b := pluginEntryBytes(s, rt.m.ID)
		if b != rt.cfgBytes {
			rt.cfgBytes = b
			rt.br.reset()
		}
	}
}

// envFor builds the Env for one delivery. The values closure resolves
// the plugin's stored settings (manifest defaults merged) at call time.
func (h *Host) envFor(rt *runtime) plugin.Env {
	if h.cfg.EnvFor == nil {
		return nil
	}
	return h.cfg.EnvFor(rt.m.ID, func() plugin.Values {
		h.mu.Lock()
		stored := h.settings.Plugins[rt.m.ID].Values
		h.mu.Unlock()
		return plugin.Resolve(rt.m, stored)
	})
}

// syncBindings reads the previous patterns from the bindings file,
// reconciles them against the manifest through the Source, and rewrites
// the file (AMQP cannot list bindings, so the file is the memory).
func (h *Host) syncBindings(rt *runtime) error {
	if h.cfg.DataDir == "" {
		return nil
	}
	dir := filepath.Join(h.cfg.DataDir, "plugins")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, rt.m.ID+".bindings.json")
	var prev bindingsFile
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &prev)
	}
	if err := h.cfg.Source.Ensure(rt.m.ID, rt.m.Listens, prev.Patterns); err != nil {
		return fmt.Errorf("host: plugin %s: ensure bindings: %w", rt.m.ID, err)
	}
	out, err := json.Marshal(bindingsFile{Patterns: rt.m.Listens})
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}

// bindingsFile is the on-disk shape of the remembered listen patterns.
type bindingsFile struct {
	Patterns []string `json:"patterns"`
}

// Status returns one row per plugin, in registration order.
func (h *Host) Status() []Status {
	out := make([]Status, 0, len(h.plugins))
	h.mu.Lock()
	s := h.settings
	h.mu.Unlock()
	for _, rt := range h.plugins {
		m := rt.m
		stored := s.Plugins[m.ID]
		enabled := plugin.Enabled(m, stored.Enabled)
		state := StateRunning
		switch {
		case rt.br.isTripped():
			state = StateTripped
		case !enabled || slices.Contains(h.cfg.Disabled, m.ID):
			state = StateDisabled
		}
		rt.st.mu.Lock()
		out = append(out, Status{
			ID:          m.ID,
			Name:        m.Name,
			Summary:     m.Summary,
			Listens:     m.Listens,
			Settings:    m.Settings,
			Enabled:     enabled,
			Values:      plugin.Resolve(m, stored.Values),
			State:       state,
			Handled:     rt.st.handled,
			Failed:      rt.st.failed,
			Skipped:     rt.st.skipped,
			LastEventAt: rt.st.lastEventAt,
			LastError:   rt.st.lastError,
		})
		rt.st.mu.Unlock()
	}
	return out
}

// safeHandle calls Handle with a recover, so one plugin's panic cannot
// kill the host (or its sibling deliveries).
func safeHandle(ctx context.Context, p plugin.Plugin, d plugin.Delivery, env plugin.Env) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return p.Handle(ctx, d, env)
}

// pluginEntryBytes serializes one plugin's stored settings entry (the
// breaker-reset comparison). An absent entry is the empty string.
func pluginEntryBytes(s settings.Settings, id string) string {
	c, ok := s.Plugins[id]
	if !ok {
		return ""
	}
	b, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	return string(b)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
