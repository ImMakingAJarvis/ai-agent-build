// github-poller is the GitHub bridge's polling half: it watches the repo's
// pull requests over the REST API and publishes them onto the RabbitMQ
// "events" exchange with the same routing keys and payload shape the webhook
// bridge (cmd/github-bridge) uses, so every downstream consumer —
// repo-refresh-listener, review-sweep, review-settle, review-bot — reads one
// stream whether the events came from a hook or from a poll.
//
// It exists because the hook path cannot be completed on this box: the App
// token gets 403 on the hooks API, so registering a webhook is a manual step
// for a human with repo admin, and it has never been done (the bridge has run
// since 2026-12-12 with zero deliveries). Polling needs only read access the
// App already has.
//
// Usage:
//
//	github-poller                 poll forever (the service)
//	github-poller -once           one poll, then exit (timer fallback, checks)
//	github-poller -migrate -since 2026-12-12T00:00:00Z
//	                              seed the state and replay the events since
//
// Environment:
//
//	GITHUB_POLLER_REPO        owner/name (default ImMakingAJarvis/ai-agent-build)
//	GITHUB_POLLER_INTERVAL    seconds between polls (default 60)
//	GITHUB_POLLER_STATE       state file (default ~/.local/share/jarvis/github-poller/state.json)
//	GITHUB_POLLER_LISTEN      health address (default ":8104"; "-8" disables it)
//	GITHUB_POLLER_API         API base (default https://api.github.com)
//	GITHUB_POLLER_TOKEN_FILE  file holding a GitHub token (overrides the App token)
//	GHAPP_CONF_DIR            dir with the App's env + key (default ~/.config/ghapp)
//	RABBITMQ_URL              RabbitMQ URL (default amqp://localhost:5672)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghapp"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghpoll"
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "github-poller")
	if err := run(log, os.Args[1:]); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// options are the resolved run configuration — flags first, then the
// environment, then the built-in defaults.
type options struct {
	once     bool
	migrate  bool
	since    string
	state    string
	repo     string
	listen   string
	interval time.Duration
	dryRun   bool
}

func parseFlags(args []string) (options, error) {
	fs := flag.NewFlagSet("github-poller", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), "usage: github-poller [-once|-migrate] [flags]\n\n")
		fs.PrintDefaults()
	}
	var o options
	fs.BoolVar(&o.once, "once", false, "poll once and exit")
	fs.BoolVar(&o.migrate, "migrate", false, "seed the state and replay events since -since")
	fs.StringVar(&o.since, "since", "", "migrate: replay events for PRs updated at or after this RFC3339 time")
	fs.StringVar(&o.state, "state", "", "state file (default $GITHUB_POLLER_STATE)")
	fs.StringVar(&o.repo, "repo", "", "owner/name (default $GITHUB_POLLER_REPO)")
	fs.StringVar(&o.listen, "listen", "", "health address, \"-\" prefixed to disable (default $GITHUB_POLLER_LISTEN)")
	var intervalSecs int
	fs.IntVar(&intervalSecs, "interval", 0, "seconds between polls (default $GITHUB_POLLER_INTERVAL or 60)")
	fs.BoolVar(&o.dryRun, "dry-run", false, "diff and log, publish nothing")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	secs := firstNonInt(intervalSecs, atoiOr(envOr("GITHUB_POLLER_INTERVAL", "60"), 60))
	if secs <= 0 {
		secs = 60
	}
	o.interval = time.Duration(secs) * time.Second
	return o, nil
}

func (o options) resolve() options {
	o.repo = firstNonEmpty(o.repo, envOr("GITHUB_POLLER_REPO", "ImMakingAJarvis/ai-agent-build"))
	o.state = firstNonEmpty(o.state, envOr("GITHUB_POLLER_STATE",
		filepath.Join(home(), ".local/share/jarvis/github-poller/state.json")))
	o.listen = firstNonEmpty(o.listen, envOr("GITHUB_POLLER_LISTEN", ":8104"))
	return o
}

