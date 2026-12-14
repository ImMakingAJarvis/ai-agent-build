// plane-bridge receives Plane webhooks and turns board changes into
// planetask events (internal/planetask) on the events exchange — the
// runtime's planein consumer (queue.PlanetaskInboundQueue, bound to
// plane.#) applies them to the internal task (ELR-1 M9.2g; the bridge
// holds no job store and no job queue of its own). It runs as a systemd
// service (systemd/plane-bridge.service) and, on every start, runs a
// catch-up sync over all watched projects so events missed while it was
// down are picked up. The board standard is one Plane project per epic,
// so the watched set usually grows as epics are added (plane-epic keeps
// PLANE_PROJECTS in sync).
//
// Environment (from ~/.config/jarvis/agent.env):
//
//	PLANE_URL        Plane base URL (required)
//	PLANE_API_KEY    v1 API key (required; the Jarvis bot key — the bot
//	                 owns the workspace, so it may manage webhooks too)
//	PLANE_WORKSPACE  workspace slug (default "jarvis")
//	PLANE_PROJECTS   comma-separated project ids or identifiers to watch
//	                 (default: $PLANE_PROJECT, "AAB")
//	PLANE_PROJECT    single-project fallback for PLANE_PROJECTS
//	PLANE_BOT_EMAIL  bot account whose events are ignored
//	PLANE_BOT_PASSWORD bot session password (required — webhook management
//	                 lives on the session API in this Plane build, so the
//	                 bridge signs in as the bot to register its webhook)
//	BRIDGE_LISTEN    listen address (default ":8102")
//	BRIDGE_WEBHOOK_URL   full webhook URL (default: http://<lan-ip>:<port>/webhook/plane)
//	BRIDGE_SECRET_FILE   webhook HMAC secret file (default ~/.config/jarvis/plane-webhook-secret)
//	BRIDGE_EVENTS_FILE   JSONL event log (default ~/.local/share/jarvis/plane-bridge/events.jsonl)
//	BRIDGE_MODELS_FILE   model registry to keep plan: labels in sync with
//	                 (default /home/agent/ai-agent-build/config/models.yaml)
//	BRIDGE_MIRROR_MAP    job→item map the listener keeps, read to skip
//	                 webhooks for mirrored items (pf-5 loop guard; default
//	                 $PLANE_SYNC_MAP, then ~/.local/share/jarvis/plane-sync/map.json)
//	BRIDGE_CATCHUP_INTERVAL  periodic catch-up period (default 5m; 0
//	                 disables it — webhooks only)
//	JARVIS_DATA_DIR      jarvis data dir (default ~/.local/share/jarvis;
//	                 the default events file lives under it — the bridge
//	                 itself opens no job store)
//	JARVIS_BOARD_OUTBOX  board-write outbox the syncer drains (default
//	                 $JARVIS_DATA_DIR/board-outbox)
//	BRIDGE_OUTBOX_SYNC   "0" turns the outbox syncer off (default on)
//
// The bridge also runs the board outbox syncer (ELR-69): agent rounds,
// boardnote and jarvis-mq queue Plane comments and state moves in the
// outbox and never wait on Plane; this one goroutine delivers them, in
// order per item, honouring 429 Retry-After. GET /healthz reports the
// outbox depth, GET /metrics has it in Prometheus text format.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/boardoutbox"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/bridge"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/placement"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planeepic"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planetask"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planlabels"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// watchProjectRefs returns the project refs to watch: the comma-separated
// PLANE_PROJECTS list, falling back to the single-project PLANE_PROJECT
// (default "AAB").
func watchProjectRefs() []string {
	raw := strings.TrimSpace(os.Getenv("PLANE_PROJECTS"))
	if raw == "" {
		raw = envOr("PLANE_PROJECT", "AAB")
	}
	var refs []string
	for _, part := range strings.Split(raw, ",") {
		if ref := strings.TrimSpace(part); ref != "" {
			refs = append(refs, ref)
		}
	}
	return refs
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "plane-bridge")
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// labelSyncMaxWait bounds how long the board-label sync waits for the
// startup catch-up.
const labelSyncMaxWait = 2 * time.Minute

