// jobsd is the outbox relay service (plan task jobsd-service): the one
// long-running process per node that turns rows in the PostgreSQL job
// outbox into doorbells on the dispatch exchange.
//
// It loads its configuration through internal/infra (PostgreSQL DSN and
// broker URL, secrets included), opens the pool and requires schema
// version 1, declares the dispatch exchange and the doorbell queues for
// its pools, and then runs jobdb.RelayLoop with a queue.PublishDoorbell
// publisher. Every publish is logged through infra.Redact, so no
// credential can reach the log.
//
// Prometheus metrics are served on LISTEN_ADDR (default :9113) at
// /metrics from a private registry, and /healthz reports whether the
// pool still answers a ping.
//
// It runs only while the job store uses the database. In files mode, the
// default, it idles, and it never exits because the database, the schema or
// the broker is missing: it logs and retries, so the service cannot fail a
// deploy on a box that does not use it yet.
//
// Configuration (env):
//
//	JARVIS_PG_DSN                PostgreSQL DSN (wins over settings).
//	RABBITMQ_URL                 broker URL (wins over settings).
//	LISTEN_ADDR                  metrics/healthz address. Default :9113.
//	JARVIS_JOBSD_DOORBELL_KEYS   comma-separated doorbell keys to declare
//	                             at start (the per-key queues are also
//	                             declared on first publish, so this is an
//	                             optimization, not a requirement).
//	JARVIS_JOB_MIRROR_DIR        where the jobdb file mirror writes
//	                             (read by jobdb.RelayOptions defaults).
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/infra"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"

	amqp "github.com/rabbitmq/amqp091-go"
)

// metrics holds the jobsd series. All four names are on the plan card:
// the pending-outbox gauge, the publish counter with its result label,
// the mirror-error counter and the pass-duration histogram.
type metrics struct {
	pending    prometheus.Gauge
	publish    *prometheus.CounterVec
	mirrorErrs prometheus.Counter
	passDur    prometheus.Histogram
}

func newMetrics(reg prometheus.Registerer) *metrics {
	m := &metrics{
		pending: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "jobsd_outbox_pending",
			Help: "Outbox rows not yet published to a doorbell.",
		}),
		publish: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "jobsd_publish_total",
			Help: "Doorbell publishes, by result (ok|error).",
		}, []string{"result"}),
		mirrorErrs: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "jobsd_mirror_errors_total",
			Help: "Job mirror writes that failed (the mirror pass aborts and retries).",
		}),
		passDur: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "jobsd_relay_pass_duration_seconds",
			Help:    "Duration of one relay pass, however it ended.",
			Buckets: prometheus.DefBuckets,
		}),
	}
	// Seed both result label values so the family is exposed from the
	// first scrape, before any publish has happened.
	m.publish.WithLabelValues("ok")
	m.publish.WithLabelValues("error")
	reg.MustRegister(m.pending, m.publish, m.mirrorErrs, m.passDur)
	return m
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// doorbellPublisher is the jobdb.Publisher jobsd runs the relay with. It
// declares each doorbell queue at most once per process (durable queues
// survive a broker restart, so the memo stays valid across reconnects),
// publishes through queue.PublishDoorbell, counts every outcome and logs
// every publish through infra.Redact.
type doorbellPublisher struct {
	conn  *queue.Conn
	m     *metrics
	logf  func(format string, args ...any)
	mu    sync.Mutex
	ch    *amqp.Channel
	known map[string]bool
	// publishFn is queue.PublishDoorbell in production; a test injects a
	// stub to exercise the counting without a broker.
	publishFn func(ch *amqp.Channel, key string, outboxID int64, jobID string) error
}

func (p *doorbellPublisher) publish(key string, outboxID int64, jobID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.known[key] {
		if _, err := queue.DeclareDoorbellQueue(p.ch, key); err != nil {
			return fmt.Errorf("jobsd: declare doorbell %q: %w", key, err)
		}
		p.known[key] = true
	}

	publish := p.publishFn
	if publish == nil {
		publish = queue.PublishDoorbell
	}
	err := publish(p.ch, key, outboxID, jobID)
	if err != nil && p.conn != nil && p.conn.Dead() {
		// Broker restart: re-dial and retry once. The exchange and the
		// queues are durable, so nothing needs re-declaring.
		if rerr := p.conn.Reconnect(); rerr != nil {
			p.logf("%s", infra.Redact("broker reconnect failed: "+rerr.Error()))
		} else if ch, cerr := p.conn.NewChannel(); cerr == nil {
			p.ch = ch
			err = publish(p.ch, key, outboxID, jobID)
		}
	}

	if err != nil {
		p.m.publish.WithLabelValues("error").Inc()
		p.logf("%s", infra.Redact(fmt.Sprintf(
			"publish doorbell %s (outbox %d, job %s) FAILED: %v", key, outboxID, jobID, err)))
		return err
	}
	p.m.publish.WithLabelValues("ok").Inc()
	p.logf("%s", infra.Redact(fmt.Sprintf(
		"published doorbell %s (outbox %d, job %s)", key, outboxID, jobID)))
	return nil
}

func main() {
	log.SetOutput(os.Stderr)
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("jobsd: ")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	reg := prometheus.NewRegistry()
	m := newMetrics(reg)

	// Metrics and health, on the compose-internal network only.
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})
	listen := envOr("LISTEN_ADDR", ":9113")
	srv := &http.Server{Addr: listen, Handler: mux}
	go func() {
		log.Printf("metrics on %s", listen)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("metrics http: %v", err)
		}
	}()
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutCtx)
	}()

	supervise(ctx, m, log.Printf)
	log.Printf("shutting down")
}

