package main

// wait.go — `jarvis-jobs next -wait D` (card pgq-18). The pickers used to
// poll: agent-run's loop slept 60 s between `next` calls, so a job that
// became ready sat up to a minute before a round picked it up, and the
// queue's own outbox (pgq-9) already rang a doorbell nobody listened to.
//
// The wait closes that gap without giving up the poll. It drains first —
// a job already ready is taken at once, exactly as before — and only then
// listens on the dispatch hints jobsd publishes. The first hint ends the
// wait, the consumers are cancelled and the picker runs again, because a
// hint is a nudge, not the work: the truth is the jobs table, and a picker
// that woke for a job another worker already claimed simply keeps waiting.
// When D passes with nothing runnable the command exits 1, so the caller's
// "no job" branch is unchanged.
//
// The broker is an optimisation, never a dependency. If it is down the
// wait says so once on stderr and polls the jobs table every 30 s until
// the deadline — the poll is a table read, not a broker call — so a dead
// RabbitMQ costs latency, not work.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/infra"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// pollInterval is how often a picker retries when the broker is unavailable
// (the spec's 30 s), capped by the wait's remaining time. A var so the
// tests can shorten it; production never changes it.
var pollInterval = 30 * time.Second

// doorbellSource waits for a dispatch hint. The broker implementation is
// brokerDoorbells; tests substitute a channel so the wait can be checked
// without RabbitMQ.
type doorbellSource interface {
	// Wait blocks until a hint arrives (nil) or the wait fails — the
	// broker unreachable, the link dropped, or ctx ended.
	Wait(ctx context.Context, keys []string) error
}

// brokerDoorbells waits on the real broker: one connection, one channel,
// prefetch 1, a consumer per queue.
type brokerDoorbells struct{ url string }

// Wait implements doorbellSource.
func (b brokerDoorbells) Wait(ctx context.Context, keys []string) error {
	return queue.WaitDoorbell(ctx, b.url, keys)
}

// dispatchKeys are the queue names this worker consumes: every pool it
// serves, both the "anywhere" hint and the one pinned to this node.
func dispatchKeys(pools []string, node string) []string {
	if node == "" {
		node = agentjob.Node()
	}
	keys := make([]string, 0, 2*len(pools))
	for _, p := range pools {
		keys = append(keys, queue.DispatchQueueName(p+"."+agentjob.AffinityAny))
		keys = append(keys, queue.DispatchQueueName(p+"."+node))
	}
	return keys
}

// nextWait is `next -wait`: drain, then listen, then drain again, until d
// has passed. It returns the job, or nil when the deadline passed with
// nothing runnable (the caller exits 1).
func nextWait(store *agentjob.Store, lane string, pools []string, d time.Duration, src doorbellSource) (*agentjob.Job, error) {
	pick := func() (*agentjob.Job, error) { return nextRunnableLane(store, lane, pools) }

	// 1. Drain first: a ready job is taken without waiting for a hint.
	j, err := pick()
	if err != nil || j != nil {
		return j, err
	}
	if d <= 0 {
		return nil, nil
	}

	keys := dispatchKeys(pools, agentjob.Node())
	deadline := time.Now().Add(d)
	warned := false
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), remaining)
		err := src.Wait(ctx, keys)
		cancel()
		if err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			// The broker is not there: say it once, then poll.
			if !warned {
				warned = true
				// A missing queue is not a dead broker: jobsd declares the
				// dispatch.* queues, so before it runs (or after a vhost
				// reset) the consume answers 404. Same fallback either way,
				// a different line — "broker unavailable" would send the
				// next debugger to RabbitMQ.
				reason := "broker unavailable"
				if errors.Is(err, queue.ErrQueueNotDeclared) {
					reason = "no dispatch queues on the broker yet"
				}
				fmt.Fprintf(os.Stderr, "dispatch: %s (%s), polling every %s\n",
					reason, redactBrokerError(err), pollInterval)
			}
			if sleepFor(time.Now().Add(pollInterval), deadline) {
				return nil, nil
			}
			// The poll is a table read, not a broker call: a job that became
			// ready while the broker was down is picked up here. Skipping
			// this is what made "a dead RabbitMQ costs latency, not work"
			// false — the loop slept and re-waited without ever looking at
			// the table (pgq-20 finding).
			j, err := pick()
			if err != nil {
				return nil, err
			}
			if j != nil {
				return j, nil
			}
			continue
		}
		// A hint (or the deadline): look at the table again.
		j, err := pick()
		if err != nil {
			return nil, err
		}
		if j != nil {
			return j, nil
		}
	}
}

// sleepFor waits until at least `until` has passed, reporting whether the
// deadline came first (true: stop waiting).
func sleepFor(until, deadline time.Time) bool {
	remaining := time.Until(until)
	if remaining > time.Until(deadline) {
		remaining = time.Until(deadline)
	}
	if remaining <= 0 {
		return true
	}
	time.Sleep(remaining)
	return !time.Now().Before(deadline)
}

// redactBrokerError strips credentials from an error that may quote the
// broker URL (an amqp dial error names the host, and the URL carries the
// password). infra.Redact does the same job for a URL the caller holds;
// this covers a message that merely mentions one.
func redactBrokerError(err error) string {
	msg := err.Error()
	for _, part := range strings.Fields(msg) {
		i := strings.Index(part, "://")
		if i <= 0 {
			continue
		}
		// Trim the punctuation a message puts around the URL so the
		// userinfo is still recognised.
		word := strings.TrimRight(part, ".,;:)'\"")
		if w := strings.Trim(word, "(["); w != word {
			word = w
		}
		if red := infra.Redact(word); red != word {
			msg = strings.ReplaceAll(msg, word, red)
		}
	}
	return msg
}