func run(log *slog.Logger) error {
	planeURL := strings.TrimSpace(os.Getenv("PLANE_URL"))
	apiKey := strings.TrimSpace(os.Getenv("PLANE_API_KEY"))
	if planeURL == "" || apiKey == "" {
		return errors.New("PLANE_URL and PLANE_API_KEY must be set")
	}
	workspace := envOr("PLANE_WORKSPACE", "jarvis")
	projectRefs := watchProjectRefs()
	botEmail := strings.TrimSpace(os.Getenv("PLANE_BOT_EMAIL"))
	botPassword := strings.TrimSpace(os.Getenv("PLANE_BOT_PASSWORD"))
	listen := envOr("BRIDGE_LISTEN", ":8102")
	secretFile := envOr("BRIDGE_SECRET_FILE", defaultSecretFile())
	eventsFile := envOr("BRIDGE_EVENTS_FILE", defaultEventsFile())
	modelsFile := envOr("BRIDGE_MODELS_FILE", "/home/agent/ai-agent-build/config/models.yaml")
	mirrorMap := envOr("BRIDGE_MIRROR_MAP", envOr("PLANE_SYNC_MAP", defaultMirrorMap()))

	client, err := plane.New(plane.Config{
		BaseURL: planeURL, APIKey: apiKey, Workspace: workspace,
		Email: botEmail, Password: botPassword,
	})
	if err != nil {
		return err
	}

	// Resolve each watched project to an id (identifiers accepted).
	var projectIDs []string
	projectNames := map[string]string{}
	var identifiers []string
	for _, ref := range projectRefs {
		id, name, err := resolveProject(client, workspace, ref)
		if err != nil {
			return fmt.Errorf("resolving project %q: %w", ref, err)
		}
		projectIDs = append(projectIDs, id)
		projectNames[id] = name
		identifiers = append(identifiers, name)
	}
	log.Info("watching projects", "projects", identifiers, "board", planeURL)

	// Every board effect becomes a planetask event on the events exchange
	// (plane.<item>.<action>), applied by the runtime's planein consumer.
	// A RabbitMQ outage must not kill the bridge: the relay fails publishes
	// while no publisher is set (logged, not fatal), a connect retry runs
	// until the broker is back, and a watchdog reconnects a dead connection
	// (broker restart, network drop) — the catch-up republishes whatever a
	// dead stretch missed.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	relay := &queueRelay{}
	setPlanetaskPublisher := func(qc *queue.Conn) bool {
		events, err := queue.NewEventPublisher(qc, "plane-bridge")
		if err != nil {
			log.Warn("events publisher unavailable, retrying", "err", err)
			return false
		}
		relay.set(planetask.NewQueuePublisher(events))
		log.Info("planetask publisher ready", "exchange", "events")
		return true
	}
	if qconn, err := queue.NewConn(); err != nil {
		log.Warn("rabbitmq unavailable; planetask events fail to publish until the broker is back", "err", err)
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-time.After(queueRetry):
				}
				qc, err := queue.NewConn()
				if err != nil {
					log.Warn("rabbitmq still unavailable, retrying", "err", err)
					continue
				}
				if setPlanetaskPublisher(qc) {
					log.Info("planetask publisher live (broker back)")
					go watchConn(ctx, log, qc)
					return
				}
			}
		}()
	} else {
		defer qconn.Close()
		setPlanetaskPublisher(qconn)
		go watchConn(ctx, log, qconn)
	}

	webhookURL := envOr("BRIDGE_WEBHOOK_URL", "")
	if webhookURL == "" {
		ip, err := lanIP()
		if err != nil {
			return fmt.Errorf("auto webhook URL: %w (set BRIDGE_WEBHOOK_URL)", err)
		}
		webhookURL = fmt.Sprintf("http://%s:%s/webhook/plane", ip, portOf(listen))
	}

	// C1: the run_task placement decision needs to know which locations
	// this box has (A5); detect once and share with the board-label
	// watcher below.
	present := placement.Detect(ctx)
	log.Info("box locations detected", "locations", placement.Names(present))

	br, err := bridge.New(bridge.Config{
		Plane:        client,
		Log:          log,
		Projects:     projectIDs,
		ProjectNames: projectNames,
		WebhookURL:   webhookURL,
		SecretFile:   secretFile,
		BotEmail:     botEmail,
		BoardURL:     planeURL,
		Workspace:    workspace,
		EventsFile:   eventsFile,
		ModelsFile:   modelsFile,
		Planetask:    relay,
		Present:      present,
		// Loop guard (pf-5): skip webhooks for items the listener mirrored
		// from an internal job.
		MirrorMapPath: mirrorMap,
	})
	if err != nil {
		return err
	}
	defer br.Close()

	// Webhook registration, retried until Plane is reachable.
	go func() {
		for {
			if err := br.EnsureWebhook(ctx); err != nil {
				log.Warn("webhook registration failed, retrying", "err", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(30 * time.Second):
				}
				continue
			}
			return
		}
	}()

	// Catch-up sync on every start; retried until the first success so a
	// Plane outage at boot does not lose the catch-up.
	catchUpDone := make(chan struct{})
	go func() {
		for {
			syncProjectMembers(ctx, log, client)
			n, err := br.CatchUp(ctx)
			if err != nil {
				log.Warn("catch-up sync failed, retrying", "err", err)
				select {
				case <-ctx.Done():
					close(catchUpDone)
					return
				case <-time.After(60 * time.Second):
				}
				continue
			}
			log.Info("startup catch-up complete", "published", n)
			close(catchUpDone)
			return
		}
	}()

	// C1: periodic catch-up. A webhook re-runs evaluate only for the
	// item that changed, so a card whose trigger state re-enters
	// silently is only seen here — and a publish that failed while the
	// broker was down is republished by the next pass (the consumer
	// dedupes on the stable plan reference).
	go func() {
		interval, perr := time.ParseDuration(envOr("BRIDGE_CATCHUP_INTERVAL", "5m"))
		if perr != nil {
			log.Error("bad BRIDGE_CATCHUP_INTERVAL; periodic catch-up disabled", "err", perr)
			return
		}
		if interval == 0 {
			return
		}
		log.Info("periodic catch-up enabled", "interval", interval.String())
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			syncProjectMembers(ctx, log, client)
			n, err := br.CatchUp(ctx)
			if err != nil {
				log.Warn("periodic catch-up failed", "err", err)
				continue
			}
			if n > 0 {
				log.Info("periodic catch-up published events", "published", n)
			}
		}
	}()

	// Keep the board labels in sync with the registry and the box:
	// plan:<model> with the enabled planner models (A3), model:<id> with
	// the enabled executor models and run:<loc> with the locations this
	// box actually has (A5). Runs on every change to the models file
	// (15 s poll); the first sync waits for the startup catch-up so the
	// bursts do not share the Plane rate limit at boot.
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-catchUpDone:
		case <-time.After(labelSyncMaxWait):
			// BOX-11: the first catch-up walks every project and can sit
			// in Plane's rate-limit backoff for hours (it never logged
			// "startup catch-up complete" for days), which starved the
			// label sync. Start it anyway after a bounded wait.
			log.Warn("startup catch-up still running; starting board-label sync anyway", "after", labelSyncMaxWait.String())
		}
		w := planlabels.NewWatcher(modelsFile, 15*time.Second, log,
			func(ctx context.Context, f *registry.File) error {
				if err := planlabels.Sync(ctx, client, projectIDs, f, log); err != nil {
					return err
				}
				return placement.Sync(ctx, client, projectIDs, f, present, log)
			})
		if err := w.Run(ctx); err != nil && ctx.Err() == nil {
			log.Error("board-label watcher stopped", "err", err)
		}
	}()

	// ELR-69: the board outbox syncer. Its own client stops at the first
	// 429 (MaxRateAttempts 1) so the syncer, not the client, waits out
	// Retry-After — and pauses every queued write, not just one call.
	var syncer *boardoutbox.Syncer
	if os.Getenv("BRIDGE_OUTBOX_SYNC") != "0" {
		syncer, err = newOutboxSyncer(planeURL, apiKey, workspace, log)
		if err != nil {
			return fmt.Errorf("board outbox: %w", err)
		}
		go func() {
			if err := syncer.Run(ctx); err != nil {
				log.Error("board outbox syncer stopped", "err", err)
			}
		}()
		log.Info("board outbox syncer running", "dir", syncer.Outbox.Path())
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhook/plane", br.HandleWebhook)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeHealth(w, syncer)
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		writeMetrics(w, syncer)
	})
	srv := &http.Server{
		Addr:              listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()

	log.Info("plane-bridge listening", "addr", listen, "webhook", webhookURL,
		"secret_file", secretFile, "events_file", eventsFile)

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		br.Wait()
		log.Info("plane-bridge stopped")
		return nil
	case err := <-errCh:
		return fmt.Errorf("http server: %w", err)
	}
}

