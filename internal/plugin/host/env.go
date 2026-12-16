// The production plugin.Env (plg-4, docs/work-board/plugins-plan.md):
// everything a plugin's Handle may do, wired from explicitly injected
// dependencies — no global init, no package-level singletons — so tests
// pass fakes and plugind (plg-5) wires the real stack: a confirmed
// publisher for events, agentjob.Store for job records, the board
// outbox for Plane comments, the chat DM path for owner notifies, and
// the Redis client for board reads and claims.
//
// Nothing here runs a model, and every method wraps its errors with the
// plugin id and the operation, so a Handle failure says which plugin
// did what to whom.
package host

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/redis/go-redis/v9"
)

// Compile-time assertion: the concrete Env is the plugin.Env plugins
// receive from Handle.
var _ plugin.Env = (*Env)(nil)

// Env is the production plugin.Env. Build it with NewEnv; the zero
// value is not usable.
type Env struct {
	id      string
	values  func() plugin.Values
	publish publisher
	jobs    jobStore
	board   func(ref, model, msg string) error
	notify  func(ctx context.Context, text string) error
	rdb     *redis.Client
	log     *slog.Logger
}

// Deps are Env's injected dependencies. Publish, Jobs, Board and Notify
// are the seams a plugin actually drives; a nil one makes the matching
// Env method return an error naming the unwired capability rather than
// panicking inside a delivery. Redis may be nil (JARVIS_REDIS off) —
// Env.Redis then returns nil and plugins must check. Log defaults to
// slog.Default with a plugin=<id> attribute.
type Deps struct {
	// Publish sends events (the breaker's tripped notification and a
	// plugin's own publishes). Production: NewConfirmedPublisher over
	// the queue.Conn, or a *queue.EventPublisher built with
	// NewEventPublisher(conn, "plugin:<id>") for fire-and-forget
	// lifecycle events — both satisfy the publisher seam.
	Publish publisher
	// Jobs is the agent job store: Ingest/Get for the Env's own methods,
	// RecordResult/Wake for the record-then-wake path.
	Jobs jobStore
	// Board queues a Plane comment (boardnote.Post: the outbox, best
	// effort — a missing Plane config is a nil, not an error).
	Board func(ref, model, msg string) error
	// Notify DMs the owner (the chat.Discord.Notify path, which caps at
	// the Discord message length by chunking).
	Notify func(ctx context.Context, text string) error
	// Redis is the client for board reads and claims (NewRedisClient
	// builds it from $JARVIS_REDIS); nil disables it.
	Redis *redis.Client
	// Log receives the Env's structured logs; the plugin id is added as
	// an attribute either way.
	Log *slog.Logger
}

// NewEnv builds the production Env for plugin <id>. values resolves the
// plugin's settings (manifest defaults merged with the stored ones) on
// every Values call — the host reloads settings.json between deliveries,
// so the resolver, not a snapshot, is what the plugin reads. It is
// optional: a nil resolver yields empty Values.
func NewEnv(id string, values func() plugin.Values, deps Deps) *Env {
	log := deps.Log
	if log == nil {
		log = slog.Default()
	}
	return &Env{
		id:      id,
		values:  values,
		publish: deps.Publish,
		jobs:    deps.Jobs,
		board:   deps.Board,
		notify:  deps.Notify,
		rdb:     deps.Redis,
		log:     log.With(slog.String("plugin", id)),
	}
}

// publisher is the publish seam. *queue.EventPublisher (fire-and-forget,
// stamps its own source) and *ConfirmedPublisher (persistent, broker
// confirmed) both satisfy it.
type publisher interface {
	Publish(ctx context.Context, e queue.Event) error
}

// ConfirmedConn is the publish side of queue.Conn a plugin's events ride:
// PublishEventConfirmed publishes persistent and waits for the broker's
// confirm, for the publishers that must not lose an event. *queue.Conn
// implements it.
type ConfirmedConn interface {
	PublishEventConfirmed(ctx context.Context, e queue.Event) error
}

