package web

import (
	"fmt"
	"html/template"
	"net/http"
	"time"
)

// queueRow is one ready-task row prepared for the template (card m5-6m):
// where it stands in the order and why — the position, the id and title,
// the class, the effective priority to one decimal, the pinned tag (Pin
// > 0) and the starts-now tag (the loop dispatches it next), and the
// Reason text. No escaping worries: html/template auto-escapes every
// value.
type queueRow struct {
	ID        string
	Title     string
	Class     string
	Position  int
	Priority  string
	Pinned    bool
	StartsNow bool
	Reason    string
}

// backlogRow is one parked job of the Backlog list (card m5-6m): the id
// and title, the Kind ("held", "blocked", "nightly" or "parked"), the
// Reason and Since (RFC3339, empty when the store has no parked-at time)
// — Since renders as a <time datetime> the page's script turns into the
// viewer's local timezone with moment, so the page shows no raw UTC.
type backlogRow struct {
	ID     string
	Title  string
	Kind   string
	Reason string
	Since  string
}

// queueData is what the Queue page template receives (card m5-6m): the
// ready order with each task's reason, the backlog as a separate list,
// and APIError when the read failed — the page then renders a banner,
// not a 500.
type queueData struct {
	PageData
	QueueCount   int
	QueueRows    []queueRow
	BacklogCount int
	BacklogRows  []backlogRow
	APIError     string
}

// queueTemplates is the layout with only the Queue page (card m5-6m):
// the set's "content" is queue.html's. The Overview, Waiting and Queue
// pages each redefine the layout's "content" block, and the last
// definition parsed wins, so each page keeps its own template set
// (pageTemplates in web.go is the Overview's, waitingTemplates in
// waiting.go the Waiting's).
var queueTemplates = template.Must(template.ParseFS(assets,
	"templates/layout.html", "templates/queue.html"))

// queuePage serves GET /ui/queue (card m5-6m): the full ready order with
// why each task stands where it does, and the backlog — the parked jobs
// out of the order — as a separate list. The page is read only: no
// forms, no writes; rows carry data-id and the queue rows the class
// qrow for the later cards (m5-6n, m5-6o). ?fragment=1 executes only the
// "content" template: the <main> block the page's script swaps in after
// every /ui/events event it listens for, including the "queue" event
// loopd publishes on every queue write.
type queuePage struct {
	client Client
}

func (p queuePage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := queueData{PageData: PageData{AsOf: time.Now().UTC().Format(time.RFC3339)}}
	q, err := p.client.Queue(r.Context())
	if err != nil {
		data.APIError = err.Error()
	} else {
		data.QueueCount = len(q.Queue)
		for _, it := range q.Queue {
			data.QueueRows = append(data.QueueRows, queueRow{
				ID:        it.ID,
				Title:     it.Title,
				Class:     it.Class,
				Position:  it.Position,
				Priority:  fmt.Sprintf("%.1f", it.Effective),
				Pinned:    it.Pin > 0,
				StartsNow: it.Starts,
				Reason:    it.Reason,
			})
		}
		data.BacklogCount = len(q.Backlog)
		for _, b := range q.Backlog {
			data.BacklogRows = append(data.BacklogRows, backlogRow{
				ID:     b.ID,
				Title:  b.Title,
				Kind:   b.Kind,
				Reason: b.Reason,
				Since:  b.Since,
			})
		}
	}
	tpl := queueTemplates
	if r.URL.Query().Get("fragment") == "1" {
		if frag := queueTemplates.Lookup("content"); frag != nil {
			tpl = frag
		}
	}
	if err := tpl.Execute(w, data); err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
	}
}
