// plugind is the shared plugin host (plg-5, docs/work-board/plugins-plan.md):
// one process that runs every plugin in internal/plugins, each on its own
// queue plugin.<id>, plus a small HTTP surface the dashboard and the health
// probes read. Plugins are declared by their manifests (internal/plugin) and
// their settings live in the dashboard's settings.json, so Nathan flips a
// switch or edits a value on /settings and the host picks it up between
// deliveries — no restart.
//
// The port is compose-network only and is never published to the LAN: the
// dashboard reaches it as http://plugind:9120, and /plugins carries the
// manifests, the switches and the stored values (no secrets, but not for the
// world either).
//
// Modes: one — run until SIGINT/SIGTERM.
//
// Configuration (env):
//
//	RABBITMQ_URL        the broker (as the other containers take it).
//	JARVIS_DATA_DIR     job store and the bindings files. Default the agent
//	                    data dir (~/.local/share/jarvis).
//	JARVIS_SETTINGS_FILE  settings.json — the switches and the plugin values.
//	                    Default <JARVIS_DATA_DIR>/settings.json.
//	PLUGIND_MODELS_FILE the model registry (config/models.yaml) model-typed
//	                    settings validate against. Default the DEPLOY TREE's
//	                    copy, mounted read-only into the container — never the
//	                    working checkout, which is on whatever branch the box
//	                    happens to have.
//	PLUGIND_ADDR        the HTTP listen address. Default :9120.
//	PLUGIND_DISABLE     comma-separated plugin ids that never run, even when
//	                    the switch says on (a way to hold one back without
//	                    editing settings.json).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/boardnote"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/config"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin/host"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugins"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// defaultModelsFile is the deploy tree's registry, the path the dashboard
// mounts (docker-compose.yml, the dashboard service): a merge reaches
// plugind within jarvis-repo-refresh's five minutes, and a branch checkout
// never does.
const defaultModelsFile = "/home/agent/deploy/ai-agent-build/config/models.yaml"

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// connectWithRetry dials the broker, backing off until it is reachable (the
// compose stack may bring rabbitmq up a little after plugind). Copied from
// cmd/sched-audit/main.go — the plugin host has no reason to differ.
func connectWithRetry(ctx context.Context) (*queue.Conn, error) {
	backoff := time.Second
	for {
		conn, err := queue.NewConn()
		if err == nil {
			return conn, nil
		}
		log.Printf("broker not ready: %v", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

// amqpSource is the broker side of the host: it adapts *queue.Conn to
// host.Source, so the delivery contract (an undecodable body is rejected
// without requeue, a failed handle burns an attempt and then dead-letters)
// stays the one queue owns.
type amqpSource struct{ conn *queue.Conn }

var _ host.Source = amqpSource{}

// Ensure reconciles the queue's bindings: what the manifest listens to is
// bound, what left the manifest is unbound (previous is what the host
// remembered on the last start).
func (s amqpSource) Ensure(id string, patterns, previous []string) error {
	_, err := s.conn.EnsurePluginQueue(id, patterns, previous)
	return err
}

// Consume opens queue plugin.<id> with the manifest's prefetch and hands
// each delivery to the host as one host.Msg. The delivery stays unacked
// until the host calls Ack or Retry — that is the point of the seam: the
// host owns the timeout, the breaker and the skip, and the broker owns the
// attempt budget (queue.RetryOrDeadLetterPlugin). On shutdown the channel
// closes and whatever was in flight is requeued by the broker.
func (s amqpSource) Consume(ctx context.Context, id string, prefetch int) (<-chan host.Msg, error) {
	if prefetch <= 0 {
		prefetch = plugin.DefaultConcurrency
	}
	ch, err := s.conn.NewChannel()
	if err != nil {
		return nil, fmt.Errorf("plugin %s: channel: %w", id, err)
	}
	if err := ch.Qos(prefetch, 0, false); err != nil {
		ch.Close()
		return nil, fmt.Errorf("plugin %s: qos: %w", id, err)
	}
	tag := fmt.Sprintf("plugind-%s-%d", id, time.Now().UnixNano())
	dels, err := ch.Consume(queue.PluginQueueName(id), tag, false, false, false, false, nil)
	if err != nil {
		ch.Close()
		return nil, fmt.Errorf("plugin %s: consume: %w", id, err)
	}
	out := make(chan host.Msg)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case del, ok := <-dels:
				if !ok {
					return
				}
				var ev queue.Event
				if err := json.Unmarshal(del.Body, &ev); err != nil {
					// Undecodable: reject without requeue, so it dead-letters
					// with the reason instead of looping on the same body.
					del.Nack(false, false)
					log.Printf("%s: undecodable delivery %d: %v", id, del.DeliveryTag, err)
					continue
				}
				d := plugin.Delivery{
					RoutingKey: del.RoutingKey,
					Body:       del.Body,
					MessageID:  fmt.Sprint(del.DeliveryTag),
					Attempt:    queue.AttemptCount(del) + 1,
				}
				m := host.Msg{
					D:     d,
					Ack:   func() error { return del.Ack(false) },
					Retry: func() error { s.conn.RetryOrDeadLetterPlugin(ctx, del); return nil },
				}
				select {
				case out <- m:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

// appConfig is what the environment says. loadConfig fills in the defaults.
type appConfig struct {
	addr         string
	dataDir      string
	settingsFile string
	modelsFile   string
	disabled     []string
}

func loadConfig() appConfig {
	dataDir := envOr("JARVIS_DATA_DIR", agentjob.DataDir())
	return appConfig{
		addr:         envOr("PLUGIND_ADDR", ":9120"),
		dataDir:      dataDir,
		settingsFile: envOr("JARVIS_SETTINGS_FILE", filepath.Join(dataDir, "settings.json")),
		modelsFile:   envOr("PLUGIND_MODELS_FILE", defaultModelsFile),
		disabled:     splitList(envOr("PLUGIND_DISABLE", "")),
	}
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// loadSettings reads settings.json. A missing file is not an error: the
// host then runs every plugin on its manifest defaults, which is the
// state of a fresh box.
func loadSettings(path string) settings.Settings {
	s, err := settings.Load(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			log.Printf("no settings file at %s (manifest defaults)", path)
			return settings.Settings{}
		}
		log.Printf("settings %s unreadable, using defaults: %v", path, err)
		return settings.Settings{}
	}
	return s
}

// validateStored checks every plugin's stored values against its manifest
// (plugin.ValidateValues, which routes model fields through
// settings.CheckRole) and returns the ids whose values are unusable —
// those start disabled, so a typo on /settings holds one plugin back
// instead of failing every delivery it receives.
func validateStored(plugs []plugin.Plugin, s settings.Settings, reg *registry.File) []string {
	var bad []string
	for _, p := range plugs {
		m := p.Manifest()
		stored := s.Plugins[m.ID].Values
		if len(stored) == 0 {
			continue
		}
		if err := plugin.ValidateValues(m.Settings, stored, reg); err != nil {
			log.Printf("%s: stored settings rejected, starting it disabled: %v", m.ID, err)
			bad = append(bad, m.ID)
		}
	}
	return bad
}

func main() {
	log.SetOutput(os.Stderr)
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("plugind: ")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := loadConfig()
	plugs := plugins.All()
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	// The model registry only matters for model-typed settings; a box
	// without one still runs the rest.
	reg, err := registry.Load(cfg.modelsFile)
	if err != nil {
		log.Printf("model registry %s not loaded (%v) — model settings cannot validate", cfg.modelsFile, err)
		reg = nil
	}

	stored := loadSettings(cfg.settingsFile)
	disabled := append(cfg.disabled, validateStored(plugs, stored, reg)...)

	jobs, err := agentjob.Open(cfg.dataDir)
	if err != nil {
		log.Fatalf("open job store: %v", err)
	}
	conn, err := connectWithRetry(ctx)
	if err != nil {
		log.Fatalf("broker: %v", err)
	}

	// Redis is best effort: a plugin that needs it checks Env.Redis for nil.
	rdb, err := host.NewRedisClient()
	if err != nil {
		log.Printf("redis not available (%v) — plugins see a nil Env.Redis", err)
		rdb = nil
	}
	// One notifier for the whole process: the breaker's tripped DM and the
	// plugins' own Notify share it.
	notify := buildNotifier()

	h, err := host.New(host.Config{
		Plugins:      plugs,
		Source:       amqpSource{conn: conn},
		SettingsPath: cfg.settingsFile,
		DataDir:      cfg.dataDir,
		Disabled:     disabled,
		Logger:       logger,
		EnvFor: func(id string, values func() plugin.Values) plugin.Env {
			return host.NewEnv(id, values, host.Deps{
				Publish: host.NewConfirmedPublisher(conn),
				Jobs:    jobs,
				Board:   boardnote.Post,
				Notify:  notify,
				Redis:   rdb,
				Log:     logger,
			})
		},
		Publish: conn.PublishEventConfirmed,
		Notify:  notify,
	})
	if err != nil {
		log.Fatalf("host: %v", err)
	}

	go func() {
		if err := h.Run(ctx); err != nil && ctx.Err() == nil {
			log.Fatalf("host stopped: %v", err)
		}
	}()

	srv := &http.Server{Addr: cfg.addr, Handler: newMux(h)}
	go func() {
		log.Printf("%d plugin(s) registered, http on %s", len(plugs), cfg.addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http: %v", err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("http shutdown: %v", err)
	}
}

// newMux is the read-only surface: /healthz for the probes, /plugins for
// the dashboard, /plugins/<id>/health for a plugin's own compose health
// check, and /metrics. Nothing here writes.
func newMux(h *host.Host) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("/plugins", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, h.Status())
	})
	mux.HandleFunc("/plugins/", func(w http.ResponseWriter, r *http.Request) {
		// The only route under /plugins/ is /plugins/<id>/health: nothing
		// else may hang off an id, and an id may not carry a slash.
		rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/plugins/"), "/")
		id, suffix, ok := strings.Cut(rest, "/")
		if !ok || suffix != "health" || id == "" {
			http.NotFound(w, r)
			return
		}
		for _, st := range h.Status() {
			if st.ID != id {
				continue
			}
			if st.State == host.StateTripped {
				http.Error(w, "tripped: "+st.LastError, http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprintf(w, "%s: %s\n", id, st.State)
			return
		}
		http.NotFound(w, r)
	})
	mux.Handle("/metrics", promhttp.HandlerFor(pluginRegistry(h), promhttp.HandlerOpts{}))
	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		log.Printf("encode: %v", err)
	}
}

// pluginRegistry exposes the host's counters as the two series the plan
// names. The counts come from host.Status on every scrape, so plugind
// keeps no counter of its own to lose on a restart.
//
// jarvis_plugin_deliveries_total carries result=ok|failed|skipped. The
// plan also names result=dead, and plugind cannot report it honestly: the
// host only ever sees first attempts (the broker burns the attempt budget
// and dead-letters), so a dead delivery is a broker-side fact — the
// plugin's dead queue counts them, and Failed already counts every
// delivery that ended badly here.
func pluginRegistry(h *host.Host) *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(hostCollector{h: h})
	return reg
}

// hostCollector reads the host's live counters on every scrape.
type hostCollector struct{ h *host.Host }

func (c hostCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- deliveriesDesc
	ch <- trippedDesc
}

func (c hostCollector) Collect(ch chan<- prometheus.Metric) {
	for _, st := range c.h.Status() {
		for result, n := range map[string]int64{
			"ok":      st.Handled,
			"failed":  st.Failed,
			"skipped": st.Skipped,
		} {
			ch <- prometheus.MustNewConstMetric(deliveriesDesc, prometheus.CounterValue, float64(n), st.ID, result)
		}
		tripped := 0.0
		if st.State == host.StateTripped {
			tripped = 1
		}
		ch <- prometheus.MustNewConstMetric(trippedDesc, prometheus.GaugeValue, tripped, st.ID)
	}
}

var (
	deliveriesDesc = prometheus.NewDesc(
		"jarvis_plugin_deliveries_total",
		"Deliveries the plugin host has settled, by result.",
		[]string{"plugin", "result"}, nil)
	trippedDesc = prometheus.NewDesc(
		"jarvis_plugin_tripped",
		"1 while the plugin's circuit breaker is open.",
		[]string{"plugin"}, nil)
)

// buildNotifier returns a Discord notify function, or nil when no bot is
// configured (the breaker's tripped DM is then logged, not sent). The
// client is built lazily so a missing token or a Discord outage at startup
// does not stop plugind — the same shape the switchboard uses.
func buildNotifier() func(context.Context, string) error {
	cfg, err := config.Load()
	if err != nil {
		log.Printf("config: %v (notify disabled)", err)
		return nil
	}
	p := cfg.Primary()
	if p == nil || p.Token == "" || len(p.AllowedUsers) == 0 || p.AllowedUsers[0] == "" {
		log.Printf("no Discord bot configured (notify is logged, not sent)")
		return nil
	}
	var (
		mu sync.Mutex
		d  *chat.Discord
	)
	return func(ctx context.Context, text string) error {
		mu.Lock()
		if d == nil {
			nd, err := chat.NewDiscord(chat.Config{Token: p.Token, OwnerID: p.AllowedUsers[0]})
			if err != nil {
				mu.Unlock()
				return fmt.Errorf("discord: %w", err)
			}
			d = nd
		}
		mu.Unlock()
		return d.Notify(ctx, text)
	}
}