package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// fakeSource is the broker seam: it records Ensure calls and hands out
// buffered delivery channels the test pushes Msgs into.
type fakeSource struct {
	mu         sync.Mutex
	ensures    []ensureCall
	chans      map[string]chan Msg
	prefetches map[string]int
}

type ensureCall struct {
	id       string
	patterns []string
	previous []string
}

func newFakeSource() *fakeSource {
	return &fakeSource{chans: map[string]chan Msg{}, prefetches: map[string]int{}}
}

func (f *fakeSource) Ensure(id string, patterns, previous []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensures = append(f.ensures, ensureCall{id: id, patterns: patterns, previous: previous})
	return nil
}

func (f *fakeSource) Consume(_ context.Context, id string, prefetch int) (<-chan Msg, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch := make(chan Msg, 64)
	f.chans[id] = ch
	f.prefetches[id] = prefetch
	return ch, nil
}

func (f *fakeSource) send(id string, m Msg) {
	f.mu.Lock()
	ch := f.chans[id]
	f.mu.Unlock()
	if ch == nil {
		return
	}
	ch <- m
}

func (f *fakeSource) waitChan(t *testing.T, id string) {
	t.Helper()
	var found bool
	waitFor(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		_, found = f.chans[id]
		return found
	})
}

func (f *fakeSource) ensureFor(t *testing.T, id string) ensureCall {
	t.Helper()
	var call ensureCall
	var found bool
	waitFor(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, e := range f.ensures {
			if e.id == id {
				call, found = e, true
				return true
			}
		}
		return false
	})
	if !found {
		t.Fatalf("no Ensure call for plugin %q", id)
	}
	return call
}

func (f *fakeSource) prefetchFor(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.prefetches[id]
}

// testPlugin is a configurable plugin.Double.
type testPlugin struct {
	id          string
	defaultOn   bool
	concurrency int
	timeout     time.Duration
	listens     []string
	fields      []plugin.Field

	mu        sync.Mutex
	calls     []plugin.Delivery
	err       error
	panicked  bool
	block     time.Duration
	sawCancel bool
}

func (t *testPlugin) Manifest() plugin.Manifest {
	return plugin.Manifest{
		ID:             t.id,
		Name:           "Test " + t.id,
		Summary:        "a test plugin",
		Listens:        t.listens,
		DefaultEnabled: t.defaultOn,
		Concurrency:    t.concurrency,
		Timeout:        t.timeout,
		Settings:       t.fields,
	}
}

func (t *testPlugin) Handle(ctx context.Context, d plugin.Delivery, _ plugin.Env) error {
	t.mu.Lock()
	t.calls = append(t.calls, d)
	err, pan, block := t.err, t.panicked, t.block
	t.mu.Unlock()
	if block > 0 {
		select {
		case <-time.After(block):
			return err
		case <-ctx.Done():
			t.mu.Lock()
			t.sawCancel = true
			t.mu.Unlock()
			return ctx.Err()
		}
	}
	if pan {
		panic("boom-" + t.id)
	}
	return err
}

func (t *testPlugin) callCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.calls)
}

func (t *testPlugin) canceled() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.sawCancel
}

func (t *testPlugin) setErr(err error) {
	t.mu.Lock()
	t.err = err
	t.mu.Unlock()
}

// rec counts Ack/Retry calls on the fake deliveries.
type rec struct {
	acked   int32
	retried int32
}

