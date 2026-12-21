package ghpoll

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// Message is one event on its way to the events exchange. The routing key and
// the body are the wire contract with every consumer of the webhook path
// (repo-refresh-listener, review-sweep, review-settle, review-bot); the
// message id is what a consumer dedupes a redelivery on.
type Message struct {
	RoutingKey string
	Body       []byte
	MessageID  string
}

// Publisher delivers one message. The implementation decides what "delivered"
// means — the AMQP one waits for the broker's confirm, so a message the broker
// did not take is reported as a failure and the poll retries it.
type Publisher interface {
	Publish(ctx context.Context, m Message) error
}

// Result is what one poll did. Polled is false when GitHub answered 304 and
// there was nothing to look at.
type Result struct {
	NotModified bool
	Polls       int  // PRs the page carried
	Events      int  // events published
	Seeded      bool // this poll was the seeding one (state was unseeded)
	LastPoll    time.Time
}

// Loop is the poller: one page of pull requests per tick, diffed against the
// persisted state, published to the exchange.
type Loop struct {
	Src      Source
	Pub      Publisher
	Log      *slog.Logger
	State    *State
	Path     string // state file; empty skips the save (tests, --dry-run)
	Interval time.Duration

	// Now is injectable for tests; nil means time.Now.
	Now func() time.Time

	// MaxRateLimitWait caps how long a rate-limit refusal sleeps before the
	// poll gives up and tries again on the next tick.
	MaxRateLimitWait time.Duration
}

func (l *Loop) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func (l *Loop) interval() time.Duration {
	if l.Interval <= 0 {
		return time.Minute
	}
	return l.Interval
}

// PollOnce runs one poll: fetch the page, diff it against the state, publish
// the events it implies, record the page and save.
//
// The order matters. Events are published before the state that would stop
// them being published again is saved, so a crash in between replays at most
// the last page — and the replay carries the same deterministic message id,
// which is what a consumer dedupes on. A PR whose event the broker refused is
// rolled back to its previous recorded view, so the next poll emits it again
// instead of quietly dropping the merge repo-refresh is waiting for.
func (l *Loop) PollOnce(ctx context.Context) (Result, error) {
	var res Result
	page, etag, err := l.Src.FetchPulls(ctx, l.State.ETags["pulls"])
	if err != nil {
		if errors.Is(err, ErrNotModified) {
			l.State.LastPoll = l.now()
			l.State.ConsecutiveErrors = 0
			_ = l.save()
			return Result{NotModified: true, LastPoll: l.State.LastPoll}, nil
		}
		l.State.ConsecutiveErrors++
		return res, err
	}

	// Snapshot before Update records the page: a failed publish has to be able
	// to put the PR back the way it was.
	before := make(map[string]PRState, len(l.State.PRs))
	for k, v := range l.State.PRs {
		before[k] = v
	}

	unseeded := !l.State.Seeded
	events := l.State.Update(page)
	if unseeded {
		// State.Update stays silent while unseeded (see its doc). Marking it
		// seeded now means a crash after the save does not re-seed, and a
		// crash before it re-seeds harmlessly — it emits nothing either way.
		l.State.Seeded = true
	}

	var failed []int
	for _, ev := range events {
		body := Payload(ev)
		if body == nil {
			l.Log.Error("event payload did not encode", "pr", ev.PR.Number, "action", ev.Action)
			failed = append(failed, ev.PR.Number)
			continue
		}
		err := l.Pub.Publish(ctx, Message{
			RoutingKey: "github." + prEventName(ev.Action),
			Body:       body,
			MessageID:  ev.MessageID,
		})
		if err != nil {
			l.Log.Error("publish event", "pr", ev.PR.Number, "action", ev.Action, "err", err)
			failed = append(failed, ev.PR.Number)
			continue
		}
		l.State.MarkPublished(ev.MessageID)
		res.Events++
		l.Log.Info("published event", "type", "pull_request", "action", ev.Action,
			"pr", ev.PR.Number, "title", ev.PR.Title, "delivery_id", ev.MessageID)
	}
	for _, n := range failed {
		k := fmt.Sprint(n)
		if prev, ok := before[k]; ok {
			l.State.PRs[k] = prev
		} else {
			delete(l.State.PRs, k)
		}
	}

	l.State.ETags["pulls"] = etag
	l.State.Repo = firstNonEmpty(l.State.Repo, repoOf(page))
	l.State.LastPoll = l.now()
	l.State.ConsecutiveErrors = 0
	res.Polls = len(page)
	res.Seeded = unseeded
	res.LastPoll = l.State.LastPoll
	if err := l.save(); err != nil {
		return res, err
	}
	if len(failed) > 0 {
		return res, fmt.Errorf("%d event(s) not published", len(failed))
	}
	return res, nil
}

// Run polls every Interval until ctx is done. The first poll runs immediately:
// a service that waited a whole interval before looking would report an
// unseeded, empty state for a minute after every restart, and would miss
// anything that changed while it was down. A rate-limit refusal sleeps until
// the budget is back rather than burning it on retries.
func (l *Loop) Run(ctx context.Context) error {
	l.poll(ctx)
	t := time.NewTicker(l.interval())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			l.poll(ctx)
		}
	}
}

// poll is one tick: poll, and on a rate-limit refusal wait it out (capped, so
// a long outage does not stall the loop past its own interval for long).
func (l *Loop) poll(ctx context.Context) {
	pollCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	_, err := l.PollOnce(pollCtx)
	var rl RateLimited
	switch {
	case err == nil:
	case errors.As(err, &rl):
		wait := time.Until(rl.Reset)
		if l.MaxRateLimitWait > 0 && wait > l.MaxRateLimitWait {
			wait = l.MaxRateLimitWait
		}
		l.Log.Warn("rate limited", "wait", wait.String(), "err", err)
		sleep(ctx, wait)
	default:
		l.Log.Error("poll failed", "err", err, "consecutive_errors", l.State.ConsecutiveErrors)
	}
}

// save writes the state, logging rather than failing when no path is set.
func (l *Loop) save() error {
	if l.Path == "" || l.State == nil {
		return nil
	}
	return l.State.Save(l.Path)
}

// prEventName maps a polled action to the webhook event name it stands for.
// The poller only ever synthesises pull_request actions, so this is the
// routing key's suffix; it stays a function so a future source that also
// reports reviews has one place to change.
func prEventName(action string) string { return "pull_request" }

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func repoOf(page []PR) string {
	if len(page) > 0 {
		return page[0].Repo
	}
	return ""
}

// sleep waits for d, returning true if ctx fired first (the caller then stops).
func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return false
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-t.C:
		return false
	}
}
