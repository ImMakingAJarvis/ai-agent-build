package boardoutbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
)

// Syncer drains an Outbox to Plane. Run exactly one per outbox (it lives
// in plane-bridge); it is the only caller that turns queued board writes
// into Plane API calls.
//
// Delivery rules:
//   - in order per item (Write.Key): a write that fails transiently holds
//     back the later writes for the same item until it goes through;
//   - a 429 stops the whole pass (the bot key's limit is shared by every
//     item) and the next pass waits out Retry-After;
//   - repeated state moves for one item coalesce to the last;
//   - a permanent rejection (4xx other than 429, or a ref/state that does
//     not exist) moves the write to dead/ with the error, never retried;
//   - any other failure is kept in pending/ with the error and retried
//     with exponential backoff, until MaxAge, then dead-lettered.
type Syncer struct {
	Outbox *Outbox
	// Client should be built with plane.Config{MaxRateAttempts: 1} so a
	// 429 comes straight back here instead of being slept on inside the
	// client.
	Client *plane.Client
	Log    *slog.Logger

	// Interval is the idle poll period (default 2s).
	Interval time.Duration
	// Gap is the pause between two Plane writes in one pass, so a burst of
	// queued writes does not trip the shared rate limit (default 250ms).
	Gap time.Duration
	// MaxAge dead-letters a write that has failed transiently for this
	// long since it was queued (default 72h).
	MaxAge time.Duration
	// Now and Sleep are test seams.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error

	mu          sync.Mutex
	lastPass    time.Time
	lastError   string
	pausedUntil time.Time
	sent        int64
	deadTotal   int64
	coalesced   int64
}

// PassResult is what one Drain pass did.
type PassResult struct {
	Sent      int
	Dead      int
	Failed    int // transient failures kept for retry
	Coalesced int
	// RateLimited is the wait Plane asked for (0 when no 429 was seen).
	RateLimited time.Duration
}

// Status is the syncer's view for /healthz and metrics.
type Status struct {
	Depth
	LastPass    time.Time `json:"last_pass"`
	LastError   string    `json:"last_error,omitempty"`
	PausedUntil time.Time `json:"paused_until,omitempty"`
	Sent        int64     `json:"sent_total"`
	DeadTotal   int64     `json:"dead_total"`
	Coalesced   int64     `json:"coalesced_total"`
}

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Syncer) sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	if s.Sleep != nil {
		return s.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (s *Syncer) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func durOr(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// Status reports outbox depth plus the syncer's counters.
func (s *Syncer) Status() Status {
	d, err := s.Outbox.Depth(s.now())
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{
		Depth: d, LastPass: s.lastPass, LastError: s.lastError, PausedUntil: s.pausedUntil,
		Sent: s.sent, DeadTotal: s.deadTotal, Coalesced: s.coalesced,
	}
	if err != nil {
		st.LastError = err.Error()
	}
	return st
}

// Run drains the outbox until ctx ends: a pass, then the Retry-After wait
// after a 429, else the idle interval. It holds the outbox's syncer lock
// while it runs; while another process holds it (a manual drain), Run
// waits for it.
func (s *Syncer) Run(ctx context.Context) error {
	interval := durOr(s.Interval, 2*time.Second)
	for {
		unlock, err := s.Outbox.LockSyncer()
		if err == nil {
			defer unlock()
			break
		}
		if !errors.Is(err, ErrLocked) {
			return err
		}
		s.log().Warn("board outbox: syncer lock held elsewhere, waiting")
		if err := s.sleep(ctx, 30*time.Second); err != nil {
			return nil
		}
	}
	for {
		res, err := s.Drain(ctx)
		if ctx.Err() != nil {
			return nil
		}
		wait := interval
		if err != nil {
			s.log().Error("board outbox pass failed", "err", err)
		}
		if res.RateLimited > 0 {
			wait = res.RateLimited
			s.log().Warn("board outbox: Plane rate-limited, pausing", "retry_after", wait.String())
		}
		if res.Sent+res.Dead+res.Coalesced > 0 {
			s.log().Info("board outbox pass", "sent", res.Sent, "dead", res.Dead,
				"failed", res.Failed, "coalesced", res.Coalesced)
		}
		if err := s.sleep(ctx, wait); err != nil {
			return nil
		}
	}
}

// resolved is a Plane item looked up once per pass.
type resolved struct {
	proj *plane.Project
	item *plane.WorkItem
}

// pass caches lookups for one Drain so N writes to one card cost one
// project/item resolution and one state list.
type pass struct {
	items  map[string]resolved
	states map[string][]plane.State
}

// Drain runs one delivery pass over the pending writes.
func (s *Syncer) Drain(ctx context.Context) (PassResult, error) {
	var res PassResult
	now := s.now()
	s.mu.Lock()
	paused := s.pausedUntil
	s.mu.Unlock()
	if now.Before(paused) {
		res.RateLimited = paused.Sub(now)
		return res, nil
	}

	ws, bad, err := s.Outbox.list("pending")
	if err != nil {
		return res, err
	}
	for _, name := range bad {
		s.log().Error("board outbox: unreadable write, moved to dead", "file", name)
		if err := s.Outbox.quarantine(name); err == nil {
			res.Dead++
		}
	}

	ws, dropped := coalesce(ws)
	for _, w := range dropped {
		if err := s.Outbox.remove(w); err != nil {
			return res, err
		}
		res.Coalesced++
	}

	// Group by item, keeping each item's first-seen order.
	var keys []string
	byKey := map[string][]Write{}
	for _, w := range ws {
		k := w.Key()
		if _, ok := byKey[k]; !ok {
			keys = append(keys, k)
		}
		byKey[k] = append(byKey[k], w)
	}

	p := &pass{items: map[string]resolved{}, states: map[string][]plane.State{}}
	gap := durOr(s.Gap, 250*time.Millisecond)
	if s.Gap < 0 {
		gap = 0
	}
	first := true
	defer s.record(&res)

keys:
	for _, k := range keys {
		for _, w := range byKey[k] {
			if ctx.Err() != nil {
				return res, nil
			}
			if s.now().Before(w.NextTry) {
				continue keys // the item's head is backing off; keep order
			}
			if !first {
				if err := s.sleep(ctx, gap); err != nil {
					return res, nil
				}
			}
			first = false

			err := s.apply(ctx, p, w)
			switch {
			case err == nil:
				if rmErr := s.Outbox.remove(w); rmErr != nil {
					return res, rmErr
				}
				res.Sent++
			case ctx.Err() != nil:
				return res, nil
			case plane.IsRateLimited(err):
				res.RateLimited = plane.RateLimitWait(err)
				s.setPaused(s.now().Add(res.RateLimited), err)
				return res, nil
			case permanent(err):
				s.log().Warn("board outbox: Plane rejected write, dead-lettered",
					"id", w.ID, "item", w.Item, "op", w.Op, "err", err)
				if buryErr := s.Outbox.bury(w, err.Error(), s.now()); buryErr != nil {
					return res, buryErr
				}
				res.Dead++
				// A rejected write does not block the rest of the item.
			default:
				w.Attempts++
				w.LastError = err.Error()
				if s.now().Sub(w.Created) > durOr(s.MaxAge, 72*time.Hour) {
					if buryErr := s.Outbox.bury(w, "gave up after "+fmt.Sprint(w.Attempts)+" attempts: "+err.Error(), s.now()); buryErr != nil {
						return res, buryErr
					}
					res.Dead++
					continue
				}
				w.NextTry = s.now().Add(backoff(w.Attempts))
				if upErr := s.Outbox.update(w); upErr != nil {
					return res, upErr
				}
				s.setError(err)
				res.Failed++
				continue keys // hold the item's later writes
			}
		}
	}
	return res, nil
}

func (s *Syncer) record(res *PassResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastPass = s.now()
	s.sent += int64(res.Sent)
	s.deadTotal += int64(res.Dead)
	s.coalesced += int64(res.Coalesced)
}

func (s *Syncer) setPaused(until time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pausedUntil = until
	s.lastError = err.Error()
}

func (s *Syncer) setError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastError = err.Error()
}

// backoff is the retry delay after n transient failures: 5s doubling,
// capped at 10 minutes.
func backoff(n int) time.Duration {
	d := 5 * time.Second
	for i := 1; i < n && d < 10*time.Minute; i++ {
		d *= 2
	}
	return min(d, 10*time.Minute)
}

// permanent reports whether retrying err cannot help: Plane rejected the
// request with a 4xx other than 429 (and 408 Request Timeout), or a
// project/item/state lookup found nothing.
func permanent(err error) bool {
	if errors.Is(err, plane.ErrNotFound) {
		return true
	}
	var apiErr *plane.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status >= 400 && apiErr.Status < 500 &&
			apiErr.Status != http.StatusTooManyRequests && apiErr.Status != http.StatusRequestTimeout
	}
	return false
}