func makeMsg(id string, r *rec) Msg {
	return Msg{
		D:     plugin.Delivery{RoutingKey: "test." + id, MessageID: id, Attempt: 1},
		Ack:   func() error { atomic.AddInt32(&r.acked, 1); return nil },
		Retry: func() error { atomic.AddInt32(&r.retried, 1); return nil },
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("condition not met within 3s")
}

// writeSettings writes a settings.json with one plugin's entry.
func writeSettings(t *testing.T, path, id string, enabled *bool, values map[string]any) {
	t.Helper()
	s := settings.Default()
	s.SetPlugin(id, enabled, values)
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func boolPtr(b bool) *bool { return &b }

// harness bundles a running host with its fakes.
type harness struct {
	h         *Host
	src       *fakeSource
	dir       string
	settings  string
	published []queue.Event
	notified  []string
	pm        sync.Mutex
}

// newHarness starts a host over dir (the tests write dir/settings.json
// and dir/plugins/ themselves, before calling it).
func newHarness(t *testing.T, plugins []plugin.Plugin, dir string, disabled ...string) *harness {
	t.Helper()
	hh := &harness{src: newFakeSource(), dir: dir, settings: filepath.Join(dir, "settings.json")}
	cfg := Config{
		Plugins:      plugins,
		Source:       hh.src,
		SettingsPath: hh.settings,
		DataDir:      dir,
		Disabled:     disabled,
		Publish: func(_ context.Context, e queue.Event) error {
			hh.pm.Lock()
			hh.published = append(hh.published, e)
			hh.pm.Unlock()
			return nil
		},
		Notify: func(_ context.Context, text string) error {
			hh.pm.Lock()
			hh.notified = append(hh.notified, text)
			hh.pm.Unlock()
			return nil
		},
	}
	h, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	hh.h = h
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- h.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("Run did not return after cancel")
		}
	})
	for _, p := range plugins {
		hh.src.waitChan(t, p.Manifest().ID)
	}
	return hh
}

func (hh *harness) publishCount() int {
	hh.pm.Lock()
	defer hh.pm.Unlock()
	return len(hh.published)
}

func (hh *harness) notifyCount() int {
	hh.pm.Lock()
	defer hh.pm.Unlock()
	return len(hh.notified)
}

func (hh *harness) status(t *testing.T, id string) Status {
	t.Helper()
	for _, s := range hh.h.Status() {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no status for plugin %q", id)
	return Status{}
}

func echoPlugin(id string, on bool) *testPlugin {
	return &testPlugin{id: id, defaultOn: on, listens: []string{"events.github.*"}}
}

// --- tests -----------------------------------------------------------

func TestDisabledPluginIsSkipped(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	writeSettings(t, path, "echo", boolPtr(false), nil)

	p := echoPlugin("echo", true) // manifest default on, stored switch off
	hh := newHarness(t, []plugin.Plugin{p}, dir)
	r := &rec{}
	hh.src.send("echo", makeMsg("m1", r))

	waitFor(t, func() bool { return hh.status(t, "echo").Skipped == 1 })
	if p.callCount() != 0 {
		t.Errorf("Handle called %d times for a disabled plugin", p.callCount())
	}
	if atomic.LoadInt32(&r.acked) != 1 {
		t.Errorf("acked = %d, want 1", r.acked)
	}
	if atomic.LoadInt32(&r.retried) != 0 {
		t.Errorf("retried = %d, want 0", r.retried)
	}
	if s := hh.status(t, "echo"); s.State != StateDisabled || s.Enabled {
		t.Errorf("state = %q enabled = %v, want disabled/false", s.State, s.Enabled)
	}
}

func TestDisableListSkips(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	writeSettings(t, path, "echo", boolPtr(true), nil)

	p := echoPlugin("echo", false)
	hh := newHarness(t, []plugin.Plugin{p}, dir, "echo") // PLUGIND_DISABLE wins
	r := &rec{}
	hh.src.send("echo", makeMsg("m1", r))

	waitFor(t, func() bool { return hh.status(t, "echo").Skipped == 1 })
	if p.callCount() != 0 {
		t.Errorf("Handle called for a disabled-list plugin")
	}
}

func TestEnableFlipAtRuntime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	writeSettings(t, path, "echo", boolPtr(false), nil)

	p := echoPlugin("echo", false)
	hh := newHarness(t, []plugin.Plugin{p}, dir)
	r := &rec{}

	hh.src.send("echo", makeMsg("m1", r))
	waitFor(t, func() bool { return hh.status(t, "echo").Skipped == 1 })

	// Flip the switch at runtime; the next delivery must be handled.
	writeSettings(t, path, "echo", boolPtr(true), nil)
	hh.src.send("echo", makeMsg("m2", r))
	waitFor(t, func() bool { return hh.status(t, "echo").Handled == 1 })

	if p.callCount() != 1 {
		t.Errorf("Handle called %d times, want 1", p.callCount())
	}
	// Both deliveries are acked: the skipped one (consumed and dropped)
	// and the handled one.
	if atomic.LoadInt32(&r.acked) != 2 || atomic.LoadInt32(&r.retried) != 0 {
		t.Errorf("acked=%d retried=%d, want 2/0", r.acked, r.retried)
	}
	if s := hh.status(t, "echo"); s.State != StateRunning || !s.Enabled {
		t.Errorf("state = %q enabled = %v, want running/true", s.State, s.Enabled)
	}
}

