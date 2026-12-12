// loopd_tools_test.go covers the three loopd MCP tools (card m9-5g):
// Tools returns exactly submit, status and approve; submit answers the
// stub's task id and refuses a missing title; status with no id reports
// the stored jobs and with an id returns the job plus its pending
// approval; approve with the right hash decides it (decided by mcp,
// OnApprovalDecided ran) and with a wrong hash fails and decides nothing.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/api"
)

// loopdFixture is a LoopdDeps over a temp-dir store with a stub Submit
// that answers a fixed id and records every request it saw.
type loopdFixture struct {
	deps   *LoopdDeps
	store  *agentjob.Store
	signed []api.TaskRequest // requests the stub Submit saw
	submitErr error          // when set, the stub Submit fails with it

	decided []string // "jobID/approvalID" pairs OnApprovalDecided saw
}

func newLoopdFixture(t *testing.T) *loopdFixture {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &loopdFixture{store: store}
	f.deps = &LoopdDeps{
		Store: store,
		Submit: func(req api.TaskRequest) (string, error) {
			f.signed = append(f.signed, req)
			if f.submitErr != nil {
				return "", f.submitErr
			}
			return "task-stub-1", nil
		},
		OnApprovalDecided: func(jobID, approvalID string) error {
			f.decided = append(f.decided, jobID+"/"+approvalID)
			return nil
		},
	}
	return f
}

// call runs one of the fixture's tools by name and answers.
func (f *loopdFixture) call(t *testing.T, name, args string) (string, error) {
	t.Helper()
	for _, tool := range f.deps.Tools() {
		if tool.Name != name {
			continue
		}
		var raw json.RawMessage
		if args != "" {
			raw = json.RawMessage(args)
		}
		return tool.Call(context.Background(), raw)
	}
	t.Fatalf("tool %q not advertised", name)
	return "", nil
}

// ingestJob puts a ready job in the store.
func ingestJob(t *testing.T, store *agentjob.Store, id, title, instructions string) {
	t.Helper()
	if _, err := store.Ingest(agentjob.Spec{
		ID: id, Title: title, Instructions: instructions, Driver: "loop",
	}); err != nil {
		t.Fatal(err)
	}
}

// parkApproval puts a pending approval with the given hash on a job.
func parkApproval(t *testing.T, store *agentjob.Store, jobID, approvalID, hash string) {
	t.Helper()
	if err := store.PutApproval(jobID, agentjob.LoopApproval{
		ID: approvalID, OpID: approvalID, Status: agentjob.ApprovalPending, Hash: hash,
	}); err != nil {
		t.Fatal(err)
	}
}

// TestLoopdToolsShape checks Tools returns exactly the three advertised
// tools, each with a description and a JSON object schema.
func TestLoopdToolsShape(t *testing.T) {
	f := newLoopdFixture(t)
	tools := f.deps.Tools()
	if len(tools) != 3 {
		t.Fatalf("Tools() returned %d tools, want exactly 3", len(tools))
	}
	want := map[string]bool{"submit": false, "status": false, "approve": false}
	for _, tool := range tools {
		if _, ok := want[tool.Name]; !ok {
			t.Fatalf("unexpected tool %q", tool.Name)
		}
		want[tool.Name] = true
		if tool.Description == "" {
			t.Errorf("tool %q has no description", tool.Name)
		}
		if tool.Call == nil {
			t.Fatalf("tool %q has no Call", tool.Name)
		}
		var schema map[string]any
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Errorf("tool %q has an invalid input schema: %v", tool.Name, err)
			continue
		}
		if schema["type"] != "object" {
			t.Errorf("tool %q schema type is %v, want object", tool.Name, schema["type"])
		}
	}
	for name, seen := range want {
		if !seen {
			t.Errorf("tool %q is missing", name)
		}
	}
}

// TestLoopdToolsSubmit checks submit answers the stub's task id with the
// fields carried through, and that a missing title (or no arguments at
// all) is an error that submits nothing.
func TestLoopdToolsSubmit(t *testing.T) {
	f := newLoopdFixture(t)
	out, err := f.call(t, "submit", `{"title":"do the thing","instructions":"full text","branch":"phase-x","workspace":"ws1"}`)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if out != "task-stub-1" {
		t.Errorf("submit answered %q, want the stub's id task-stub-1", out)
	}
	if len(f.signed) != 1 {
		t.Fatalf("stub Submit saw %d requests, want 1", len(f.signed))
	}
	got := f.signed[0]
	if got.Title != "do the thing" || got.Instructions != "full text" || got.Branch != "phase-x" || got.Workspace != "ws1" {
		t.Errorf("Submit got %+v, want title do the thing, instructions full text, branch phase-x, workspace ws1", got)
	}

	if _, err := f.call(t, "submit", `{}`); err == nil || !strings.Contains(err.Error(), "title") {
		t.Errorf("submit with no title: err = %v, want a missing-title error", err)
	}
	if _, err := f.call(t, "submit", ""); err == nil || !strings.Contains(err.Error(), "title") {
		t.Errorf("submit with no arguments: err = %v, want a missing-title error", err)
	}
	if len(f.signed) != 1 {
		t.Errorf("stub Submit saw %d requests after the failures, want still 1", len(f.signed))
	}

	// A failing Submit surfaces as the tool's error.
	f.submitErr = errors.New("store is unhappy")
	if _, err := f.call(t, "submit", `{"title":"t"}`); err == nil || !strings.Contains(err.Error(), "store is unhappy") {
		t.Errorf("submit with a failing Submit: err = %v, want it wrapped", err)
	}
}

