// queue.go is the Queue read endpoint (card m5-6g): GET /v1/queue
// answers the full ready order with a reason for each task — the
// scheduler's Explain list (sched.Entry, cards m5-6b/m5-6e) joined with
// each job's title from the store.
package api

import (
	"net/http"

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

// queueAnswer is the GET /v1/queue answer (card m5-6g): the ready order.
// Card m5-6h adds the "backlog" field.
type queueAnswer struct {
	Queue []QueueItem `json:"queue"`
}

// handleQueue serves GET /v1/queue (card m5-6g): {"queue":[QueueItem...]}
// in Entry order. A nil Queue answers 200 with an empty queue (the
// "queue" key is [], not null); the titles come from Store.Get(id).Title,
// empty when the job is gone. A Queue error is 500
// {"error":"queue: <msg>"}. Every string passes the Redactor (writeJSON).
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
	s.writeJSON(w, queueAnswer{Queue: items})
}