func TestErrorRetries(t *testing.T) {
	dir := t.TempDir()
	writeSettings(t, filepath.Join(dir, "settings.json"), "echo", boolPtr(true), nil)

	p := echoPlugin("echo", false)
	p.setErr(errors.New("transient failure"))
	hh := newHarness(t, []plugin.Plugin{p}, dir)
	r := &rec{}
	hh.src.send("echo", makeMsg("m1", r))

	waitFor(t, func() bool { return hh.status(t, "echo").Failed == 1 })
	if atomic.LoadInt32(&r.retried) != 1 {
		t.Errorf("retried = %d, want 1", r.retried)
	}
	if atomic.LoadInt32(&r.acked) != 0 {
		t.Errorf("acked = %d, want 0 on failure", r.acked)
	}
	if s := hh.status(t, "echo"); s.LastError != "transient failure" {
		t.Errorf("LastError = %q", s.LastError)
	}
}

func TestPanicRecovered(t *testing.T) {
	dir := t.TempDir()
	writeSettings(t, filepath.Join(dir, "settings.json"), "echo", boolPtr(true), nil)

	p := echoPlugin("echo", false)
	p.mu.Lock()
	p.panicked = true
	p.mu.Unlock()
	hh := newHarness(t, []plugin.Plugin{p}, dir)
	r := &rec{}
	hh.src.send("echo", makeMsg("m1", r))

	waitFor(t, func() bool { return hh.status(t, "echo").Failed == 1 })
	if atomic.LoadInt32(&r.retried) != 1 {
		t.Errorf("retried = %d, want 1", r.retried)
	}
	s := hh.status(t, "echo")
	if len(s.LastError) == 0 || s.LastError[:5] != "panic" {
		t.Errorf("LastError = %q, want a panic record", s.LastError)
	}

	// The host survives: a following good delivery is handled.
	p.mu.Lock()
	p.panicked = false
	p.mu.Unlock()
	hh.src.send("echo", makeMsg("m2", r))
	waitFor(t, func() bool { return hh.status(t, "echo").Handled == 1 })
}

func TestTimeoutCancelsContext(t *testing.T) {
	dir := t.TempDir()
	writeSettings(t, filepath.Join(dir, "settings.json"), "echo", boolPtr(true), nil)

	p := echoPlugin("echo", false)
	p.timeout = 25 * time.Millisecond
	p.block = 5 * time.Second
	hh := newHarness(t, []plugin.Plugin{p}, dir)
	r := &rec{}
	hh.src.send("echo", makeMsg("m1", r))

	waitFor(t, func() bool { return hh.status(t, "echo").Failed == 1 })
	if !p.canceled() {
		t.Error("Handle did not observe the delivery timeout")
	}
	if atomic.LoadInt32(&r.retried) != 1 {
		t.Errorf("retried = %d, want 1", r.retried)
	}
}

