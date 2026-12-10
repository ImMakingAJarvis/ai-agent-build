// task.go is the Task page (card m9-6f): GET /ui/task/{id} renders one
// runtime task — its header (title, state, class, priority, driver,
// created), the conversation log, the ops table and the approvals panel
// with the Approve/Deny forms — and POST /ui/task/{id}/approvals
// carries the owner's decision through the Client, the bearer token
// staying server side. The page has no nav link: it is reached from the
// Waiting and Queue rows' task ids.
package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// taskMessage is one conversation line prepared for the template (card
// m9-6f): the role stamp, the time and the content rendered from the
// raw JSON — the quoted string of user and system messages, the reply
// of assistant ones (their tool calls are dropped from the line).
type taskMessage struct {
	Role    string
	At      string
	Content string
}

// taskOpRow is one ops-table row (card m9-6f): the op's name (the tool,
// the id when it has none), its state and the state's tag colour, and
// when it started. The API's op record carries no class and no finish
// time, so the table renders these three.
type taskOpRow struct {
	Name       string
	State      string
	StateClass string
	Started    string
}

// taskApproval is one pending approval row (card m9-6f): the id, the
// hash that binds the decision to the exact call, and the request's
// compact JSON.
type taskApproval struct {
	ID      string
	Hash    string
	Request string
}

// taskData is what the Task template receives (card m9-6f): the header
// fields, the conversation, the ops and the pending approvals. APIError
// is the failed read's message (the page renders a banner, not a 500),
// ActionError the failed decision's message from ?error= — the 303 the
// Approve/Deny forms redirect to — and NotFound the answer of an id the
// API does not know (ErrNotFound).
type taskData struct {
	PageData
	ID          string
	Title       string
	State       string
	StateClass  string
	Class       string
	Priority    int
	Driver      string
	Slot        string
	Created     string
	Messages    []taskMessage
	Ops         []taskOpRow
	Approvals   []taskApproval
	APIError    string
	ActionError string
	NotFound    bool
}

// jobStateClass is the header tag's colour for the job's state (card
// m9-6f), as the mock-up: done and skipped read ok, failed reads bad,
// waiting, parked and paused read warn, anything else uncoloured.
func jobStateClass(state string) string {
	switch state {
	case "done", "skipped":
		return "ok"
	case "failed":
		return "bad"
	case "waiting", "parked", "paused":
		return "warn"
	default:
		return ""
	}
}

// opStateClass is the ops-table tag's colour (card m9-6f): done reads
// ok, failed, timeout, lost and cancelled read bad, pending and
// awaiting_approval read warn, running uncoloured.
func opStateClass(state string) string {
	switch state {
	case "done":
		return "ok"
	case "failed", "timeout", "lost", "cancelled":
		return "bad"
	case "pending", "awaiting_approval":
		return "warn"
	default:
		return ""
	}
}