// TestLoopdToolsStatus checks the no-id summary reports the stored jobs
// and the id form returns the job's title, instructions and state plus
// its pending approval with its id and hash.
func TestLoopdToolsStatus(t *testing.T) {
	f := newLoopdFixture(t)
	ingestJob(t, f.store, "j1", "first job", "instructions one")
	ingestJob(t, f.store, "j2", "second job", "instructions two")

	// No id: the summary — counts by state, no running jobs yet.
	out, err := f.call(t, "status", "")
	if err != nil {
		t.Fatalf("status without id: %v", err)
	}
	var summary struct {
		Counts  map[string]int `json:"counts"`
		Running []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"running"`
	}
	if err := json.Unmarshal([]byte(out), &summary); err != nil {
		t.Fatalf("summary answer is not JSON: %v", err)
	}
	if summary.Counts["ready"] != 2 {
		t.Errorf("summary counts ready = %d, want 2 (the two ingested jobs)", summary.Counts["ready"])
	}
	if len(summary.Running) != 0 {
		t.Errorf("summary running = %v, want empty", summary.Running)
	}

	// With an id: the job plus its pending approval.
	parkApproval(t, f.store, "j1", "ap1", "hash-one")
	out, err = f.call(t, "status", `{"id":"j1"}`)
	if err != nil {
		t.Fatalf("status with id: %v", err)
	}
	var job struct {
		ID           string `json:"id"`
		Title        string `json:"title"`
		Instructions string `json:"instructions"`
		State        string `json:"state"`
		Approvals    []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Hash   string `json:"hash"`
		} `json:"approvals"`
	}
	if err := json.Unmarshal([]byte(out), &job); err != nil {
		t.Fatalf("job answer is not JSON: %v", err)
	}
	if job.ID != "j1" || job.Title != "first job" || job.Instructions != "instructions one" {
		t.Errorf("job answer = %+v, want the stored j1 fields", job)
	}
	if job.State != agentjob.Ready {
		t.Errorf("job state = %q, want %q", job.State, agentjob.Ready)
	}
	if len(job.Approvals) != 1 {
		t.Fatalf("job has %d approvals, want 1", len(job.Approvals))
	}
	if job.Approvals[0].ID != "ap1" || job.Approvals[0].Hash != "hash-one" || job.Approvals[0].Status != agentjob.ApprovalPending {
		t.Errorf("approval = %+v, want ap1 pending with hash hash-one", job.Approvals[0])
	}

	// An unknown id is an error, not an empty job.
	if _, err := f.call(t, "status", `{"id":"nope"}`); err == nil {
		t.Error("status with an unknown id: want an error")
	}
}

// TestLoopdToolsApprove checks the right hash decides the approval as
// mcp and runs OnApprovalDecided once, while a wrong hash (or an unknown
// id) fails and leaves the approval pending with nothing decided.
func TestLoopdToolsApprove(t *testing.T) {
	f := newLoopdFixture(t)
	ingestJob(t, f.store, "j1", "the job", "instructions")
	parkApproval(t, f.store, "j1", "ap1", "hash-one")

	out, err := f.call(t, "approve", `{"id":"j1","approval_id":"ap1","decision":"approve","hash":"hash-one","note":"looks safe"}`)
	if err != nil {
		t.Fatalf("approve with the right hash: %v", err)
	}
	if !strings.Contains(out, `"changed": true`) {
		t.Errorf("approve answered %q, want changed:true", out)
	}
	if len(f.decided) != 1 || f.decided[0] != "j1/ap1" {
		t.Errorf("OnApprovalDecided saw %v, want [j1/ap1]", f.decided)
	}
	aps, err := f.store.Approvals("j1")
	if err != nil {
		t.Fatal(err)
	}
	if len(aps) != 1 {
		t.Fatalf("store has %d approvals, want 1", len(aps))
	}
	if aps[0].Status != agentjob.ApprovalApproved || aps[0].DecidedBy != "mcp" || aps[0].Note != "looks safe" {
		t.Errorf("approval after the decision = %+v, want approved by mcp with the note", aps[0])
	}

	// A wrong hash is an error that changes nothing: the second approval
	// stays pending and OnApprovalDecided does not run again.
	parkApproval(t, f.store, "j1", "ap2", "hash-two")
	if _, err := f.call(t, "approve", `{"id":"j1","approval_id":"ap2","decision":"approve","hash":"wrong"}`); err == nil {
		t.Fatal("approve with a wrong hash: want an error")
	}
	if len(f.decided) != 1 {
		t.Errorf("OnApprovalDecided saw %v after the failed decision, want still [j1/ap1]", f.decided)
	}
	aps, err = f.store.Approvals("j1")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range aps {
		if a.ID == "ap2" && a.Status != agentjob.ApprovalPending {
			t.Errorf("ap2 after the wrong-hash decision = %q, want still pending", a.Status)
		}
	}

	// An unknown job id is an error; a bad decision is refused before the
	// store is touched.
	if _, err := f.call(t, "approve", `{"id":"nope","approval_id":"ap1","decision":"deny","hash":"hash-one"}`); err == nil {
		t.Error("approve with an unknown job id: want an error")
	}
	if _, err := f.call(t, "approve", `{"id":"j1","approval_id":"ap2","decision":"maybe","hash":"hash-two"}`); err == nil {
		t.Error("approve with a bad decision: want an error")
	}
	if len(f.decided) != 1 {
		t.Errorf("OnApprovalDecided saw %v at the end, want still [j1/ap1]", f.decided)
	}
}