func TestBreakerTripsOnceThenDrops(t *testing.T) {
	dir := t.TempDir()
	writeSettings(t, filepath.Join(dir, "settings.json"), "echo", boolPtr(true), nil)

	p := echoPlugin("echo", false)
	p.setErr(errors.New("always fails"))
	hh := newHarness(t, []plugin.Plugin{p}, dir)
	r := &rec{}

	for i := 0; i < 5; i++ {
		hh.src.send("echo", makeMsg("m", r))
	}
	waitFor(t, func() bool { return hh.status(t, "echo").Failed == 5 })
	waitFor(t, func() bool { return hh.status(t, "echo").State == StateTripped })

	if hh.publishCount() != 1 {
		t.Errorf("publish count = %d, want exactly 1", hh.publishCount())
	}
	if hh.notifyCount() != 1 {
		t.Errorf("notify count = %d, want exactly 1", hh.notifyCount())
	}
	hh.pm.Lock()
	e := hh.published[0]
	text := hh.notified[0]
	hh.pm.Unlock()
	if e.Kind != queue.PluginKind || e.Subject != "echo" || e.State != "tripped" {
		t.Errorf("tripped event = %+v", e)
	}
	if text == "" {
		t.Error("notify text empty")
	}

	// The 6th delivery is dropped (acked, skipped) without Handle.
	hh.src.send("echo", makeMsg("m6", r))
	waitFor(t, func() bool { return hh.status(t, "echo").Skipped == 1 })
	if p.callCount() != 5 {
		t.Errorf("Handle called %d times after trip, want 5", p.callCount())
	}
	if hh.publishCount() != 1 || hh.notifyCount() != 1 {
		t.Errorf("notifications re-fired after trip: publish=%d notify=%d",
			hh.publishCount(), hh.notifyCount())
	}
}

