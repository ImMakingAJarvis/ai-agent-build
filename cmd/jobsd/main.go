// Command jobsd is the queue's daemon side (card pgq-17). It runs the
// loops the stores' write paths deliberately do not run themselves:
//
//   - the relay: job_outbox rows (inserted by the store's rules, woken by
//     the schema's pg_notify trigger) become RabbitMQ doorbells on the
//     dispatch exchange, confirmed before the pass commits, marked
//     published with a `dispatched` ledger event;
//   - the reaper: every 15s the store's Recover() puts expired-lease
//     in-flight jobs back to ready (db/dbonly modes — the file store
//     reaps its own);
//   - the back-off timer: every 15s, ready jobs whose not_before passed
//     since the last tick get one doorbell row each (rule 5);
//   - the mirror pass: every 2s in db mode, jobs whose row or coordination
//     files changed after the cursor — writes by OTHER nodes — are
//     rewritten into this node's file mirror;
//   - housekeeping: hourly, published outbox rows and unseen worker rows
//     older than 7 days are deleted.
//
// Metrics and /healthz serve on :9113 (LISTEN_ADDR overrides). The
// process owns no leases and claims no jobs: it is plumbing, and every
// loop is idempotent — a restart re-relays pending rows (at-least-once,
// the message id dedupes) and re-mirrors files (converges on the row).
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/infra"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

const (
	defaultListenAddr = ":9113"

	relayTick     = 2 * time.Second  // outbox pass cadence (LISTEN wakes it sooner)
	reapTick      = 15 * time.Second // expired-lease reaper
	timerTick     = 15 * time.Second // back-off timer (rule 5)
	mirrorTick    = 2 * time.Second  // db-mode file mirror pass
	housekeepTick = time.Hour        // outbox/worker retention sweep

	// mirrorCatchup is how far back the first mirror pass looks after a
	// start: the cursor is in memory (every node's jobsd mirrors its own
	// files; a shared cursor would let one node's restart blind another),
	// so a restart re-mirrors the last hour of changes and converges.
	mirrorCatchup = time.Hour
)

// metrics is jobsd's exported shape (card pgq-17).
type metrics struct {
	outboxPending prometheus.Gauge
	outboxOldest  prometheus.Gauge
	doorbells     *prometheus.CounterVec
	leasesExpired prometheus.Counter
	mirrorErrors  prometheus.Counter
}

func newMetrics(reg prometheus.Registerer) *metrics {
	m := &metrics{
		outboxPending: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "jobsd_outbox_pending",
			Help: "job_outbox rows not yet confirmed as doorbells.",
		}),
		outboxOldest: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "jobsd_outbox_oldest_seconds",
			Help: "Age of the oldest pending outbox row, in seconds.",
		}),
		doorbells: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "jobsd_doorbells_total",
			Help: "Doorbells published, by the job's pool.",
		}, []string{"pool"}),
		leasesExpired: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "jobsd_leases_expired_total",
			Help: "In-flight leases the reaper returned to ready.",
		}),
		mirrorErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "jobsd_mirror_errors_total",
			Help: "Mirror-pass failures (queries and per-job rewrites).",
		}),
	}
	reg.MustRegister(m.outboxPending, m.outboxOldest, m.doorbells, m.leasesExpired, m.mirrorErrors)
	return m
}

// doorbellSender is the jobdb.DoorbellSender over a fresh AMQP channel
// per call — the pattern this repo's publishers use (one channel per
// publish; PublishDoorbell turns confirm mode on and registers its own
// listener, which a reused channel would accumulate).
type doorbellSender struct{ conn *queue.Conn }

func (s *doorbellSender) Declare(ctx context.Context, routingKey string) error {
	ch, err := s.conn.NewChannel()
	if err != nil {
		return err
	}
	defer ch.Close()
	return queue.DeclareDispatch(ch, routingKey)
}

func (s *doorbellSender) SendDoorbell(ctx context.Context, routingKey string, d jobdb.Doorbell) error {
	ch, err := s.conn.NewChannel()
	if err != nil {
		return err
	}
	defer ch.Close()
	return queue.PublishDoorbell(ch, routingKey, d)
}

// poolLabel is the doorbells_total label: the job's pool, or the routing
// key's pool when the job row is already gone.
func poolLabel(d jobdb.Doorbell, routingKey string) string {
	if d.Pool != "" {
		return d.Pool
	}
	pool, _, _ := strings.Cut(routingKey, ".")
	if pool == "" {
		return "unknown"
	}
	return pool
}