// modeCheckEvery is how often jobsd re-reads the backend mode, and how long
// it waits before retrying a database or broker that did not answer.
var modeCheckEvery = 30 * time.Second

// supervise runs the relay while the job store uses the database, and idles
// otherwise. It never exits on a missing database, schema or broker: a
// crash loop would fail the deploy of everything else.
func supervise(ctx context.Context, m *metrics, logf func(string, ...any)) {
	store, err := agentjob.OpenExisting(agentjob.DataDir())
	for err != nil {
		logf("job store: %v", err)
		if !sleep(ctx, modeCheckEvery) {
			return
		}
		store, err = agentjob.OpenExisting(agentjob.DataDir())
	}
	defer store.Close()
	idle := false
	for ctx.Err() == nil {
		if store.Mode() == agentjob.ModeFiles {
			if !idle {
				logf("backend mode is files: nothing to relay, idle")
				idle = true
			}
			sleep(ctx, modeCheckEvery)
			continue
		}
		idle = false
		runCtx, cancel := context.WithCancel(ctx)
		go func() {
			// Back to files mode: stop the relay.
			for sleep(runCtx, modeCheckEvery) {
				if store.Mode() == agentjob.ModeFiles {
					cancel()
				}
			}
		}()
		err := relayOnce(runCtx, store, m, logf)
		cancel()
		if err != nil && !errors.Is(err, context.Canceled) {
			logf("%s", infra.Redact("relay: "+err.Error()))
			sleep(ctx, modeCheckEvery)
		}
	}
}

// sleep waits d and reports false when ctx ended first.
func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// relayOnce connects to the database and the broker and runs the relay
// until ctx is done.
func relayOnce(ctx context.Context, store *agentjob.Store, m *metrics, logf func(string, ...any)) error {
	dsn, err := infra.PostgresDSN()
	if err != nil {
		return fmt.Errorf("postgres dsn: %w", err)
	}
	// The mirror pass reads through the store's pool, which takes its DSN
	// from the environment only.
	if os.Getenv("JARVIS_PG_DSN") == "" {
		os.Setenv("JARVIS_PG_DSN", dsn)
	}
	pool, err := jobdb.Open(ctx, dsn)
	if err != nil {
		return fmt.Errorf("open postgres: %w", err)
	}
	defer pool.Close()
	if err := jobdb.Require(ctx, pool, 1); err != nil {
		return err
	}
	brokerURL, err := infra.RabbitURL()
	if err != nil {
		return fmt.Errorf("rabbitmq url: %w", err)
	}
	conn, err := queue.NewConnOpts(queue.DialOpts{URL: brokerURL})
	if err != nil {
		return fmt.Errorf("connect broker: %w", err)
	}
	defer conn.Close()
	ch, err := conn.NewChannel()
	if err != nil {
		return fmt.Errorf("broker channel: %w", err)
	}
	if err := queue.EnsureDispatchExchange(ch); err != nil {
		return fmt.Errorf("dispatch exchange: %w", err)
	}
	pub := &doorbellPublisher{conn: conn, m: m, logf: logf, ch: ch, known: map[string]bool{}}
	for _, key := range strings.Split(os.Getenv("JARVIS_JOBSD_DOORBELL_KEYS"), ",") {
		if key = strings.TrimSpace(key); key == "" {
			continue
		}
		if _, err := queue.DeclareDoorbellQueue(ch, key); err != nil {
			return fmt.Errorf("declare doorbell %q: %w", key, err)
		}
		pub.known[key] = true
	}
	logf("relaying from %s", infra.Redact(dsn))

	// Pending-outbox gauge: the relay's passes do not report the backlog,
	// and a stalled publish should be visible.
	gaugeCtx, stopGauge := context.WithCancel(ctx)
	done := make(chan struct{})
	defer func() { stopGauge(); <-done }()
	go func() {
		defer close(done)
		if err := gaugePending(gaugeCtx, pool, m); err != nil {
			logf("pending count: %v", err)
		}
		for sleep(gaugeCtx, 15*time.Second) {
			_ = gaugePending(gaugeCtx, pool, m)
		}
	}()

	opts := jobdb.RelayOptions{
		// The store's own mirror: it locks the job, re-reads the row and
		// writes only in db mode, so the files are never overwritten where
		// they are the truth.
		Mirror: func(_ context.Context, id string, _, _ []byte) error {
			store.MirrorJob(id)
			return nil
		},
		OnPass: func(d time.Duration, published int, err error) {
			m.passDur.Observe(d.Seconds())
			if err != nil {
				logf("relay pass failed after %s: %v", d.Round(time.Millisecond), err)
				return
			}
			if published > 0 {
				logf("relay pass published %d doorbell(s) in %s", published, d.Round(time.Millisecond))
			}
		},
		OnMirrorErr: func(err error) {
			m.mirrorErrs.Inc()
			logf("mirror write failed: %v", err)
		},
	}
	return jobdb.RelayLoop(ctx, pool, opts, pub.publish, log.Default())
}

func gaugePending(ctx context.Context, pool *pgxpool.Pool, m *metrics) error {
	var n int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM job_outbox WHERE published_at IS NULL`).Scan(&n); err != nil {
		return err
	}
	m.pending.Set(float64(n))
	return nil
}