func TestBreakerWindowExcludesOldFailures(t *testing.T) {
	base := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	now := base
	dir := t.TempDir()
	writeSettings(t, filepath.Join(dir, "settings.json"), "echo", boolPtr(true), nil)

	p := echoPlugin("echo", false)
	p.setErr(errors.New("always fails"))
	src := newFakeSource()
	h, err := New(Config{
		Plugins:      []plugin.Plugin{p},
		Source:       src,
		SettingsPath: filepath.Join(dir, "settings.json"),
		DataDir:      dir,
		Now:          func() time.Time { mu.Lock(); defer mu.Unlock(); return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go h.Run(ctx)
	src.waitChan(t, "echo")
	r := &rec{}

	// 4 failures, then jump past the window, then 1 more: no trip.
	for i := 0; i < 4; i++ {
		src.send("echo", makeMsg("m", r))
	}
	waitFor(t, func() bool { return h.Status()[0].Failed == 4 })
	mu.Lock()
	now = base.Add(11 * time.Minute)
	mu.Unlock()
	src.send("echo", makeMsg("m", r))
	waitFor(t, func() bool { return h.Status()[0].Failed == 5 })

	if h.Status()[0].State != StateRunning {
		t.Errorf("state = %q, want running (failures outside the window)", h.Status()[0].State)
	}
}

func TestBreakerResetsOnConfigChange(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	writeSettings(t, path, "echo", boolPtr(true), nil)

	p := echoPlugin("echo", false)
	p.setErr(errors.New("always fails"))
	hh := newHarness(t, []plugin.Plugin{p}, dir)
	r := &rec{}

	for i := 0; i < 5; i++ {
		hh.src.send("echo", makeMsg("m", r))
	}
	waitFor(t, func() bool { return hh.status(t, "echo").State == StateTripped })

	// Change the stored config (any byte): the breaker resets and the
	// next delivery is attempted again.
	writeSettings(t, path, "echo", boolPtr(true), map[string]any{"tuning": 2})
	hh.src.send("echo", makeMsg("m6", r))

	waitFor(t, func() bool { return hh.status(t, "echo").Failed == 6 })
	if p.callCount() != 6 {
		t.Errorf("Handle called %d times, want 6 (breaker did not reset)", p.callCount())
	}
	if s := hh.status(t, "echo"); s.State != StateRunning {
		t.Errorf("state = %q, want running after reset", s.State)
	}
	// Still exactly one trip notification in total.
	if hh.publishCount() != 1 || hh.notifyCount() != 1 {
		t.Errorf("publish=%d notify=%d, want 1/1", hh.publishCount(), hh.notifyCount())
	}
}

func TestBindingsReconcileAndPrevious(t *testing.T) {
	dir := t.TempDir()
	writeSettings(t, filepath.Join(dir, "settings.json"), "echo", boolPtr(true), nil)

	// A stale bindings file from an older manifest: one pattern left.
	bdir := filepath.Join(dir, "plugins")
	if err := os.MkdirAll(bdir, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := `{"patterns":["events.github.*","board.note.*","sched.tick.*"]}`
	if err := os.WriteFile(filepath.Join(bdir, "echo.bindings.json"), []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}

	p := echoPlugin("echo", false)
	p.listens = []string{"events.github.*", "board.note.*"} // sched.tick.* removed
	hh := newHarness(t, []plugin.Plugin{p}, dir)

	call := hh.src.ensureFor(t, "echo")
	if len(call.previous) != 3 || call.previous[2] != "sched.tick.*" {
		t.Errorf("previous = %v, want the three stale patterns", call.previous)
	}
	if len(call.patterns) != 2 || call.patterns[1] != "board.note.*" {
		t.Errorf("patterns = %v, want the manifest's two", call.patterns)
	}

	// The file is re-synced from the manifest.
	b, err := os.ReadFile(filepath.Join(bdir, "echo.bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got bindingsFile
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Patterns) != 2 || got.Patterns[0] != "events.github.*" {
		t.Errorf("bindings file = %v, want the manifest's patterns", got.Patterns)
	}
}

func TestPrefetchEqualsConcurrency(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	s := settings.Default()
	s.SetPlugin("fast", boolPtr(true), nil)
	s.SetPlugin("slow", boolPtr(true), nil)
	b, _ := json.Marshal(s)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}

	fast := echoPlugin("fast", true)
	fast.concurrency = 3
	slow := echoPlugin("slow", true) // Concurrency 0 → 1
	hh := newHarness(t, []plugin.Plugin{fast, slow}, dir)

	if got := hh.src.prefetchFor("fast"); got != 3 {
		t.Errorf("fast prefetch = %d, want 3", got)
	}
	if got := hh.src.prefetchFor("slow"); got != 1 {
		t.Errorf("slow prefetch = %d, want 1 (default)", got)
	}
}

func TestNewRejectsBadConfig(t *testing.T) {
	p := echoPlugin("echo", true)
	if _, err := New(Config{}); err == nil {
		t.Error("nil Source accepted")
	}
	if _, err := New(Config{Source: newFakeSource(), Plugins: []plugin.Plugin{p, p}}); err == nil {
		t.Error("duplicate id accepted")
	}
	bad := echoPlugin("echo", true)
	bad.listens = nil
	if _, err := New(Config{Source: newFakeSource(), Plugins: []plugin.Plugin{bad}}); err == nil {
		t.Error("invalid manifest accepted")
	}
}

func TestStatusResolvesValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	s := settings.Default()
	s.SetPlugin("echo", boolPtr(true), map[string]any{"level": 3})
	b, _ := json.Marshal(s)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}

	p := echoPlugin("echo", true)
	p.fields = []plugin.Field{{Key: "level", Label: "Level", Type: plugin.TypeInt}}
	hh := newHarness(t, []plugin.Plugin{p}, dir)
	st := hh.status(t, "echo")
	if !st.Enabled || st.State != StateRunning {
		t.Errorf("enabled=%v state=%q", st.Enabled, st.State)
	}
	if st.Values["level"] != float64(3) {
		t.Errorf("Values = %v, want the stored level", st.Values)
	}
}