func main() {
	log.SetPrefix("jobsd: ")
	log.SetFlags(log.LUTC | log.Lmicroseconds)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = defaultListenAddr
	}

	// The store: Recover() (reaper) and MirrorJob() (mirror pass) live
	// here; the mode it resolves decides which loops run.
	store, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	mode := store.Mode()
	log.Printf("store mode %q, data dir %s", mode, agentjob.DataDir())

	// The pool: relay, timer, housekeeping, lease count, stats. A failure
	// here is fatal on purpose — compose's restart policy is the retry,
	// and a jobsd without its database has nothing to do.
	dsn, err := infra.PostgresDSNFor("jobsd")
	if err != nil {
		log.Fatalf("postgres dsn: %v", err)
	}
	pool, err := jobdb.Open(ctx, dsn)
	if err != nil {
		log.Fatalf("postgres: %v", err)
	}
	defer pool.Close()
	if err := jobdb.Require(ctx, pool, 1); err != nil {
		log.Fatalf("schema: %v", err)
	}

	// The broker: doorbells. Same story — NewConn dials now; a failure
	// exits and compose retries.
	conn, err := queue.NewConn()
	if err != nil {
		log.Fatalf("rabbitmq: %v", err)
	}
	defer conn.Close()

	reg := prometheus.NewRegistry()
	m := newMetrics(reg)
	sender := &doorbellSender{conn: conn}
	sendingSender := &countingSender{DoorbellSender: sender, m: m}

	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := pool.Ping(pingCtx); err != nil {
			http.Error(w, "postgres: "+err.Error(), http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	go func() {
		log.Printf("listening on %s", addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen %s: %v", addr, err)
		}
	}()

	relay := jobdb.NewRelay(pool, sendingSender)
	relayWake := make(chan struct{}, 1)
	go listenNotify(ctx, pool, relayWake)

	relayPass := func() {
		n, err := relay.Pass(ctx)
		if err != nil {
			log.Printf("relay pass: %v", err)
		} else if n > 0 {
			log.Printf("relay: %d doorbell(s)", n)
		}
		pending, oldest, err := jobdb.OutboxStats(ctx, pool)
		if err != nil {
			log.Printf("outbox stats: %v", err)
			return
		}
		m.outboxPending.Set(float64(pending))
		m.outboxOldest.Set(oldest)
	}

	reapPass := func() {
		if mode != agentjob.ModeDB && mode != agentjob.ModeDBOnly {
			return // the file store reaps its own
		}
		n, err := jobdb.ExpiredLeaseCount(ctx, pool, store.JobLeaseSeconds())
		if err != nil {
			log.Printf("lease count: %v", err)
			return
		}
		if err := store.Recover(); err != nil {
			log.Printf("reap: %v", err)
			return
		}
		if n > 0 {
			m.leasesExpired.Add(float64(n))
			log.Printf("reap: %d expired lease(s) returned to ready", n)
		}
	}

	// The timer's window is half-open on (last, now]; starting one tick
	// back covers a not_before that passed just before the start.
	last := time.Now().UTC().Add(-timerTick)
	timerPass := func() {
		now := time.Now().UTC()
		n, err := jobdb.ExpireBackoffs(ctx, pool, last, now)
		last = now
		if err != nil {
			log.Printf("backoff timer: %v", err)
			return
		}
		if n > 0 {
			log.Printf("backoff timer: %d row(s)", n)
		}
	}

	mirrorCursor := time.Now().UTC().Add(-mirrorCatchup)
	mirrorPass := func() {
		if mode != agentjob.ModeDB {
			return // files/dual write the files themselves; dbonly has none
		}
		ids, next, err := jobdb.JobsTouchedSince(ctx, pool, mirrorCursor)
		if err != nil {
			m.mirrorErrors.Inc()
			log.Printf("mirror pass: %v", err)
			return // the cursor stays; the next pass re-reads the window
		}
		for _, id := range ids {
			if err := store.MirrorJob(id); err != nil {
				m.mirrorErrors.Inc()
				log.Printf("mirror %s: %v", id, err)
			}
		}
		mirrorCursor = next
	}

	housekeepPass := func() {
		outbox, workers, err := jobdb.Housekeep(ctx, pool)
		if err != nil {
			log.Printf("housekeep: %v", err)
			return
		}
		if outbox > 0 || workers > 0 {
			log.Printf("housekeep: %d outbox row(s), %d worker row(s)", outbox, workers)
		}
	}

	tRelay := time.NewTicker(relayTick)
	tReap := time.NewTicker(reapTick)
	tTimer := time.NewTicker(timerTick)
	tMirror := time.NewTicker(mirrorTick)
	tHouse := time.NewTicker(housekeepTick)
	defer tRelay.Stop()
	defer tReap.Stop()
	defer tTimer.Stop()
	defer tMirror.Stop()
	defer tHouse.Stop()

	relayPass() // drain any backlog before waiting for a wake
	for {
		select {
		case <-ctx.Done():
			log.Printf("shutting down")
			return
		case <-relayWake:
			relayPass()
		case <-tRelay.C:
			relayPass()
		case <-tReap.C:
			reapPass()
		case <-tTimer.C:
			timerPass()
		case <-tMirror.C:
			mirrorPass()
		case <-tHouse.C:
			housekeepPass()
		}
	}
}

// countingSender counts the doorbells it publishes, by pool label.
type countingSender struct {
	jobdb.DoorbellSender
	m *metrics
}

func (s *countingSender) SendDoorbell(ctx context.Context, routingKey string, d jobdb.Doorbell) error {
	if err := s.DoorbellSender.SendDoorbell(ctx, routingKey, d); err != nil {
		return err
	}
	s.m.doorbells.WithLabelValues(poolLabel(d, routingKey)).Inc()
	return nil
}

// listenNotify holds one pool connection on LISTEN job_outbox and pokes
// relayWake for every notification (coalesced: the pass drains whatever
// committed). A dropped connection or a cancelled context ends the inner
// loop; the outer one re-acquires, so a database restart costs at most the
// 2s tick until notifications flow again.
func listenNotify(ctx context.Context, pool *pgxpool.Pool, wake chan<- struct{}) {
	for ctx.Err() == nil {
		conn, err := pool.Acquire(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("listen acquire: %v", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(relayTick):
			}
			continue
		}
		pgconn := conn.Conn()
		if _, err := pgconn.Exec(ctx, "LISTEN job_outbox"); err != nil {
			conn.Release()
			if ctx.Err() != nil {
				return
			}
			log.Printf("listen: %v", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(relayTick):
			}
			continue
		}
		for {
			if _, err := pgconn.WaitForNotification(ctx); err != nil {
				if ctx.Err() == nil {
					log.Printf("listen wait: %v", err)
				}
				break
			}
			select {
			case wake <- struct{}{}:
			default: // a pass is already queued; it drains everything
			}
		}
		conn.Release()
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}