// ConfirmedPublisher is the production publish seam: every event goes
// out persistent and confirmed. A plugin's Publish is an operation
// result — the host acks the delivery as soon as Handle returns nil — so
// a fire-and-forget publish could silently drop an event the plugin
// believes it published. Source stamping is the Env's job (it knows the
// plugin id); this adapter only confirms.
type ConfirmedPublisher struct {
	conn ConfirmedConn
}

// NewConfirmedPublisher wires the confirmed publisher over a broker
// connection (plugind's queue.Conn).
func NewConfirmedPublisher(conn ConfirmedConn) *ConfirmedPublisher {
	return &ConfirmedPublisher{conn: conn}
}

// Publish sends e confirmed; the error means the broker did not take the
// message, so the plugin can fail its delivery and let the retry budget
// decide.
func (p *ConfirmedPublisher) Publish(ctx context.Context, e queue.Event) error {
	return p.conn.PublishEventConfirmed(ctx, e)
}

// jobStore is the agent-jobs seam Env touches: Ingest and Get back the
// Env's own methods, RecordResult and Wake the record-then-wake path.
// *agentjob.Store implements it.
type jobStore interface {
	Ingest(sp agentjob.Spec) (added bool, err error)
	Get(id string) (agentjob.Job, error)
	RecordResult(id, corr, ref string) error
	Wake(id, resultRef string) (agentjob.WakeRecord, error)
}

// Values returns the plugin's settings with the manifest defaults merged
// in, resolved at call time (a settings.json reload between deliveries
// is seen by the next Values call, not cached here).
func (e *Env) Values() plugin.Values {
	if e.values == nil {
		return plugin.Values{}
	}
	return e.values()
}

// Publish sends e onto the events exchange. The source is stamped
// "plugin:<id>" on events that arrive without one (the same convention
// queue.EventPublisher uses); an event built by queue.PluginEvent keeps
// its own "plugin" source. The publish itself goes through the injected
// seam — confirmed in production (NewConfirmedPublisher), a fake in
// tests.
func (e *Env) Publish(ctx context.Context, ev queue.Event) error {
	if e.publish == nil {
		return fmt.Errorf("plugin %s: publish %s.%s: no publisher wired", e.id, ev.Kind, ev.State)
	}
	if ev.Source == "" {
		ev.Source = "plugin:" + e.id
	}
	if ev.At.IsZero() {
		ev.At = time.Now().UTC()
	}
	if err := e.publish.Publish(ctx, ev); err != nil {
		return fmt.Errorf("plugin %s: publish %s: %w", e.id, ev.RoutingKey(), err)
	}
	return nil
}

// Enqueue stores a new job in the one queue (agentjob.Store.Ingest).
// added is false when the job already exists — Ingest is idempotent, so
// a redelivered message does not duplicate work.
func (e *Env) Enqueue(sp agentjob.Spec) (added bool, err error) {
	if e.jobs == nil {
		return false, fmt.Errorf("plugin %s: enqueue %s: no job store wired", e.id, sp.ID)
	}
	added, err = e.jobs.Ingest(sp)
	if err != nil {
		return added, fmt.Errorf("plugin %s: enqueue %s: %w", e.id, sp.ID, err)
	}
	return added, nil
}

// Job loads one job record (agentjob.Store.Get).
func (e *Env) Job(id string) (agentjob.Job, error) {
	if e.jobs == nil {
		return agentjob.Job{}, fmt.Errorf("plugin %s: job %s: no job store wired", e.id, id)
	}
	j, err := e.jobs.Get(id)
	if err != nil {
		return j, fmt.Errorf("plugin %s: job %s: %w", e.id, id, err)
	}
	return j, nil
}