// coalesce keeps only the last state move per item; earlier ones are
// returned as dropped. Comments are never coalesced. Order is preserved.
func coalesce(ws []Write) (kept, dropped []Write) {
	last := map[string]string{} // key -> id of the item's last state write
	for _, w := range ws {
		if w.Op == OpState {
			last[w.Key()] = w.ID
		}
	}
	for _, w := range ws {
		if w.Op == OpState && last[w.Key()] != w.ID {
			dropped = append(dropped, w)
			continue
		}
		kept = append(kept, w)
	}
	return kept, dropped
}

// apply sends one write to Plane.
func (s *Syncer) apply(ctx context.Context, p *pass, w Write) error {
	r, err := s.resolve(ctx, p, w)
	if err != nil {
		return err
	}
	switch w.Op {
	case OpComment:
		_, err := s.Client.AddComment(ctx, r.proj.ID, r.item.ID, w.HTML)
		return err
	case OpState:
		states, ok := p.states[r.proj.ID]
		if !ok {
			states, err = s.Client.ListStates(ctx, r.proj.ID)
			if err != nil {
				return err
			}
			p.states[r.proj.ID] = states
		}
		var st *plane.State
		for i := range states {
			if strings.EqualFold(states[i].Name, strings.TrimSpace(w.State)) {
				st = &states[i]
				break
			}
		}
		if st == nil {
			return fmt.Errorf("%w: state %q in project %s", plane.ErrNotFound, w.State, r.proj.Identifier)
		}
		if r.item.State == st.ID {
			return nil // already there
		}
		if _, err := s.Client.SetState(ctx, r.proj.ID, r.item.ID, st.ID); err != nil {
			return err
		}
		r.item.State = st.ID
		return nil
	default:
		return fmt.Errorf("%w: unknown op %q", plane.ErrNotFound, w.Op)
	}
}

// resolve finds the write's project and item, once per pass per item.
func (s *Syncer) resolve(ctx context.Context, p *pass, w Write) (resolved, error) {
	k := w.Key()
	if r, ok := p.items[k]; ok {
		return r, nil
	}
	proj, ref, err := plane.ResolveItemRef(ctx, s.Client, strings.TrimSpace(w.Project), strings.TrimSpace(w.Item))
	if err != nil {
		return resolved{}, err
	}
	item, err := plane.WorkItemByRef(ctx, s.Client, proj.ID, ref)
	if err != nil {
		return resolved{}, err
	}
	r := resolved{proj: proj, item: item}
	p.items[k] = r
	return r, nil
}
