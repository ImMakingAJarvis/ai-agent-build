// wait.go — `jarvis-jobs next -wait` (card jobs-lanes-and-next-wait).
//
// `next` answers once and exits 1 when the queue has nothing to offer,
// so agent-run's loop sleeps and asks again: a poll, forever. The relay
// publishes a doorbell when a job becomes ready, and a doorbell published
// while the loop is asleep is a wake the loop never sees. `-wait` takes
// the poll out: it drains the store first, then parks on the dispatch
// doorbells for its lane's pools and hands out the job each doorbell
// wakes.
//
// The order is the point. The drain runs BEFORE the first subscribe, and
// again after every wake, so a doorbell that was published and lost —
// dropped head, expired on its TTL, or published while no queue was
// bound — can never strand its job: the store is always read first and
// the broker is only ever a hint. When the broker is unreachable the same
// drain runs on a 30 s timer and the failure is printed once, redacted
// (a dial error carries the DSN's user and host), instead of ending the
// round.
//
// `-wait` keeps `next`'s contract: one job out, exit 0, and it does not
// claim. The claim belongs to the runner — `jarvis-jobs run <id>` takes
// it — and Store.Claim refuses a job that is not ready, so a CLI that
// claimed on the way out would make the run that follows it fail.

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

const (
	// nextWaitPoll is the fallback cadence while the broker is down. The
	// doorbell is an optimisation; the store is the truth, and a worker
	// that has lost its broker still serves the queue every 30 s.
	nextWaitPoll = 30 * time.Second

	// doorbellWait bounds one queue.WaitDoorbell call. It is generous on
	// purpose: the call re-consumes the queue on every timeout, so a
	// short bound would churn consumers for no benefit.
	doorbellWait = 5 * time.Minute

	// nextWaitMax bounds one `next -wait`. agent-run's loop also runs the
	// nightly enqueue and re-reads the full-auto flag between calls, so a
	// wait with no end would starve both: after this it answers "no job".
	nextWaitMax = time.Minute

	// defaultPool is the pool the database write path stamps on a row, so
	// its doorbells are "default.<affinity>". Every lane listens on it
	// beside its own pools; the drain still decides what the lane may run.
	defaultPool = "default"
)

// nextWaitDeps is the seam the tests drive. Every field is a function or
// a channel so the loop below can be run without a store, a broker or a
// clock: drain stands in for the store read, park for the subscription,
// tick for the poll timer.
type nextWaitDeps struct {
	// drain returns the next job this lane may offer, or nil when the
	// queue has nothing left to give.
	drain func() (*jobOut, error)
	// park subscribes to the lane's doorbells and returns a channel that
	// fires on each one. An error means the broker is unreachable and
	// the caller falls back to polling.
	park func(ctx context.Context) (<-chan struct{}, error)
	// tick is the fallback poll timer.
	tick <-chan time.Time
	// logf prints a notice. It is stderr in production.
	logf func(format string, a ...any)
}

// jobOut is the slice of a job the wait loop prints; the CLI needs the
// id and the title and nothing else, so the tests can stand one in.
type jobOut struct {
	ID    string
	Title string
}

// nextWaitLoop drains, parks, and repeats until ctx is done. It returns
// nil on a clean shutdown; a drain error is the caller's to report.
func nextWaitLoop(ctx context.Context, d nextWaitDeps, out io.Writer) error {
	announced := false
	for {
		// Drain first, always: everything the store is ready to give is
		// handed out before this worker goes to sleep on a signal.
		j, err := d.drain()
		if err != nil {
			return err
		}
		if j != nil {
			fmt.Fprintf(out, "%s\t%s\n", j.ID, j.Title)
			return nil
		}

		woke, err := d.park(ctx)
		if err != nil {
			// No broker: say so once per streak, redacted, and keep
			// serving the queue on the poll timer. A nil channel never
			// fires, so this waits on the timer alone.
			if !announced {
				d.logf("doorbells unavailable (%s) — polling every %s",
					errq.Redact(err.Error()), nextWaitPoll)
				announced = true
			}
			woke = nil
		} else {
			announced = false
		}
		// The timer runs beside the subscription, not only while it is
		// down: a worker whose connection dies mid-wait (a broker restart
		// while it is parked) still re-reads the store every 30 s instead
		// of blocking forever on a channel nobody will fire. The doorbell
		// keeps it fast; the poll keeps it alive.
		select {
		case <-ctx.Done():
			return nil
		case <-woke:
			// A doorbell is a signal, not the work: loop round to the
			// drain and read the store.
		case <-d.tick:
		}
	}
}

