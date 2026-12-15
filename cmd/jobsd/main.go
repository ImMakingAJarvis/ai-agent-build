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
// jobsd exits non-zero when the database or the broker is unreachable at
// start, so the compose restart policy brings it back. Once running, a
// dead broker or an unreachable database does not end the process: the
// relay logs pass errors and retries, and the publisher re-dials once per
// pass when the broker connection is dead.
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

	// Database: infra resolves the DSN (JARVIS_PG_DSN wins), jobdb.Open
	// pings within 10s, and the schema must be at version 1. Any failure
	// exits non-zero so compose restarts us.
	dsn, err := infra.PostgresDSN()
	if err != nil {
		log.Fatalf("postgres dsn: %v", err)
	}
	pool, err := jobdb.Open(ctx, dsn)
	if err != nil {
		log.Fatalf("%s", infra.Redact("open postgres: "+err.Error()))
	}
	defer pool.Close()
	if err := jobdb.Require(ctx, pool, 1); err != nil {
		log.Fatalf("schema: %v", err)
	}
	log.Printf("connected to %s", infra.Redact(dsn))

	// Broker: infra resolves the URL, queue.NewConnOpts dials eagerly.
	brokerURL, err := infra.RabbitURL()
	if err != nil {
		log.Fatalf("rabbitmq url: %v", err)
	}
	conn, err := queue.NewConnOpts(queue.DialOpts{URL: brokerURL})
	if err != nil {
		log.Fatalf("%s", infra.Redact("connect broker: "+err.Error()))
	}
	defer conn.Close()
	ch, err := conn.NewChannel()
	if err != nil {
		log.Fatalf("broker channel: %v", err)
	}
	if err := queue.EnsureDispatchExchange(ch); err != nil {
		log.Fatalf("dispatch exchange: %v", err)
	}
	pub := &doorbellPublisher{conn: conn, m: m, logf: log.Printf, ch: ch, known: map[string]bool{}}

	// Doorbell queues for this node's pools, declared up front when the
	// operator names them; the publisher declares any other key on first
	// publish anyway.
	if keys := envOr("JARVIS_JOBSD_DOORBELL_KEYS", ""); keys != "" {
		for _, key := range strings.Split(keys, ",") {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			if _, err := queue.DeclareDoorbellQueue(ch, key); err != nil {
				log.Fatalf("declare doorbell %q: %v", key, err)
			}
			pub.mu.Lock()
			pub.known[key] = true
			pub.mu.Unlock()
			log.Printf("doorbell queue %s declared", queue.QueueName(key))
		}
	}

	// Metrics and health, on the compose-internal network only.
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		pingCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if err := pool.Ping(pingCtx); err != nil {
			http.Error(w, "pool unreachable: "+err.Error(), http.StatusServiceUnavailable)
			return
		}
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

	// Pending-outbox gauge, polled every 15s (the relay's own passes do
	// not report the backlog, and a stalled publish should be visible).
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		if err := gaugePending(ctx, pool, m); err != nil {
			log.Printf("pending count: %v", err)
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = gaugePending(ctx, pool, m)
			}
		}
	}()

	opts := jobdb.RelayOptions{
		OnPass: func(d time.Duration, published int, err error) {
			m.passDur.Observe(d.Seconds())
			if err != nil {
				log.Printf("relay pass failed after %s: %v", d.Round(time.Millisecond), err)
				return
			}
			if published > 0 {
				log.Printf("relay pass published %d doorbell(s) in %s", published, d.Round(time.Millisecond))
			}
		},
		OnMirrorErr: func(err error) {
			m.mirrorErrs.Inc()
			log.Printf("mirror write failed: %v", err)
		},
	}

	err = jobdb.RelayLoop(ctx, pool, opts, pub.publish, log.Default())
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Fatalf("relay loop: %v", err)
	}
	log.Printf("shutting down")
}

func gaugePending(ctx context.Context, pool *pgxpool.Pool, m *metrics) error {
	var n int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM job_outbox WHERE published_at IS NULL`).Scan(&n); err != nil {
		return err
	}
	m.pending.Set(float64(n))
	return nil
}
