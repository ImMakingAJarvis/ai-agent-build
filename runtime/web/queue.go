package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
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
// not a 500. ActionError (card m5-6n) is the failed action's message
// from ?error= — the 303 the queue-page write forms land on — and
// renders as its own banner, escaped.
type queueData struct {
	PageData
	QueueCount   int
	QueueRows    []queueRow
	BacklogCount int
	BacklogRows  []backlogRow
	APIError     string
	ActionError  string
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
// out of the order — as a separate list. Every queue row carries the
// card m5-6n write forms (hold, release, class, move — plain HTML forms,
// so the page works with the scripts off) and the rows the class qrow
// for the later cards (m5-6o). ?error= renders the failed action's
// message in a banner (the 303 the write forms redirect to), and
// ?fragment=1 executes only the "content" template: the <main> block the
// page's script swaps in after every /ui/events event it listens for,
// including the "queue" event loopd publishes on every queue write.
type queuePage struct {
	client Client
}

func (p queuePage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := queueData{PageData: PageData{AsOf: time.Now().UTC().Format(time.RFC3339)}}
	if e := r.URL.Query().Get("error"); e != "" {
		data.ActionError = e
	}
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

// The four queue-page write handlers (card m5-6n) — hold, release,
// class, move — are plain-form POSTs so the page works with the scripts
// off. Each checks the cross-origin rule (a present Origin header must
// name the page's own host; none is allowed, as from curl), performs
// the write through the Client, and answers 303 See Other to /ui/queue
// — a failed write lands there as ?error=, which the page renders in a
// banner, escaped.

// originOK is the cross-origin check for the queue-page POST forms
// (card m5-6n): a POST that carries an Origin header must come from the
// request's own host — the page's own forms send it, curl does not.
func originOK(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && u.Host != "" && u.Host == r.Host
}

// formID parses the form and returns its required id field. A missing
// id is an error the handler answers 400 with — the page's forms always
// send it.
func formID(r *http.Request) (string, error) {
	if err := r.ParseForm(); err != nil {
		return "", err
	}
	if id := r.FormValue("id"); id != "" {
		return id, nil
	}
	return "", errors.New("missing id")
}

// crossOrigin answers the cross-origin 403 of the queue-page POST forms.
func crossOrigin(w http.ResponseWriter) {
	http.Error(w, "cross-origin post rejected", http.StatusForbidden)
}

// queueRedirect answers an action with 303 See Other to /ui/queue,
// carrying the error as ?error= when it is non-nil.
func queueRedirect(w http.ResponseWriter, r *http.Request, err error) {
	target := "/ui/queue"
	if err != nil {
		target += "?error=" + url.QueryEscape(err.Error())
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// holdAction answers POST /ui/queue/hold (card m5-6n): the queue row's
// Hold form — its id and reason go straight to the Client.
type holdAction struct{ client Client }

func (a holdAction) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !originOK(r) {
		crossOrigin(w)
		return
	}
	id, err := formID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	queueRedirect(w, r, a.client.Hold(r.Context(), id, r.FormValue("reason")))
}

// releaseAction answers POST /ui/queue/release (card m5-6n): the Release
// button of a held backlog row.
type releaseAction struct{ client Client }

func (a releaseAction) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !originOK(r) {
		crossOrigin(w)
		return
	}
	id, err := formID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	queueRedirect(w, r, a.client.Release(r.Context(), id))
}

// queueClasses are the classes the class <select> offers (card m5-6n);
// anything else is rejected 400 without a Client call.
var queueClasses = map[string]bool{"fix": true, "build": true, "background": true}

// classAction answers POST /ui/queue/class (card m5-6n): the queue
// row's class <select> and its Set button.
type classAction struct{ client Client }

func (a classAction) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !originOK(r) {
		crossOrigin(w)
		return
	}
	id, err := formID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	class := r.FormValue("class")
	if !queueClasses[class] {
		http.Error(w, "bad class", http.StatusBadRequest)
		return
	}
	queueRedirect(w, r, a.client.SetClass(r.Context(), id, class))
}

// moveAction answers POST /ui/queue/move (card m5-6n): the queue row's
// up and down buttons. It reads the ready order, swaps the id with its
// neighbour — a no-op at the ends, no Order call — and pins the new
// full list of ids with the Client's Order.
type moveAction struct{ client Client }

func (a moveAction) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !originOK(r) {
		crossOrigin(w)
		return
	}
	id, err := formID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	dir := r.FormValue("dir")
	if dir != "up" && dir != "down" {
		http.Error(w, "bad dir", http.StatusBadRequest)
		return
	}
	q, err := a.client.Queue(r.Context())
	if err != nil {
		queueRedirect(w, r, err)
		return
	}
	ids := make([]string, 0, len(q.Queue))
	pos := -1
	for i, it := range q.Queue {
		ids = append(ids, it.ID)
		if it.ID == id {
			pos = i
		}
	}
	if pos < 0 {
		queueRedirect(w, r, fmt.Errorf("%s is not in the ready order", id))
		return
	}
	if (dir == "up" && pos == 0) || (dir == "down" && pos == len(ids)-1) {
		queueRedirect(w, r, nil) // at the end of the order: nothing to swap
		return
	}
	n := pos - 1
	if dir == "down" {
		n = pos + 1
	}
	ids[pos], ids[n] = ids[n], ids[pos]
	queueRedirect(w, r, a.client.Order(r.Context(), ids))
}

// orderRequest is the POST /ui/queue/order body (card m5-6o): the full
// top-to-bottom ids of the ready tasks as the page shows them after a drag
// — ids[0] is the top task.
type orderRequest struct {
	IDs []string `json:"ids"`
}

// orderAction answers POST /ui/queue/order (card m5-6o): the write behind
// the drag. The body is {"ids":[...]} (Content-Type application/json) — the
// full ready order the owner dragged to — and it pins that order through
// Client.Order. The same Origin rule as the m5-6n forms applies (a present
// Origin header must name the page's own host; curl sends none). 204 on
// success; 400 a body that is not JSON or has an empty ids list (before the
// Client is called — an empty list would otherwise reach Order as nil and
// clear every pin, the Unpin-all job); 409 when the order write fails, with
// the message — the flat Client interface hands the failure back as a plain
// error, so a conflict from a live loopd and a down loopd both land here.
type orderAction struct{ client Client }

func (a orderAction) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !originOK(r) {
		crossOrigin(w)
		return
	}
	var in orderRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "bad request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if len(in.IDs) == 0 {
		http.Error(w, "ids must not be empty; use Unpin all to clear", http.StatusBadRequest)
		return
	}
	if err := a.client.Order(r.Context(), in.IDs); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// unpinAction answers POST /ui/queue/unpin (card m5-6o): the page's
// "Unpin all" button — it clears every pin by calling Client.Order with
// nil, which the client turns into DELETE /v1/queue/order. The same Origin
// rule as the m5-6n forms applies. 204 on success; 409 when the clear
// fails, with the message.
type unpinAction struct{ client Client }

func (a unpinAction) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !originOK(r) {
		crossOrigin(w)
		return
	}
	if err := a.client.Order(r.Context(), nil); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