// cmdNextWait is `next -wait`. It answers with the first job the lane can
// offer — draining the store before it ever listens — and blocks on the
// lane's doorbells until there is one.
//
// In files mode nothing publishes doorbells, so it answers at once, exactly
// as `next` without -wait does.
func cmdNextWait(store *agentjob.Store, lane string, out io.Writer) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), nextWaitMax)
	defer cancel()
	// The loop exits on the first job it hands out, which is all agent-run
	// needs; a caller that wants the stream keeps the process alive by
	// re-invoking it. Nothing here may outlive the command.
	ticker := time.NewTicker(nextWaitPoll)
	defer ticker.Stop()
	found := false
	d := nextWaitDeps{
		drain: func() (*jobOut, error) {
			j, err := nextRunnableLane(store, lane)
			if err != nil || j == nil {
				return nil, err
			}
			found = true
			return &jobOut{ID: j.ID, Title: j.Title}, nil
		},
		park: func(ctx context.Context) (<-chan struct{}, error) {
			return parkDoorbells(ctx, lane)
		},
		tick: ticker.C,
		logf: func(format string, a ...any) {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: "+format+"\n", a...)
		},
	}
	if store.Mode() == agentjob.ModeFiles {
		j, err := d.drain()
		if err != nil || j == nil {
			return false, err
		}
		fmt.Fprintf(out, "%s\t%s\n", j.ID, j.Title)
		return true, nil
	}
	err := nextWaitLoop(ctx, d, out)
	return found, err
}

// parkDoorbells subscribes to every doorbell this lane listens on and
// returns a channel that fires on each one. It dials the broker; an error
// here means there is no broker and the caller falls back to polling.
//
// Each subscription gets its own channel: an amqp channel is not safe for
// concurrent use and every subscriber blocks in WaitDoorbell.
func parkDoorbells(ctx context.Context, lane string) (<-chan struct{}, error) {
	pools := poolsForLane(lane)
	if len(pools) == 0 {
		return nil, fmt.Errorf("lane %q offers no dispatch pool", lane)
	}
	conn, err := queue.NewConn()
	if err != nil {
		return nil, err
	}
	// The relay declares the exchange at start-up, but a consumer that
	// gets here first would bind to nothing; declaring it is idempotent.
	setup, err := conn.NewChannel()
	if err != nil {
		conn.Close()
		return nil, err
	}
	err = queue.EnsureDispatchExchange(setup)
	setup.Close()
	if err != nil {
		conn.Close()
		return nil, err
	}

	node := workerNode()
	affinities := doorbellAffinities(lane, node)
	woke := make(chan struct{}, 1)
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	keys := []string{}
	for _, pool := range pools {
		for _, aff := range affinities {
			keys = append(keys, queue.DoorbellKey(pool, aff))
		}
	}
	for _, aff := range append([]string{"photo", "igpu", "review"}, affinities...) {
		keys = append(keys, queue.DoorbellKey(defaultPool, aff))
	}
	{
		for _, key := range keys {
			qname, err := declareLaneDoorbell(conn, key)
			if err != nil {
				conn.Close()
				return nil, err
			}
			go waitDoorbellLoop(ctx, conn, qname, woke)
		}
	}
	return woke, nil
}

// declareLaneDoorbell declares and binds one doorbell queue on a channel
// of its own, which it closes: the consume below opens a fresh one, and
// an amqp channel is not safe for concurrent use.
func declareLaneDoorbell(conn *queue.Conn, key string) (string, error) {
	ch, err := conn.NewChannel()
	if err != nil {
		return "", err
	}
	defer ch.Close()
	return queue.DeclareDoorbellQueue(ch, key)
}

// waitDoorbellLoop consumes one queue until the context is done, firing
// woke on every doorbell.
func waitDoorbellLoop(ctx context.Context, conn *queue.Conn, qname string, woke chan<- struct{}) {
	for ctx.Err() == nil {
		ch, err := conn.NewChannel()
		if err != nil {
			return
		}
		_, err = queue.WaitDoorbell(ch, qname, doorbellWait)
		ch.Close()
		if err != nil {
			if errors.Is(err, queue.ErrDoorbellTimeout) {
				continue
			}
			return
		}
		select {
		case woke <- struct{}{}:
		default:
		}
	}
}

// workerNode is the node name this worker answers as: $JARVIS_NODE when
// it is set, else the hostname. It is the affinity half of a node-bound
// doorbell key ("<pool>.<node>"), the same value the workers table
// records.
func workerNode() string {
	if n := strings.TrimSpace(os.Getenv("JARVIS_NODE")); n != "" {
		return n
	}
	h, err := os.Hostname()
	if err != nil || strings.TrimSpace(h) == "" {
		return "box"
	}
	return h
}