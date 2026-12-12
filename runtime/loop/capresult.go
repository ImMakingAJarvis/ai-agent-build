// capresult.go is the loop's per-task capability result router (card
// m6-4b): a waiter per capability op, a consumer per task on
// taskreplies.<job-id> (card m6-4a), and a per-op deadline, so a Result
// — or the deadline passing — completes the waiting capability op
// exactly once.
package loop

import (
	"context"
	"errors"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// capKey namespaces a capability waiter by job and op: the jobID is part
// of the key, so two tasks never share a waiter even when their op ids
// collide.
func capKey(jobID, opID string) string { return jobID + "\x00" + opID }

// capWaiter is one waiting capability op: the unbuffered channel that
// receives exactly one queue.Result, and the timer that delivers the
// timeout when the op's deadline passes first.
type capWaiter struct {
	ch    chan queue.Result
	timer *time.Timer
}

// AttachCapResult registers the waiter for one capability op and returns
// its channel and a cancel function. The channel is unbuffered and
// receives exactly one queue.Result: either the Result the capability
// worker published to taskreplies.<job-id> (routed by deliverCapResults,
// which blocks until this waiter receives it), or — when a non-zero
// deadline is given and it passes first — a timeout Result. The first
// delivery, a real Result or the timer, deletes the registration, so a
// late copy or a redelivery cannot complete the op twice. The returned
// function removes the waiter and stops the deadline timer; it is a no-op
// after a delivery has claimed the waiter (and safe to call twice —
// card m6-4e defers it), and a late cancel never removes a waiter that
// replaced this one.
func (l *Loop) AttachCapResult(jobID, opID string, deadline time.Time) (<-chan queue.Result, func()) {
	w := &capWaiter{ch: make(chan queue.Result)}
	if !deadline.IsZero() {
		w.timer = time.AfterFunc(time.Until(deadline), func() {
			l.capTimeout(jobID, opID)
		})
	}
	l.capMu.Lock()
	if l.capWaiters == nil {
		l.capWaiters = make(map[string]*capWaiter)
	}
	l.capWaiters[capKey(jobID, opID)] = w
	l.capMu.Unlock()

	cancel := func() {
		l.capMu.Lock()
		// Remove only THIS waiter: when a delivery already claimed it,
		// or a later attach for the same op replaced it, deleting would
		// drop someone else's registration.
		if l.capWaiters[capKey(jobID, opID)] == w {
			delete(l.capWaiters, capKey(jobID, opID))
		}
		l.capMu.Unlock()
		if w.timer != nil {
			w.timer.Stop()
		}
	}
	return w.ch, cancel
}

// claimCapWaiter removes and returns the waiter registered for
// (jobID, opID) — nil when none is — and stops its deadline timer. It is
// the single point where a registration goes away on a delivery, so the
// first delivery to claim (a real Result or the timeout) wins and every
// later one finds no waiter and drops: a waiter receives at most one
// Result.
func (l *Loop) claimCapWaiter(jobID, opID string) *capWaiter {
	l.capMu.Lock()
	defer l.capMu.Unlock()
	key := capKey(jobID, opID)
	w := l.capWaiters[key]
	if w == nil {
		return nil
	}
	delete(l.capWaiters, key)
	if w.timer != nil {
		w.timer.Stop()
	}
	return w
}

// capTimeout is the deadline timer's callback: it delivers the timeout
// Result through the same claim path as a real Result, so the deadline
// and a late Result race for the same registration and only one of them
// completes the op.
func (l *Loop) capTimeout(jobID, opID string) {
	w := l.claimCapWaiter(jobID, opID)
	if w == nil {
		return
	}
	w.ch <- queue.Result{
		CorrelationID: opID,
		Status:        queue.ResultTimeout,
		Error:         "capability deadline passed",
	}
}

// deliverCapResults routes one Result consumed from
// taskreplies.<jobID> to the waiter registered for its correlation id —
// the op id the capability tool published the request with (card
// m6-4c). When the waiter is present it sends the Result on its channel,
// blocking until the waiting op receives it. When it is not — a stale
// Result for an op that already finished, timed out or was cancelled —
// it is dropped, and nil is returned so the delivery is acked.
func (l *Loop) deliverCapResults(jobID string, res queue.Result) error {
	w := l.claimCapWaiter(jobID, res.CorrelationID)
	if w == nil {
		return nil
	}
	w.ch <- res
	return nil
}

// EnsureCapConsumer makes sure a consumer for taskreplies.<jobID> runs:
// it starts one goroutine that consumes the queue (card m6-4a) and routes
// every Result through deliverCapResults when none is running, and is a
// no-op while one is. When the consumer dies — the delivery channel
// closed, an error return — its registration is dropped and the next
// call restarts it, so a broker hiccup cannot leave a task without its
// results forever. ctx is process-lifetime: the caller passes main's
// long-lived context, never an op's context, so one op finishing never
// stops the consumer the task's other ops still need. A nil Deps.Conn
// is an error, not a panic.
func (l *Loop) EnsureCapConsumer(ctx context.Context, jobID string) error {
	if l.deps.Conn == nil {
		return errors.New("loop: no broker connection (Deps.Conn is nil): cannot consume capability results")
	}
	l.capConsumerMu.Lock()
	defer l.capConsumerMu.Unlock()
	if l.capConsumers == nil {
		l.capConsumers = make(map[string]struct{})
	}
	if _, running := l.capConsumers[jobID]; running {
		return nil
	}
	l.capConsumers[jobID] = struct{}{}
	go func() {
		defer func() {
			l.capConsumerMu.Lock()
			delete(l.capConsumers, jobID)
			l.capConsumerMu.Unlock()
		}()
		// A nil return is ctx done (process shutdown); an error is the
		// delivery channel closing — either way the registration is
		// dropped and the next EnsureCapConsumer starts a fresh one.
		_ = l.deps.Conn.ConsumeTaskReplies(ctx, jobID, func(res queue.Result) error {
			return l.deliverCapResults(jobID, res)
		})
	}()
	return nil
}
