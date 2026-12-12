package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// The Client interface grew by the four task reads and Decide (card
// m9-6f), so every stub in this package needs them too. Per the
// connections_test.go precedent, the compatibility methods live in the
// card's own test file — a method on a package-local type may be defined
// in any file of the package.

func (fakeClient) Task(context.Context, string) (Task, error)          { return Task{}, nil }
func (fakeClient) TaskMessages(context.Context, string) ([]Message, error) { return nil, nil }
func (fakeClient) TaskApprovals(context.Context, string) ([]Approval, error) {
	return nil, nil
}
func (fakeClient) Decide(context.Context, string, string, string, string) error { return nil }

func (overviewClient) Task(context.Context, string) (Task, error)          { return Task{}, nil }
func (overviewClient) TaskMessages(context.Context, string) ([]Message, error) { return nil, nil }
func (overviewClient) TaskApprovals(context.Context, string) ([]Approval, error) {
	return nil, nil
}
func (overviewClient) Decide(context.Context, string, string, string, string) error { return nil }

func (waitingClient) Task(context.Context, string) (Task, error)          { return Task{}, nil }
func (waitingClient) TaskMessages(context.Context, string) ([]Message, error) { return nil, nil }
func (waitingClient) TaskApprovals(context.Context, string) ([]Approval, error) {
	return nil, nil
}
func (waitingClient) Decide(context.Context, string, string, string, string) error { return nil }

func (queueClient) Task(context.Context, string) (Task, error)          { return Task{}, nil }
func (queueClient) TaskMessages(context.Context, string) ([]Message, error) { return nil, nil }
func (queueClient) TaskApprovals(context.Context, string) ([]Approval, error) {
	return nil, nil
}
func (queueClient) Decide(context.Context, string, string, string, string) error { return nil }

func (c *actionClient) Task(context.Context, string) (Task, error)          { return Task{}, nil }
func (c *actionClient) TaskMessages(context.Context, string) ([]Message, error) { return nil, nil }
func (c *actionClient) TaskApprovals(context.Context, string) ([]Approval, error) {
	return nil, nil
}
func (c *actionClient) Decide(context.Context, string, string, string, string) error {
	return nil
}

func (connsClient) Task(context.Context, string) (Task, error)          { return Task{}, nil }
func (connsClient) TaskMessages(context.Context, string) ([]Message, error) { return nil, nil }
func (connsClient) TaskApprovals(context.Context, string) ([]Approval, error) {
	return nil, nil
}
func (connsClient) Decide(context.Context, string, string, string, string) error { return nil }

// taskClient is the Client the Task page tests drive (card m9-6f): the
// job, messages, approvals and the errors the tests control, and the
// Decide calls the form handler records.
type taskClient struct {
	task      Task
	taskErr   error
	msgs      []Message
	msgsErr   error
	approvals []Approval
	apsErr    error
	decideErr error
	decided   []decideCall
}

// decideCall is one recorded Decide call: the task id, the approval's
// id, the decision and the hash the form carried.
type decideCall struct {
	id         string
	approvalID string
	decision   string
	hash       string
}

func (c *taskClient) Overview(context.Context) (Overview, error) { return Overview{}, nil }
func (c *taskClient) Waiting(context.Context) (Waiting, error)   { return Waiting{}, nil }
func (c *taskClient) Events(context.Context) (io.ReadCloser, error) { return nil, nil }
func (c *taskClient) Queue(context.Context) (Queue, error) { return Queue{}, nil }
func (c *taskClient) Order(context.Context, []string) error { return nil }
func (c *taskClient) Hold(context.Context, string, string) error { return nil }
func (c *taskClient) Release(context.Context, string) error     { return nil }
func (c *taskClient) SetClass(context.Context, string, string) error { return nil }
func (c *taskClient) Connections(context.Context) (Conns, error)      { return Conns{}, nil }
func (c *taskClient) Task(context.Context, string) (Task, error)      { return c.task, c.taskErr }
func (c *taskClient) TaskMessages(context.Context, string) ([]Message, error) {
	return c.msgs, c.msgsErr
}
func (c *taskClient) TaskApprovals(context.Context, string) ([]Approval, error) {
	return c.approvals, c.apsErr
}
func (c *taskClient) Decide(_ context.Context, id, approvalID, decision, hash string) error {
	c.decided = append(c.decided, decideCall{id: id, approvalID: approvalID, decision: decision, hash: hash})
	return c.decideErr
}