// messageText renders one message's raw content for the conversation
// line (card m9-6f): a quoted string as-is, an assistant object as its
// reply text, anything else as its compact JSON.
func messageText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var obj struct {
		Content string `json:"content"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.Content != "" {
		return obj.Content
	}
	return compactJSON(raw)
}

// compactJSON renders raw JSON without its whitespace, falling back to
// the raw bytes when it does not parse.
func compactJSON(raw json.RawMessage) string {
	var buf bytes.Buffer
	if json.Compact(&buf, raw) == nil {
		return buf.String()
	}
	return string(raw)
}

// taskTemplates is the layout with only the Task page (card m9-6f): the
// set's "content" is task.html's. Every page that redefines the
// layout's "content" block keeps its own template set (see the package
// comment in web.go).
var taskTemplates = template.Must(template.ParseFS(assets,
	"templates/layout.html", "templates/task.html"))

// taskPage serves GET /ui/task/{id} (card m9-6f): the job's header, the
// conversation log with its role stamps, the ops table and the pending
// approvals with their Approve/Deny forms. html/template auto-escapes
// every value. An id the API answers 404 for renders the not-found
// state; a failed read renders a banner, not a 500. ?error= renders the
// failed decision's message (the 303 the forms redirect to), and
// ?fragment=1 executes only the "content" template: the <main> block the
// page's script swaps in after every /ui/events event.
type taskPage struct {
	client Client
}

func (p taskPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	id := r.PathValue("id")
	data := taskData{
		PageData:    PageData{AsOf: time.Now().UTC().Format(time.RFC3339)},
		ID:          id,
		ActionError: r.URL.Query().Get("error"),
	}
	t, err := p.client.Task(r.Context(), id)
	switch {
	case err != nil && errors.Is(err, ErrNotFound):
		data.NotFound = true
	case err != nil:
		data.APIError = err.Error()
	default:
		data.Title = t.Job.Title
		data.State = t.Job.Status
		data.StateClass = jobStateClass(t.Job.Status)
		data.Class = t.Job.Class
		data.Priority = t.Job.Priority
		// The driver cell shows the driver that last ran the job,
		// falling back to the spec's driver (the old Agent Jobs
		// section's idiom).
		data.Driver = t.Job.RanWith
		if data.Driver == "" {
			data.Driver = t.Job.Driver
		}
		if t.Job.WarmSlot != nil {
			data.Slot = strconv.Itoa(*t.Job.WarmSlot)
		}
		data.Created = t.Job.CreatedAt
		for _, op := range t.Ops {
			name := op.Tool
			if name == "" {
				name = op.ID
			}
			data.Ops = append(data.Ops, taskOpRow{
				Name:       name,
				State:      op.Status,
				StateClass: opStateClass(op.Status),
				Started:    op.StartedAt,
			})
		}
		msgs, err := p.client.TaskMessages(r.Context(), id)
		if err != nil {
			data.APIError = joinErrs(data.APIError, err)
		}
		for _, m := range msgs {
			data.Messages = append(data.Messages, taskMessage{
				Role:    m.Role,
				At:      m.At,
				Content: messageText(m.Content),
			})
		}
		aps, err := p.client.TaskApprovals(r.Context(), id)
		if err != nil {
			data.APIError = joinErrs(data.APIError, err)
		}
		for _, a := range aps {
			if a.Status != "pending" {
				continue // the panel lists the pending ones only
			}
			data.Approvals = append(data.Approvals, taskApproval{
				ID:      a.ID,
				Hash:    a.Hash,
				Request: compactJSON(a.Request),
			})
		}
	}
	tpl := taskTemplates
	if r.URL.Query().Get("fragment") == "1" {
		if frag := taskTemplates.Lookup("content"); frag != nil {
			tpl = frag
		}
	}
	if err := tpl.Execute(w, data); err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
	}
}

// joinErrs folds a second read failure into the page's banner message.
func joinErrs(first string, err error) string {
	if first == "" {
		return err.Error()
	}
	return first + "; " + err.Error()
}

// taskApprovalsAction answers POST /ui/task/{id}/approvals (card m9-6f):
// the approvals panel's Approve and Deny buttons. Each form carries the
// approval's id, its hash and the decision; the handler checks the
// cross-origin rule (as the queue-page forms), calls client.Decide — the
// bearer token stays server side — and answers 303 See Other back to the
// task page, carrying the error as ?error= when it is non-nil.
type taskApprovalsAction struct {
	client Client
}

func (a taskApprovalsAction) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !originOK(r) {
		crossOrigin(w)
		return
	}
	id := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	approvalID := r.FormValue("approval_id")
	decision := r.FormValue("decision")
	if approvalID == "" || (decision != "approve" && decision != "deny") {
		http.Error(w, "missing approval_id or decision", http.StatusBadRequest)
		return
	}
	target := "/ui/task/" + id
	if err := a.client.Decide(r.Context(), id, approvalID, decision, r.FormValue("hash")); err != nil {
		target += "?error=" + url.QueryEscape(err.Error())
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}