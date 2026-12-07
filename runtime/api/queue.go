// queue.go is the Queue read endpoint (card m5-6g): GET /v1/queue
// answers the full ready order with a reason for each task — the
// scheduler's Explain list (sched.Entry, cards m5-6b/m5-6e) joined with
// each job's title from the store. Card m5-6h adds the backlog: a second
// list on the same endpoint — every parked loop job and the reason it is
// not in the order.
package api

import (
	"net/http"
	"sort"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
)

// QueueItem is one task in the GET /v1/queue answer: a sched.Entry
// (id, position, class, base, effective, pin, starts, reason) embedded
// so the JSON stays flat, plus the job's title from the store (empty
// when the job is gone). Held is set by the backlog card (m5-6h); it
// never crosses the wire.
type QueueItem struct {
	sched.Entry
	Title string `json:"title"`
	Held  bool   `json:"-"`
}

// BacklogItem is one parked loop job in the GET /v1/queue answer
// (card m5-6h): the job that is out of the ready order and why. Kind is
// one of "held", "blocked", "nightly" or "parked" (first match wins, see
// backlogItems); Reason is the human wording for it. Since would carry
// the time a held or blocked job entered its state, but the store's
// State has no parked-at time (no UpdatedAt-style field), so Since is
// always empty.
type BacklogItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Class  string `json:"class"`
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	Since  string `json:"since"`
}

// queueAnswer is the GET /v1/queue answer: the ready order (card m5-6g)
// and the backlog — every parked loop job and the reason it is not in
// the order (card m5-6h). Backlog is always an array, never null.
type queueAnswer struct {
	Queue   []QueueItem   `json:"queue"`
	Backlog []BacklogItem `json:"backlog"`
}

// handleQueue serves GET /v1/queue: {"queue":[QueueItem...],
// "backlog":[BacklogItem...]} — the ready order in Entry order (card
// m5-6g) and the parked loop jobs (card m5-6h). A nil Queue answers 200
// with an empty queue (the "queue" key is [], not null); the titles come
// from Store.Get(id).Title, empty when the job is gone. A Queue error is
// 500 {"error":"queue: <msg>"}. Every string passes the Redactor
// (writeJSON).
func (s *Server) handleQueue(w http.ResponseWriter, _ *http.Request) {
	entries := []sched.Entry{}
	if s.deps.Queue != nil {
		q, err := s.deps.Queue()
		if err != nil {
			httpError(w, http.StatusInternalServerError, "queue: %v", err)
			return
		}
		if q != nil {
			entries = q
		}
	}
	items := make([]QueueItem, 0, len(entries))
	for _, e := range entries {
		item := QueueItem{Entry: e}
		if job, err := s.deps.Store.Get(e.ID); err == nil {
			item.Title = job.Title
		}
		items = append(items, item)
	}
	s.writeJSON(w, queueAnswer{Queue: items, Backlog: s.backlogItems()})
}

// backlogItems lists the backlog (card m5-6h): every job from
// Store.List() that is parked and a loop task — spec Driver is
// DriverLoop (a job with an empty or other driver is not a loop task and
// is skipped). Kind and Reason, first match wins:
//
//   - Held set: kind "held", reason "held by you" plus ": <HeldReason>"
//     when the owner left a reason;
//   - DepBlock set: kind "blocked", reason "waiting on <dep-id>: <why>"
//     (DepBlock is "<dep-id>:<why>" from the dependency sweep, split at
//     the first ':');
//   - the nightly tag (TagNightly): kind "nightly", reason "waits for
//     the nightly gate";
//   - otherwise: kind "parked", reason "parked".
//
// Since is always empty: the store's State has no parked-at time. Order:
// held first, then blocked, nightly, parked; inside a kind by CreatedAt
// ascending, then ID. The backlog never contains a ready job. A missing
// store or a List error answers the empty backlog — the queue part still
// stands, as a title does for a gone job.
func (s *Server) backlogItems() []BacklogItem {
	items := []BacklogItem{}
	if s.deps.Store == nil {
		return items
	}
	jobs, err := s.deps.Store.List()
	if err != nil {
		return items
	}
	type row struct {
		job  agentjob.Job
		item BacklogItem
	}
	rows := make([]row, 0, len(jobs))
	for _, j := range jobs {
		if j.Status != agentjob.Parked || j.Driver != agentjob.DriverLoop {
			continue
		}
		item := BacklogItem{ID: j.ID, Title: j.Title, Class: j.Class}
		switch {
		case j.Held:
			item.Kind = "held"
			item.Reason = "held by you"
			if j.HeldReason != "" {
				item.Reason += ": " + j.HeldReason
			}
		case j.DepBlock != "":
			dep, why := j.DepBlock, ""
			if i := strings.IndexByte(dep, ':'); i >= 0 {
				why = dep[i+1:]
				dep = dep[:i]
			}
			item.Kind = "blocked"
			item.Reason = "waiting on " + dep + ": " + why
		case j.HasTag(agentjob.TagNightly):
			item.Kind = "nightly"
			item.Reason = "waits for the nightly gate"
		default:
			item.Kind = "parked"
			item.Reason = "parked"
		}
		rows = append(rows, row{job: j, item: item})
	}
	sort.Slice(rows, func(a, b int) bool {
		ra, rb := backlogRank(rows[a].item.Kind), backlogRank(rows[b].item.Kind)
		if ra != rb {
			return ra < rb
		}
		if !rows[a].job.CreatedAt.Equal(rows[b].job.CreatedAt) {
			return rows[a].job.CreatedAt.Before(rows[b].job.CreatedAt)
		}
		return rows[a].job.ID < rows[b].job.ID
	})
	for _, r := range rows {
		items = append(items, r.item)
	}
	return items
}

// backlogRank is the backlog kind order (card m5-6h): held, blocked,
// nightly, parked.
func backlogRank(kind string) int {
	switch kind {
	case "held":
		return 0
	case "blocked":
		return 1
	case "nightly":
		return 2
	default:
		return 3 // parked
	}
}
