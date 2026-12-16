package dashboard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/boardoutbox"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobops"
)

// The write tools (card jmc-6). They are thin over jobops, so what these
// check is the wiring: the caller from the token reaches Ops, the rules
// answer for that caller, and the answer is one line or an isError.

// ingestAs queues a job stamped with the caller that created it, so a test
// can check the "an agent changes only its own jobs" rule.
func ingestAs(t *testing.T, f *mcpFixture, id, createdBy string) {
	t.Helper()
	st, err := agentjob.Open(f.storeDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Ingest(agentjob.Spec{
		ID: id, Title: "Job " + id, Driver: "local", Class: "build",
		CreatedBy: createdBy,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus(id, agentjob.State{Status: agentjob.Ready}); err != nil {
		t.Fatal(err)
	}
}

// jobStatus reads a job's status straight from the store, bypassing the MCP
// surface: the tests check what actually changed, not only what was said.
func jobStatus(t *testing.T, f *mcpFixture, id string) string {
	t.Helper()
	st, err := agentjob.Open(f.storeDir)
	if err != nil {
		t.Fatal(err)
	}
	j, err := st.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return j.Status
}

// TestMCPAgentJobAddPaidDriverIsRefused is the first acceptance check: an
// agent token asking for a paid driver gets jobops' refusal, with its text.
func TestMCPAgentJobAddPaidDriverIsRefused(t *testing.T) {
	f := newMCPFixture(t)
	tok := f.addToken(t, "agent-a", jobops.RoleAgent)

	text, rpcErr := f.callTool(t, tok, "job_add", map[string]any{
		"id":           "paid-1",
		"title":        "Something expensive",
		"instructions": "do it",
		"driver":       "opus",
	})
	if rpcErr == "" {
		t.Fatalf("paid driver was accepted: %s", text)
	}
	if !strings.Contains(text, "paid drivers") || !strings.Contains(text, "jarvis-mq ask nathan") {
		t.Errorf("refusal lacks the paid-driver text: %q", text)
	}
	if _, err := os.Stat(filepath.Join(f.storeDir, "jobs", "paid-1")); err == nil {
		t.Error("a refused add still created the job directory")
	}
}

// TestMCPAgentAddThenSkip is the second acceptance check: an agent queues a
// job and then skips the job it created — both allowed, and the skip is the
// one the rules grant an agent.
func TestMCPAgentAddThenSkip(t *testing.T) {
	f := newMCPFixture(t)
	tok := f.addToken(t, "agent-a", jobops.RoleAgent)

	text, rpcErr := f.callTool(t, tok, "job_add", map[string]any{
		"id":           "agent-job-1",
		"title":        "A job an agent queued",
		"instructions": "build the thing",
		"driver":       "local",
		"priority":     7,
		"acceptance":   []any{"it builds", "it is deployed"},
	})
	if rpcErr != "" {
		t.Fatalf("job_add: %q", rpcErr)
	}
	if !strings.Contains(text, "queued") || !strings.Contains(text, "agent-job-1") {
		t.Errorf("job_add answer lacks the id: %q", text)
	}
	if got := jobStatus(t, f, "agent-job-1"); got != agentjob.Ready {
		t.Errorf("status = %q, want ready", got)
	}

	// The caller is on the job (Spec.CreatedBy), which is what makes the
	// skip below allowed.
	st, err := agentjob.Open(f.storeDir)
	if err != nil {
		t.Fatal(err)
	}
	j, err := st.Get("agent-job-1")
	if err != nil {
		t.Fatal(err)
	}
	if j.CreatedBy != "agent-a" {
		t.Errorf("CreatedBy = %q, want agent-a", j.CreatedBy)
	}
	if j.Spec.Priority != 7 || j.Spec.Driver != "local" {
		t.Errorf("spec priority/driver = %d/%q, want 7/local", j.Spec.Priority, j.Spec.Driver)
	}
	acc, err := os.ReadFile(filepath.Join(f.storeDir, "jobs", "agent-job-1", "acceptance.txt"))
	if err != nil {
		t.Fatalf("acceptance.txt: %v", err)
	}
	if !strings.Contains(string(acc), "it is deployed") {
		t.Errorf("acceptance.txt = %q", acc)
	}

	if text, rpcErr := f.callTool(t, tok, "job_skip", map[string]any{"id": "agent-job-1"}); rpcErr != "" {
		t.Fatalf("job_skip of its own job: %q", rpcErr)
	} else if !strings.Contains(text, "agent-job-1") {
		t.Errorf("job_skip answer lacks the id: %q", text)
	}
	if got := jobStatus(t, f, "agent-job-1"); got != agentjob.Skipped {
		t.Errorf("status after skip = %q, want skipped", got)
	}
}

// TestMCPAgentCannotSkipAnotherCallerJob is the third acceptance check: an
// agent may not change a job another caller created — jobops refuses it and
// the tool reports the refusal.
func TestMCPAgentCannotSkipAnotherCallerJob(t *testing.T) {
	f := newMCPFixture(t)
	ingestAs(t, f, "nathan-job", "nathan-mac")
	tok := f.addToken(t, "agent-a", jobops.RoleAgent)

	text, rpcErr := f.callTool(t, tok, "job_skip", map[string]any{"id": "nathan-job"})
	if rpcErr == "" {
		t.Fatalf("skipping another caller's job was accepted: %q", text)
	}
	if !strings.Contains(text, "only the jobs it created") {
		t.Errorf("refusal does not say why: %q", text)
	}
	if got := jobStatus(t, f, "nathan-job"); got != agentjob.Ready {
		t.Errorf("status = %q, want the job untouched (ready)", got)
	}
}

// TestMCPReaderCannotWrite: a reader is refused on every write tool,
// including the two that are not job operations (a plan upload, a board
// comment) — jobops.MayWrite is the rule they ask.
func TestMCPReaderCannotWrite(t *testing.T) {
	f := newMCPFixture(t)
	tok := f.addToken(t, "reader-one", jobops.RoleReader)

	calls := []struct {
		tool string
		args map[string]any
	}{
		{"job_add", map[string]any{"id": "r1", "title": "t", "instructions": "i"}},
		{"job_requeue", map[string]any{"id": "mcp-1"}},
		{"job_skip", map[string]any{"id": "mcp-1"}},
		{"job_hold", map[string]any{"id": "mcp-1"}},
		{"job_release", map[string]any{"id": "mcp-1"}},
		{"job_stop", map[string]any{"id": "mcp-1"}},
		{"job_message", map[string]any{"id": "mcp-1", "text": "hi"}},
		{"plan_upload", map[string]any{"filename": "p.md", "text": "# plan"}},
		{"board_comment", map[string]any{"ref": "T2I-1", "text": "hi"}},
	}
	for _, c := range calls {
		text, rpcErr := f.callTool(t, tok, c.tool, c.args)
		if rpcErr == "" {
			t.Errorf("%s: reader was allowed: %q", c.tool, text)
		}
	}
}

// TestMCPOwnerRequeuePaidDriverIsAudited is the fourth acceptance check: an
// owner may put a job on a paid driver, and the attempt is in the audit log.
func TestMCPOwnerRequeuePaidDriverIsAudited(t *testing.T) {
	f := newMCPFixture(t)
	auditPath := filepath.Join(f.storeDir, "jobops-audit.jsonl")
	t.Setenv("JOBOPS_AUDIT", auditPath)

	tok := f.addToken(t, "nathan-mac", jobops.RoleOwner)
	text, rpcErr := f.callTool(t, tok, "job_requeue", map[string]any{
		"id":     "mcp-1",
		"driver": "sonnet",
	})
	if rpcErr != "" {
		t.Fatalf("owner requeue: %q", rpcErr)
	}
	if !strings.Contains(text, "requeued") || !strings.Contains(text, "mcp-1") {
		t.Errorf("answer lacks the job: %q", text)
	}

	st, err := agentjob.Open(f.storeDir)
	if err != nil {
		t.Fatal(err)
	}
	j, err := st.Get("mcp-1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Driver != "sonnet" {
		t.Errorf("driver = %q, want sonnet", j.Driver)
	}

	entries, err := jobops.ReadAudit(auditPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, e := range entries {
		if e.Op == jobops.OpRequeue && e.Job == "mcp-1" && e.OK && e.Caller == "nathan-mac" {
			found = true
		}
	}
	if !found {
		t.Errorf("audit log has no requeue line for mcp-1: %+v", entries)
	}
}

// TestMCPAuditRecordsARefusal: the refused calls are the ones worth reading
// back, so a refusal is logged with its error too.
func TestMCPAuditRecordsARefusal(t *testing.T) {
	f := newMCPFixture(t)
	auditPath := filepath.Join(f.storeDir, "jobops-audit.jsonl")
	t.Setenv("JOBOPS_AUDIT", auditPath)

	ingestAs(t, f, "nathan-job", "nathan-mac")
	tok := f.addToken(t, "agent-a", jobops.RoleAgent)
	if _, rpcErr := f.callTool(t, tok, "job_skip", map[string]any{"id": "nathan-job"}); rpcErr == "" {
		t.Fatal("the skip should have been refused")
	}

	entries, err := jobops.ReadAudit(auditPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, e := range entries {
		if e.Op == jobops.OpSkip && e.Job == "nathan-job" && !e.OK && e.Error != "" {
			found = true
		}
	}
	if !found {
		t.Errorf("audit log has no failed skip: %+v", entries)
	}
}

// TestMCPPlanUploadTooBig is the fifth acceptance check: a 70 KB plan is
// refused with the split-the-plan message, before anything is written.
func TestMCPPlanUploadTooBig(t *testing.T) {
	f := newMCPFixture(t)
	tok := f.addToken(t, "agent-a", jobops.RoleAgent)

	text, rpcErr := f.callTool(t, tok, "plan_upload", map[string]any{
		"filename": "big-plan.md",
		"title":    "A very long plan",
		"text":     strings.Repeat("x", 70<<10),
	})
	if rpcErr == "" {
		t.Fatalf("a 70 KB plan was accepted: %q", text)
	}
	if rpcErr != splitPlanText {
		t.Errorf("refusal = %q, want %q", rpcErr, splitPlanText)
	}
	if _, err := os.Stat(filepath.Join(f.storeDir, "plans")); err == nil {
		t.Error("a refused upload still created the plans directory")
	}
}

// TestMCPPlanUploadRunsTheUpload: an agent's plan goes through the same code
// as POST /api/plans — the epic record, the plan job and the two events.
func TestMCPPlanUploadRunsTheUpload(t *testing.T) {
	f := newMCPFixture(t)
	stub := &planStub{}
	f.srv.planEvents = stub
	f.srv.plans = initPlans(f.storeDir)

	tok := f.addToken(t, "agent-a", jobops.RoleAgent)
	text, rpcErr := f.callTool(t, tok, "plan_upload", map[string]any{
		"filename": "agent-plan.md",
		"text":     "# The plan\n\nDo the thing.\n",
		"class":    "build",
	})
	if rpcErr != "" {
		t.Fatalf("plan_upload: %q", rpcErr)
	}
	if !strings.Contains(text, "plan-agent-plan-") || !strings.Contains(text, "epic-") {
		t.Errorf("answer lacks the plan and epic ids: %q", text)
	}
	if len(stub.epics) != 1 || len(stub.plans) != 1 {
		t.Errorf("published %d epic and %d plan events, want 1 and 1", len(stub.epics), len(stub.plans))
	}
	if _, err := os.Stat(filepath.Join(f.storeDir, "plans")); err != nil {
		t.Errorf("plans directory: %v", err)
	}
}

// TestMCPBoardCommentQueuesAnOutboxWrite: the comment lands in the board
// outbox with the caller's identity as the prefix, the write
// `jarvis-board comment` would queue.
func TestMCPBoardCommentQueuesAnOutboxWrite(t *testing.T) {
	f := newMCPFixture(t)
	outbox := t.TempDir()
	t.Setenv("JARVIS_BOARD_OUTBOX", outbox)

	tok := f.addToken(t, "local", jobops.RoleAgent)
	text, rpcErr := f.callTool(t, tok, "board_comment", map[string]any{
		"ref":  "T2I-3",
		"text": "the branch is up",
	})
	if rpcErr != "" {
		t.Fatalf("board_comment: %q", rpcErr)
	}
	if !strings.Contains(text, "T2I-3") {
		t.Errorf("answer lacks the item: %q", text)
	}

	ob, err := boardoutbox.Open(outbox)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := ob.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("outbox has %d writes, want 1", len(pending))
	}
	w := pending[0]
	if w.Op != boardoutbox.OpComment || w.Item != "T2I-3" || w.Source != "mcp" {
		t.Errorf("write = %+v", w)
	}
	if !strings.Contains(w.HTML, "local: the branch is up") {
		t.Errorf("comment HTML lacks the caller prefix: %q", w.HTML)
	}
}

// TestMCPJobMessageAppends: job_message writes to the job's own message log
// (the per-job conversation), not to the agent's inbox.
func TestMCPJobMessageAppends(t *testing.T) {
	f := newMCPFixture(t)
	tok := f.addToken(t, "nathan-mac", jobops.RoleOwner)

	if text, rpcErr := f.callTool(t, tok, "job_message", map[string]any{
		"id": "mcp-1", "text": "start with the tests",
	}); rpcErr != "" {
		t.Fatalf("job_message: %q", rpcErr)
	} else if !strings.Contains(text, "mcp-1") {
		t.Errorf("answer lacks the job: %q", text)
	}

	st, err := agentjob.Open(f.storeDir)
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := st.Messages("mcp-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || !strings.Contains(string(msgs[0].Content), "start with the tests") {
		t.Errorf("messages = %+v", msgs)
	}
}