// newOutboxSyncer opens the board outbox and builds its syncer with a
// Plane client that returns 429s instead of sleeping on them.
func newOutboxSyncer(planeURL, apiKey, workspace string, log *slog.Logger) (*boardoutbox.Syncer, error) {
	ob, err := boardoutbox.Open(boardoutbox.Dir())
	if err != nil {
		return nil, err
	}
	c, err := plane.New(plane.Config{
		BaseURL: planeURL, APIKey: apiKey, Workspace: workspace, MaxRateAttempts: 1,
	})
	if err != nil {
		return nil, err
	}
	return &boardoutbox.Syncer{Outbox: ob, Client: c, Log: log.With("component", "board-outbox")}, nil
}

// writeHealth answers /healthz: "ok" on the first line (what probes
// check), then the board outbox depth as key=value lines.
func writeHealth(w http.ResponseWriter, s *boardoutbox.Syncer) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintln(w, "ok")
	if s == nil {
		fmt.Fprintln(w, "outbox_sync=off")
		return
	}
	st := s.Status()
	fmt.Fprintf(w, "outbox_pending=%d\noutbox_dead=%d\noutbox_oldest_pending_seconds=%d\n",
		st.Pending, st.Dead, int64(st.OldestPending.Seconds()))
	fmt.Fprintf(w, "outbox_sent_total=%d\noutbox_coalesced_total=%d\n", st.Sent, st.Coalesced)
	if !st.LastPass.IsZero() {
		fmt.Fprintf(w, "outbox_last_pass=%s\n", st.LastPass.UTC().Format(time.RFC3339))
	}
	if time.Now().Before(st.PausedUntil) {
		fmt.Fprintf(w, "outbox_rate_limited_until=%s\n", st.PausedUntil.UTC().Format(time.RFC3339))
	}
	if st.LastError != "" {
		fmt.Fprintf(w, "outbox_last_error=%q\n", st.LastError)
	}
}