func run(log *slog.Logger, args []string) error {
	o, err := parseFlags(args)
	if err != nil {
		return err
	}
	o = o.resolve()
	repoName := o.repo
	statePath := o.state
	period := o.interval
	listenAddr := o.listen

	ctx, cancel := signalContext()
	defer cancel()

	src, err := newSource(repoName)
	if err != nil {
		return err
	}

	state, err := loadOrFresh(statePath, repoName)
	if err != nil {
		return err
	}
	log.Info("github-poller start", "repo", repoName, "state", statePath,
		"seeded", state.Seeded, "known_prs", len(state.PRs), "interval", period.String())

	l := &ghpoll.Loop{
		Src:              src,
		Log:              log,
		State:            state,
		Path:             statePath,
		Interval:         period,
		MaxRateLimitWait: 15 * time.Minute,
	}
	if o.dryRun {
		l.Pub = dryPublisher{log: log}
	} else {
		pub, err := amqpPublisherFor(ctx, log)
		if err != nil {
			return err
		}
		defer pub.Close()
		l.Pub = pub
	}

	switch {
	case o.migrate:
		sinceT, err := parseSince(o.since)
		if err != nil {
			return err
		}
		res, err := l.Migrate(ctx, sinceT)
		return reportMigrate(log, res, err)
	case o.once:
		res, err := l.PollOnce(ctx)
		if err != nil {
			return err
		}
		log.Info("poll done", "not_modified", res.NotModified, "prs", res.Polls,
			"events", res.Events, "seeded", res.Seeded)
		return nil
	}

	if listenAddr != "" && !strings.HasPrefix(listenAddr, "-") {
		go serveHealth(log, l, listenAddr)
	}
	log.Info("github-poller ready", "listen", listenAddr)
	return l.Run(ctx)
}

// serveHealth answers /healthz (ok, or 503 after a run of failed polls) and
// /state (the persisted state, so an operator can see what the poller thinks
// without reading the file). The webhook bridge's :8103 stays free — the two
// can run side by side during a cutover.
func serveHealth(log *slog.Logger, l *ghpoll.Loop, addr string) {
	if err := (&http.Server{Addr: addr, Handler: healthMux(l), ReadTimeout: 5 * time.Second,
		WriteTimeout: 5 * time.Second}).ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("health server", "err", err)
	}
}

// healthMux answers /healthz and /state. Split out so the handlers can be
// tested without binding a port.
func healthMux(l *ghpoll.Loop) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if l.State.ConsecutiveErrors >= 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprintf(w, "degraded: %d consecutive poll errors\n", l.State.ConsecutiveErrors)
			return
		}
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "ok\n")
	})
	mux.HandleFunc("/state", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"repo":               l.State.Repo,
			"seeded":             l.State.Seeded,
			"last_poll":          l.State.LastPoll,
			"known_prs":          len(l.State.PRs),
			"consecutive_errors": l.State.ConsecutiveErrors,
			"published":          len(l.State.Published),
		})
	})
	return mux
}

// newSource builds the REST source. The unauthenticated budget (60/hour per IP)
// is too small to poll a repo with, so a missing token is fatal rather than a
// slow degradation.
//
// The token is asked for per fetch, not minted once here: a GitHub App
// installation token lives about an hour, and a poller that kept the string it
// started with would start failing 401s an hour after every restart. ghapp
// serves it from its cache until the last few minutes, so this is one file read
// per poll, not a mint per poll. GITHUB_POLLER_TOKEN_FILE overrides it with a
// static token for a box without the App's key.
func newSource(repo string) (ghpoll.Source, error) {
	src := ghpoll.RESTSource{Repo: repo, APIBase: envOr("GITHUB_POLLER_API", "")}
	if f := os.Getenv("GITHUB_POLLER_TOKEN_FILE"); f != "" {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("read token file %s: %w", f, err)
		}
		src.Token = strings.TrimSpace(string(data))
		return src, nil
	}
	conf, err := ghapp.LoadConfig(envOr("GHAPP_CONF_DIR", filepath.Join(home(), ".config/ghapp")))
	if err != nil {
		return nil, fmt.Errorf("load the GitHub App config: %w (set GITHUB_POLLER_TOKEN_FILE, or fix %s)",
			err, envOr("GHAPP_CONF_DIR", "~/.config/ghapp"))
	}
	// Prove the App can mint before the service starts: a bad key should fail
	// at start-up, loudly, not an hour in.
	if _, err := conf.Token(context.Background(), nil); err != nil {
		return nil, fmt.Errorf("mint the GitHub App token: %w", err)
	}
	src.TokenFn = func(ctx context.Context) (string, error) { return conf.Token(ctx, nil) }
	return src, nil
}

