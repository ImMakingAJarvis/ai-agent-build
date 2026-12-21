package ghpoll

import (
	"context"
	"fmt"
	"time"
)

// MaxReplay caps how many events one migration may publish. A --since far
// enough in the past to reach the repo's whole history is refused rather than
// replayed: review-settle and the review-bot would see hundreds of "news" at
// once and the daily review cap would swallow the PRs that matter.
const MaxReplay = 50

// MigrateResult reports what a migration did.
type MigrateResult struct {
	Seeded    int      // PRs recorded without an event
	Replayed  []Event  // events published for the window
	Skipped   int      // PRs on the page older than since
	Published int      // events the broker took
	Errors    []string // per-event publish failures
	LastPoll  time.Time
}

// Migrate adopts the poller on a repo whose hook path never delivered — the
// state of ImMakingAJarvis/ai-agent-build since 2026-12-12, where the webhook
// was never registered (the App token gets 403 on the hooks API and
// registration needs a human with repo admin) and the 5-minute
// jarvis-repo-refresh.timer was the only working refresh path.
//
// It does two things in one pass:
//
//  1. Seeds the state from the current page, so the poller's own future polls
//     diff against reality instead of treating the repo's history as news.
//  2. Replays the events for the PRs that changed at or after `since` — the
//     merges, closes and pushes that happened while the hook path was dead and
//     that therefore never reached the exchange. This is the part that makes
//     the cutover safe to do *after* the fact: whatever the poller missed
//     before it started, the operator names a point in time and gets it back.
//
// since must be a real time. Zero would mean "replay the repo's history",
// which is refused (see MaxReplay and the seed rule in State.Update).
func (l *Loop) Migrate(ctx context.Context, since time.Time) (MigrateResult, error) {
	if since.IsZero() {
		return MigrateResult{}, fmt.Errorf("ghpoll: migrate needs a --since; refusing to replay the repo's whole history")
	}
	page, etag, err := l.Src.FetchPulls(ctx, l.State.ETags["pulls"])
	if err != nil {
		return MigrateResult{}, err
	}

	res := MigrateResult{}
	// Seed first: everything on the page is recorded, nothing emitted.
	for _, p := range page {
		l.State.Put(p.Number, p)
		res.Seeded++
	}
	l.State.Seeded = true

	var replay []Event
	for _, p := range page {
		if p.UpdatedAt.Before(since) {
			res.Skipped++
			continue
		}
		if len(replay) >= MaxReplay {
			res.Skipped++
			continue
		}
		// An event for a PR the seed just recorded: built the same way a
		// first sight of it would be, so a replayed merge carries
		// action=closed + merged=true and repo-refresh's filter accepts it.
		action := "opened"
		if p.State == "closed" {
			action = "closed"
		}
		ev := Event{Action: action, PR: p}
		ev.MessageID = l.State.MessageID(action, p)
		replay = append(replay, ev)
	}
	res.Replayed = replay

	for _, ev := range replay {
		body := Payload(ev)
		if body == nil {
			res.Errors = append(res.Errors, fmt.Sprintf("pr %d: payload did not encode", ev.PR.Number))
			continue
		}
		if err := l.Pub.Publish(ctx, Message{
			RoutingKey: "github." + prEventName(ev.Action),
			Body:       body,
			MessageID:  ev.MessageID,
		}); err != nil {
			l.Log.Error("migrate publish", "pr", ev.PR.Number, "action", ev.Action, "err", err)
			res.Errors = append(res.Errors, fmt.Sprintf("pr %d %s: %v", ev.PR.Number, ev.Action, err))
			continue
		}
		l.State.MarkPublished(ev.MessageID)
		res.Published++
		l.Log.Info("migrated event", "action", ev.Action, "pr", ev.PR.Number,
			"title", ev.PR.Title, "updated", ev.PR.UpdatedAt)
	}

	l.State.ETags["pulls"] = etag
	l.State.LastPoll = l.now()
	l.State.ConsecutiveErrors = 0
	if err := l.save(); err != nil {
		return res, err
	}
	res.LastPoll = l.State.LastPoll
	if len(res.Errors) > 0 {
		return res, fmt.Errorf("%d migrated event(s) not published", len(res.Errors))
	}
	return res, nil
}