// writeMetrics answers /metrics in Prometheus text format.
func writeMetrics(w http.ResponseWriter, s *boardoutbox.Syncer) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	if s == nil {
		return
	}
	st := s.Status()
	paused := 0
	if time.Now().Before(st.PausedUntil) {
		paused = 1
	}
	for _, m := range []struct {
		name, kind, help string
		v                float64
	}{
		{"jarvis_board_outbox_pending", "gauge", "Board writes waiting for Plane.", float64(st.Pending)},
		{"jarvis_board_outbox_dead", "gauge", "Board writes Plane rejected (dead-lettered).", float64(st.Dead)},
		{"jarvis_board_outbox_oldest_pending_seconds", "gauge", "Age of the oldest pending board write.", st.OldestPending.Seconds()},
		{"jarvis_board_outbox_rate_limited", "gauge", "1 while the syncer waits out a Plane 429.", float64(paused)},
		{"jarvis_board_outbox_sent_total", "counter", "Board writes delivered to Plane.", float64(st.Sent)},
		{"jarvis_board_outbox_coalesced_total", "counter", "State moves dropped for a later move on the same item.", float64(st.Coalesced)},
		{"jarvis_board_outbox_dead_total", "counter", "Board writes dead-lettered since start.", float64(st.DeadTotal)},
	} {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n%s %g\n", m.name, m.help, m.name, m.kind, m.name, m.v)
	}
}

// syncProjectMembers puts every workspace member on every project as an
// editor. New projects get the users that already exist; projects that
// already exist get users added to the workspace later. The catch-up
// calls this on each pass so the set stays complete without a manual run.
func syncProjectMembers(ctx context.Context, log *slog.Logger, client *plane.Client) {
	// BRIDGE_SYNC_MEMBERS=0 skips the workspace-wide member sync. It is an
	// escape hatch for the live bridge test (and ops): the sync sweeps every
	// project in the workspace, which is slow and rate-limit-prone at scale,
	// and the webhook-to-event behaviour it guards has nothing to do with it.
	// Default is on, so production is unchanged.
	if envOr("BRIDGE_SYNC_MEMBERS", "1") == "0" {
		return
	}
	report, err := planeepic.SyncMembers(ctx, client)
	if err != nil {
		log.Warn("project member sync failed", "err", err, "added", len(report.Added))
	}
	if err == nil && len(report.Added) == 0 && len(report.Inaccessible) == 0 {
		return
	}
	log.Info("project member sync", "projects", report.Projects, "added", len(report.Added), "inaccessible", report.Inaccessible)
}