// Wake records the result against job id and wakes it — the switchboard's
// record-then-wake path (doWake, internal/switchboard), with its
// short-circuits: a job that is not waiting is a no-op (already woken, or
// never waited), and a job still waiting on other results
// (ErrWaitOnUnmet) is not an error — it stays parked until the rest
// arrive or its deadline passes.
//
// ref is the result's reference. When it carries a "corr:detail" shape —
// the messageboard's "board:<post id>" — the part before the first colon
// is the correlation id the result is recorded under, which is what a
// yield's --wait-on lists; the whole ref is what the wake record
// carries. A ref without a colon is recorded under itself.
func (e *Env) Wake(id, ref string) error {
	if e.jobs == nil {
		return fmt.Errorf("plugin %s: wake %s: no job store wired", e.id, id)
	}
	j, err := e.jobs.Get(id)
	if err != nil {
		return fmt.Errorf("plugin %s: wake %s: get job: %w", e.id, id, err)
	}
	if j.Status != agentjob.Waiting {
		return nil // not waiting: the result is already recorded / the round owns the message
	}
	corr := ref
	if c, _, ok := strings.Cut(ref, ":"); ok {
		corr = c
	}
	if corr != "" {
		if err := e.jobs.RecordResult(id, corr, ref); err != nil {
			return fmt.Errorf("plugin %s: wake %s: record %q: %w", e.id, id, corr, err)
		}
	}
	rec, err := e.jobs.Wake(id, ref)
	if err != nil {
		if errors.Is(err, agentjob.ErrWaitOnUnmet) {
			return nil // still waiting on other corr(s); expected
		}
		return fmt.Errorf("plugin %s: wake %s: %w", e.id, id, err)
	}
	e.log.Info("woke a job",
		"job", id, "ref", ref, "corr", corr, "reason", rec.Reason)
	return nil
}

// BoardComment queues a model-prefixed Plane comment on a work item
// through the board outbox (boardnote.Post), the comment prefixed
// "plugin:<id>" so the card says which plugin spoke. Best effort: a
// missing Plane config or an unmapped ref is a nil from the outbox, and
// the comment is an overlay on whatever the plugin's own state says.
func (e *Env) BoardComment(ref, text string) error {
	if e.board == nil {
		return fmt.Errorf("plugin %s: board comment %s: no board poster wired", e.id, ref)
	}
	if err := e.board(ref, "plugin:"+e.id, text); err != nil {
		return fmt.Errorf("plugin %s: board comment %s: %w", e.id, ref, err)
	}
	return nil
}

// Notify DMs the owner through the chat path (the Discord DM review-sweep
// uses). The seam caps: chat.Discord.Notify chunks at the Discord message
// length, so a long plugin message arrives as several DMs rather than
// failing.
func (e *Env) Notify(ctx context.Context, text string) error {
	if e.notify == nil {
		return fmt.Errorf("plugin %s: notify: no notifier wired", e.id)
	}
	if err := e.notify(ctx, text); err != nil {
		return fmt.Errorf("plugin %s: notify: %w", e.id, err)
	}
	return nil
}

// Redis returns the client for board reads and claims, or nil when
// Redis is off ($JARVIS_REDIS "off"/"none") — plugins that need it must
// check.
func (e *Env) Redis() *redis.Client { return e.rdb }

// Log returns the plugin's structured logger, carrying plugin=<id>.
func (e *Env) Log() *slog.Logger { return e.log }

// NewRedisClient builds the Env's Redis client from $JARVIS_REDIS (the
// stack convention agentjob.StreamAddr: empty means the local default,
// "off"/"none" disables Redis and yields a nil client). The client
// connects lazily, so an unreachable Redis surfaces on first use, not
// here; a malformed URL is an error.
func NewRedisClient() (*redis.Client, error) {
	addr := agentjob.StreamAddr()
	if addr == "off" || addr == "none" {
		return nil, nil
	}
	opt, err := redis.ParseURL(addr)
	if err != nil {
		return nil, fmt.Errorf("host: bad JARVIS_REDIS %q: %w", addr, err)
	}
	if opt.DialTimeout == 0 {
		opt.DialTimeout = time.Second
	}
	return redis.NewClient(opt), nil
}