// amqpPublisher publishes to the events exchange in confirm mode, waiting for
// the broker's ack — the same pattern as cmd/github-bridge, so a message the
// broker did not take is reported as a failure and the next poll retries it
// with the same deterministic message id.
type amqpPublisher struct {
	conn *amqp.Connection
	log  *slog.Logger
}

func amqpPublisherFor(ctx context.Context, log *slog.Logger) (*amqpPublisher, error) {
	url := envOr("RABBITMQ_URL", "amqp://localhost:5672")
	conn, err := amqp.Dial(url)
	if err != nil {
		return nil, fmt.Errorf("dial rabbitmq: %w", err)
	}
	ch, err := conn.Channel()
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("open channel: %w", err)
	}
	if err := ch.ExchangeDeclare("events", "topic", true, false, false, false, nil); err != nil {
		conn.Close()
		return nil, fmt.Errorf("declare events exchange: %w", err)
	}
	_ = ctx
	return &amqpPublisher{conn: conn, log: log}, nil
}

func (p *amqpPublisher) Close() { _ = p.conn.Close() }

func (p *amqpPublisher) Publish(ctx context.Context, m ghpoll.Message) error {
	ch, err := p.conn.Channel()
	if err != nil {
		return fmt.Errorf("open channel: %w", err)
	}
	defer ch.Close()
	if err := ch.Confirm(false); err != nil {
		return fmt.Errorf("confirm mode: %w", err)
	}
	confirms := make(chan amqp.Confirmation, 1)
	ch.NotifyPublish(confirms)
	pub := amqp.Publishing{
		ContentType:  "application/json",
		Body:         m.Body,
		DeliveryMode: amqp.Persistent,
		MessageId:    m.MessageID,
		Timestamp:    time.Now(),
	}
	if err := ch.PublishWithContext(ctx, "events", m.RoutingKey, false, false, pub); err != nil {
		return fmt.Errorf("publish %s: %w", m.RoutingKey, err)
	}
	select {
	case cf := <-confirms:
		if !cf.Ack {
			return fmt.Errorf("broker nacked %s", m.RoutingKey)
		}
	case <-time.After(10 * time.Second):
		return fmt.Errorf("timed out waiting for confirm of %s", m.RoutingKey)
	case <-ctx.Done():
		return fmt.Errorf("waiting for confirm of %s: %w", m.RoutingKey, ctx.Err())
	}
	return nil
}

// dryPublisher logs the events a poll would have published and takes them.
type dryPublisher struct{ log *slog.Logger }

func (d dryPublisher) Publish(ctx context.Context, m ghpoll.Message) error {
	d.log.Info("dry-run event", "routing_key", m.RoutingKey, "delivery_id", m.MessageID, "body", string(m.Body))
	return nil
}

func loadOrFresh(path, repo string) (*ghpoll.State, error) {
	s, err := ghpoll.LoadState(path)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return ghpoll.NewState(repo), nil
	}
	if s.Repo != "" && s.Repo != repo {
		return nil, fmt.Errorf("state %s belongs to repo %q, this run polls %q — use a different -state", path, s.Repo, repo)
	}
	s.Repo = repo
	return s, nil
}

func parseSince(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, fmt.Errorf("-migrate needs -since RFC3339 (e.g. -since 2026-12-12T00:00:00Z)")
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse -since: %w", err)
	}
	return t, nil
}

func reportMigrate(log *slog.Logger, res ghpoll.MigrateResult, err error) error {
	log.Info("migrate done", "seeded", res.Seeded, "replayed", len(res.Replayed),
		"published", res.Published, "skipped", res.Skipped, "errors", len(res.Errors))
	for _, e := range res.Replayed {
		log.Info("migrated", "pr", e.PR.Number, "action", e.Action, "title", e.PR.Title)
	}
	return err
}

func signalContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ch
		cancel()
	}()
	return ctx, cancel
}

func home() string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h
	}
	return "/home/agent"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstNonInt(vals ...int) int {
	for _, v := range vals {
		if v != 0 {
			return v
		}
	}
	return 0
}

func atoiOr(s string, def int) int {
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		return def
	}
	return n
}
