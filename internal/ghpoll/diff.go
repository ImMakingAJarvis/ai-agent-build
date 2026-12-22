package ghpoll

import (
	"encoding/json"
	"fmt"
	"time"
)

// PR is one pull request as the poller needs it — the fields a
// github.pull_request webhook would carry for the same change. It is the
// input to Diff and the source of the published payload, so what the poller
// emits and what the webhook path emits are held to one shape.
type PR struct {
	Number    int
	UpdatedAt time.Time
	State     string // open | closed
	Merged    bool
	Draft     bool
	HeadSHA   string
	HeadRef   string
	HeadRepo  string // the head repo's full name (a fork PR's source)
	BaseRef   string
	Title     string
	URL       string
	Author    string
	Repo      string // the base repo's full name, owner/name
}

// Event is one change the poller detected: an action plus the PR as it is
// now, and the deterministic message id consumers dedupe on.
type Event struct {
	Action    string
	PR        PR
	MessageID string
}

// Update diffs one page of polled PRs against the state, records the page into
// the state, and returns the events the page implies — in the order the page
// listed them.
//
// The rules, and why:
//
//   - Unseeded state emits nothing and only records. This is the migration
//     from the hook path: adopting the poller on a repo with hundreds of PRs
//     must not publish hundreds of historical events into the exchange, where
//     review-settle and the review-bot would treat them as news. The caller
//     sets Seeded once the first poll has been recorded and saved.
//   - An unseen PR on a seeded run is new since the last poll, so it emits
//     opened (or closed, if it already is — a PR opened and merged between two
//     polls is a merge, and the merge is what repo-refresh waits for).
//   - A seen PR emits only when something a consumer acts on changed: the head
//     sha moved (synchronize), or the PR left or re-entered the open state.
//     updated_at alone is not an event — a title edit or a label would
//     otherwise re-trigger the review-bot for a PR it already reviewed.
//   - An event already published (its id is in the state) is not emitted
//     again, so a crash between publishing and saving does not double-publish.
func (s *State) Update(page []PR) []Event {
	var events []Event
	for _, p := range page {
		key := fmt.Sprint(p.Number)
		prev, seen := s.PRs[key]

		var ev *Event
		switch {
		case !s.Seeded:
			// Nothing to diff against yet: record and stay quiet.
		case !seen:
			if p.State == "closed" {
				a := "closed"
				ev = &Event{Action: a, PR: p}
			} else {
				ev = &Event{Action: "opened", PR: p}
			}
		case prev.HeadSHA != p.HeadSHA && p.State == "open":
			ev = &Event{Action: "synchronize", PR: p}
		case prev.State == "open" && p.State == "closed":
			ev = &Event{Action: "closed", PR: p}
		case prev.State == "closed" && p.State == "open":
			ev = &Event{Action: "reopened", PR: p}
		}

		if ev != nil {
			ev.MessageID = s.MessageID(ev.Action, p)
			if !s.AlreadyPublished(ev.MessageID) {
				events = append(events, *ev)
			}
		}
		s.Put(p.Number, p)
	}
	return events
}

// MessageID is the deterministic AMQP MessageId for an event. It is derived
// from the change itself (repo, PR, action, head sha), not from a wall clock
// or a random delivery id: re-deriving the same change after a restart yields
// the same id, which is what lets a consumer dedupe a message it has already
// seen. The webhook path uses GitHub's X-GitHub-Delivery instead, so the two
// paths never collide on an id and a PR change seen by both is told apart by
// (repo, number, action) downstream.
func (s *State) MessageID(action string, p PR) string {
	sha := p.HeadSHA
	if len(sha) > 12 {
		sha = sha[:12]
	}
	return fmt.Sprintf("ghpoll-%s-%d-%s-%s", s.Repo, p.Number, action, sha)
}

// Payload renders the event as the wire body the webhook path would have
// sent: the slice of the GitHub pull_request webhook that
// internal/githubevent.Parse reads, plus the top-level fields its consumers
// look at. Keeping this shape here and the parser there is the contract — a
// change to either side breaks repo-refresh, review-settle, review-bot and
// review-sweep, which all read this body.
func Payload(e Event) []byte {
	body, err := json.Marshal(payload{
		Action: e.Action,
		Number: e.PR.Number,
		PullRequest: &payloadPR{
			Number: e.PR.Number,
			Title:  e.PR.Title,
			URL:    e.PR.URL,
			Draft:  e.PR.Draft,
			Merged: e.PR.Merged,
			User:   &payloadUser{Login: e.PR.Author},
			Head:   payloadRef{Ref: e.PR.HeadRef, SHA: e.PR.HeadSHA, Repo: &payloadRepo{FullName: e.PR.HeadRepo}},
			Base:   payloadRef{Ref: e.PR.BaseRef, Repo: &payloadRepo{FullName: e.PR.Repo}},
		},
		Repository: &payloadRepo{FullName: e.PR.Repo},
	})
	if err != nil {
		// A payload of plain strings and ints cannot fail to encode; the
		// caller publishes nothing rather than an empty body.
		return nil
	}
	return body
}

// The wire shapes — the fields internal/githubevent.Parse decodes.
type payload struct {
	Action      string       `json:"action"`
	Number      int          `json:"number"`
	PullRequest *payloadPR   `json:"pull_request"`
	Repository  *payloadRepo `json:"repository"`
}

type payloadPR struct {
	Number int          `json:"number"`
	Title  string       `json:"title"`
	URL    string       `json:"html_url"`
	Draft  bool         `json:"draft"`
	Merged bool         `json:"merged"`
	User   *payloadUser `json:"user"`
	Head   payloadRef   `json:"head"`
	Base   payloadRef   `json:"base"`
}

type payloadRef struct {
	Ref  string       `json:"ref"`
	SHA  string       `json:"sha"`
	Repo *payloadRepo `json:"repo"`
}

type payloadRepo struct {
	FullName string `json:"full_name"`
}

type payloadUser struct {
	Login string `json:"login"`
}