// resolveProject finds the project by id or identifier and returns its id
// and identifier.
func resolveProject(client *plane.Client, workspace, ref string) (id, name string, err error) {
	projects, err := client.ListProjects(context.Background())
	if err != nil {
		return "", "", err
	}
	for _, p := range projects {
		if p.ID == ref || strings.EqualFold(p.Identifier, ref) {
			return p.ID, p.Identifier, nil
		}
	}
	return "", "", fmt.Errorf("project %q not found in workspace %s", ref, workspace)
}

// portOf extracts the port from a listen address like ":8102" or "1.2.3.4:8102".
func portOf(listen string) string {
	_, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		return "8102"
	}
	return port
}

// lanIP picks the first public-ish IPv4 address of this box: not
// loopback, not link-local, and not a docker bridge range (172.16/12,
// 192.168/16). It is what Plane (on the NAS) posts the webhook to.
func lanIP() (string, error) {
	isDocker := func(ip net.IP) bool {
		b := ip.To4()
		return b != nil && b[0] == 172 && b[1]&0x3f == 16
	}
	var candidates []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipn.IP.To4()
			if ip == nil {
				continue
			}
			if ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			if isDocker(ip) || (ip[0] == 192 && ip[1] == 168) {
				continue
			}
			candidates = append(candidates, ip.String())
		}
	}
	if len(candidates) == 0 {
		return "", errors.New("no LAN IPv4 address found")
	}
	return candidates[0], nil
}

func defaultSecretFile() string {
	home, _ := os.UserHomeDir()
	return home + "/.config/jarvis/plane-webhook-secret"
}

// defaultMirrorMap is the job→item map the outward listener keeps
// (internal/planesync, PLANE_SYNC_MAP). The bridge reads it to skip
// webhooks for items it mirrored itself (pf-5, internal/bridge/mirror.go).
func defaultMirrorMap() string {
	if d := os.Getenv("JARVIS_DATA_DIR"); d != "" {
		return d + "/plane-sync/map.json"
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/home/agent"
	}
	return home + "/.local/share/jarvis/plane-sync/map.json"
}

func defaultEventsFile() string {
	if d := os.Getenv("JARVIS_DATA_DIR"); d != "" {
		return d + "/plane-bridge/events.jsonl"
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/home/agent"
	}
	return home + "/.local/share/jarvis/plane-bridge/events.jsonl"
}

// queueRetry is the period for the broker connect retry and the dead-
// connection watchdog.
const queueRetry = 30 * time.Second

// queueRelay holds the planetask publisher behind a mutex so a
// (re)connect can swap it in without touching a publish in flight. While
// no publisher is set (broker down at start, before the retry lands) the
// publish fails with the error the bridge logs: the bridge's own
// catch-up republishes missed events once the publisher is back (the
// consumer dedupes on the stable plan reference).
type queueRelay struct {
	mu        sync.Mutex
	planetask planetask.Publisher
}

func (r *queueRelay) set(p planetask.Publisher) {
	r.mu.Lock()
	r.planetask = p
	r.mu.Unlock()
}

// PublishPlaneTask publishes e on the current planetask publisher.
func (r *queueRelay) PublishPlaneTask(ctx context.Context, e planetask.Event) error {
	r.mu.Lock()
	p := r.planetask
	r.mu.Unlock()
	if p == nil {
		return errors.New("no planetask publisher (broker down at bridge start)")
	}
	return p.PublishPlaneTask(ctx, e)
}

// watchConn reconnects qconn while its underlying AMQP connection is dead
// (broker restart, network drop). Reconnect is safe under concurrent
// publish: a publish racing the drop errors once — the publisher itself
// retries a reconnect before giving up — and the bridge's catch-up
// republishes what the drop missed.
func watchConn(ctx context.Context, log *slog.Logger, qconn *queue.Conn) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(queueRetry):
		}
		if !qconn.Dead() {
			continue
		}
		if err := qconn.Reconnect(); err != nil {
			log.Warn("rabbitmq reconnect failed, retrying", "err", err)
			continue
		}
		log.Info("rabbitmq reconnected; publishers live again")
	}
}