// taskRequest is a loopback GET of the task page through the shell's
// mux (card m9-6f) — the RemoteAddr the LoopbackOnly guard accepts.
func taskRequest(path string) *http.Request {
	req := httptest.NewRequest("GET", path, nil)
	req.RemoteAddr = "127.0.0.1:44444"
	return req
}

// TestTaskPageRendersJob is the card m9-6f acceptance render: a stub
// with a job, two messages and one pending approval — the page shows
// the title, the state, both messages (the user line and the assistant
// reply, whose tool calls are dropped) and the approval's hash.
func TestTaskPageRendersJob(t *testing.T) {
	slot := 0
	stub := &taskClient{
		task: Task{
			Job: TaskJob{
				ID: "task-1", Title: "elr-m9-6f task page test", Status: "waiting",
				Class: "build", Priority: 60, Driver: "local", RanWith: "local",
				CreatedAt: "2026-12-09T12:00:00Z", WarmSlot: &slot,
			},
			Ops: []TaskOp{{ID: "op-1", Tool: "shell", Status: "running", StartedAt: "2026-12-09T12:01:00Z"}},
		},
		msgs: []Message{
			{Seq: 1, Role: "user", Content: json.RawMessage(`"build the page"`), At: "2026-12-09T12:00:01Z"},
			{Seq: 2, Role: "assistant", Content: json.RawMessage(`{"content":"reading docs","tool_calls":null}`), At: "2026-12-09T12:00:05Z"},
		},
		approvals: []Approval{{ID: "apr-1", OpID: "op-1", Request: json.RawMessage(`{"cmd":"rm -rf x"}`), Status: "pending", Hash: "deadbeef1234"}},
	}
	rec := httptest.NewRecorder()
	testShell(stub).ServeHTTP(rec, taskRequest("/ui/task/task-1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"elr-m9-6f task page test", "waiting", "build", "60", "local",
		"build the page", "reading docs", // both conversation lines
		"deadbeef1234", "apr-1", // the pending approval and its hash
		"Approve", "Deny",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page does not contain %q", want)
		}
	}
}

// TestTaskPageApproveForm is the card m9-6f acceptance write: the form
// POST calls Decide with the right arguments and answers 303 back to the
// task page; a failed decision lands there as ?error=.
func TestTaskPageApproveForm(t *testing.T) {
	stub := &taskClient{}
	form := url.Values{
		"approval_id": {"apr-1"},
		"hash":        {"abc123"},
		"decision":    {"approve"},
	}
	req := httptest.NewRequest("POST", "/ui/task/task-1/approvals", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "127.0.0.1:44444"
	rec := httptest.NewRecorder()
	testShell(stub).ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/ui/task/task-1" {
		t.Errorf("Location = %q, want /ui/task/task-1", loc)
	}
	want := decideCall{id: "task-1", approvalID: "apr-1", decision: "approve", hash: "abc123"}
	if len(stub.decided) != 1 || stub.decided[0] != want {
		t.Errorf("Decide calls = %+v, want one %+v", stub.decided, want)
	}

	// A failed decision redirects with the error as ?error=.
	stub.decided = nil
	stub.decideErr = fmt.Errorf("hash mismatch")
	rec = httptest.NewRecorder()
	testShell(stub).ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("failed decision status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/ui/task/task-1?error=hash+mismatch" {
		t.Errorf("Location = %q, want the ?error= redirect", loc)
	}
}

// TestTaskPageNotFound is the card m9-6f acceptance 404: an id the API
// does not know renders the not-found state, not an error banner and not
// a 500.
func TestTaskPageNotFound(t *testing.T) {
	stub := &taskClient{taskErr: fmt.Errorf("GET /v1/tasks/nope: %w", ErrNotFound)}
	rec := httptest.NewRecorder()
	testShell(stub).ServeHTTP(rec, taskRequest("/ui/task/nope"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "No task") || !strings.Contains(body, "nope") {
		t.Errorf("page does not render the not-found state:\n%s", body)
	}
	if strings.Contains(body, "api-error") {
		t.Errorf("a 404 should not render the error banner")
	}
}