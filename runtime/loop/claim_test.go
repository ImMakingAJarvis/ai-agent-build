// claim_test.go — the scheduler's claim and the finish write (card
// ELR-113, M4.4c): loopd takes ready loop jobs itself, a finished task
// leaves its summary and PR link in the store, and the startup Recover
// always runs before the first claim.
package loop

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
)

// TestClaimNextTakesReadyLoopJob: a ready loop job is picked from the
// store, claimed for the loop runtime and submitted — claimed (not
// running yet), ran with the loop driver, PID 0 (the loopd lock is the
// liveness signal), a loopd- round id.
func TestClaimNextTakesReadyLoopJob(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	id, err := l.ClaimNext()
	if err != nil {
		t.Fatalf("ClaimNext: %v", err)
	}
	if id != tickJobID {
		t.Fatalf("ClaimNext = %q, want %q", id, tickJobID)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Claimed {
		t.Errorf("job is %q, want claimed", j.Status)
	}
	if j.RanWith != agentjob.DriverLoop {
		t.Errorf("RanWith = %q, want %q", j.RanWith, agentjob.DriverLoop)
	}
	if j.PID != 0 {
		t.Errorf("PID = %d, want 0", j.PID)
	}
	if !strings.HasPrefix(j.Round, "loopd-") {
		t.Errorf("Round = %q, want a loopd- round id", j.Round)
	}
}

// TestClaimNextIgnoresLocalDriverJob: a ready job whose driver is not
// loop is not the loop runtime's — ClaimNext returns "" and leaves the
// job where it is, for agent-run.
func TestClaimNextIgnoresLocalDriverJob(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	if _, err := store.Ingest(agentjob.Spec{
		ID: "j2", Title: "local job", Instructions: "local work",
		Driver: "local", Workspace: "/ws/j2",
	}); err != nil {
		t.Fatal(err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	j.Status = agentjob.Done
	if err := store.SetStatus(tickJobID, j.State); err != nil {
		t.Fatal(err)
	}
	id, err := l.ClaimNext()
	if err != nil {
		t.Fatalf("ClaimNext: %v", err)
	}
	if id != "" {
		t.Fatalf("ClaimNext = %q, want nothing ready", id)
	}
	j2, err := store.Get("j2")
	if err != nil {
		t.Fatal(err)
	}
	if j2.Status != agentjob.Ready {
		t.Errorf("local job is %q, want ready", j2.Status)
	}
}

// TestClaimNextCutsWorktreeForJobWithoutOne: the cutover — a
// store-ingested loop job (chat, queue) arrives without a workspace;
// the claim cuts one through Deps.NewWorkspace (branch loop/<id>, the
// configured base ref) and records the path on the spec.
func TestClaimNextCutsWorktreeForJobWithoutOne(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	if _, err := store.Ingest(agentjob.Spec{
		ID: "jws", Title: "chat job", Instructions: "do the thing",
		Driver: agentjob.DriverLoop,
	}); err != nil {
		t.Fatal(err)
	}
	// Finish the tick job (it carries a workspace) so the ingested one
	// is the only ready loop job.
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	j.Status = agentjob.Done
	if err := store.SetStatus(tickJobID, j.State); err != nil {
		t.Fatal(err)
	}
	var gotBranch, gotBase string
	l.deps.NewWorkspace = func(ctx context.Context, jobID, branch, base string) (string, error) {
		gotBranch, gotBase = branch, base
		return "/var/lib/jarvis/workspaces/" + jobID, nil
	}
	l.deps.WorkspaceBase = "origin/main"
	id, err := l.ClaimNext()
	if err != nil {
		t.Fatalf("ClaimNext: %v", err)
	}
	if id != "jws" {
		t.Fatalf("ClaimNext = %q, want jws", id)
	}
	if gotBranch != "loop/jws" || gotBase != "origin/main" {
		t.Errorf("NewWorkspace called with branch %q base %q, want loop/jws and origin/main", gotBranch, gotBase)
	}
	jw, err := store.Get("jws")
	if err != nil {
		t.Fatal(err)
	}
	if jw.Spec.Workspace != "/var/lib/jarvis/workspaces/jws" {
		t.Errorf("recorded workspace = %q, want the created path", jw.Spec.Workspace)
	}
}

// TestClaimNextEmptyReturnsBlank: with no ready loop job the claim
// returns "" and no error.
func TestClaimNextEmptyReturnsBlank(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	j.Status = agentjob.Done
	if err := store.SetStatus(tickJobID, j.State); err != nil {
		t.Fatal(err)
	}
	id, err := l.ClaimNext()
	if err != nil {
		t.Fatalf("ClaimNext: %v", err)
	}
	if id != "" {
		t.Fatalf("ClaimNext = %q, want blank", id)
	}
}

// TestStepClaimsWhenIdle: Step with an empty ready list claims the next
// loop job from the store (and reports no tick — the claim is not one);
// the following step ticks the claimed job and finishes it.
func TestStepClaimsWhenIdle(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	eng.Script(tickInstructions, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "done"},
		PromptTokens: 100, OutputTokens: 10,
	})
	ran, err := l.Step(context.Background())
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if ran {
		t.Error("Step claimed a job and reported a tick")
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Claimed {
		t.Fatalf("job is %q, want claimed", j.Status)
	}
	ran, err = l.Step(context.Background())
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if !ran {
		t.Fatal("Step did not tick the claimed job")
	}
	j, err = store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done {
		t.Errorf("job is %q, want done", j.Status)
	}
}

// TestFinishRecordsSummaryAndPRURL: a finished tick writes the finish
// the way jarvis-jobs finish does — the summary clipped to 500, the
// first PR link in the task's messages, the loop as its driver, and
// finished_at plus the duration.
func TestFinishRecordsSummaryAndPRURL(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	const link = "https://github.com/ImMakingAJarvis/ai-agent-build/pull/302"
	b, err := json.Marshal(toolContent{ToolCallID: "call_0", Content: "PR created: " + link})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendMessages(tickJobID, agentjob.LoopMessage{Role: "tool", Content: b}); err != nil {
		t.Fatal(err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	j.StartedAt = time.Now().Add(-5 * time.Second).UTC().Format(time.RFC3339)
	if err := store.SetStatus(tickJobID, j.State); err != nil {
		t.Fatal(err)
	}
	eng.Script(tickInstructions, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: strings.Repeat("w", 600)},
		PromptTokens: 100, OutputTokens: 10,
	})
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick: %v", err)
	}
	j, err = store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done {
		t.Fatalf("job is %q, want done", j.Status)
	}
	if j.Summary != strings.Repeat("w", 500) {
		t.Errorf("summary is %d runes, want 500", len([]rune(j.Summary)))
	}
	if j.PRURL != link {
		t.Errorf("PRURL = %q, want %q", j.PRURL, link)
	}
	if j.RanWith != agentjob.DriverLoop {
		t.Errorf("RanWith = %q, want %q", j.RanWith, agentjob.DriverLoop)
	}
	if j.FinishedAt == "" {
		t.Error("FinishedAt is empty")
	}
	if j.Duration == "" {
		t.Error("Duration is empty")
	}
}

// TestFinishWithoutPRLeavesBlank: no pull-request link anywhere in the
// task's messages means PRURL stays empty — the finish still happens.
func TestFinishWithoutPRLeavesBlank(t *testing.T) {
	eng := fake.New(1)
	l, store, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	eng.Script(tickInstructions, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "done, no link"},
		PromptTokens: 100, OutputTokens: 10,
	})
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick: %v", err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done {
		t.Fatalf("job is %q, want done", j.Status)
	}
	if j.PRURL != "" {
		t.Errorf("PRURL = %q, want blank", j.PRURL)
	}
}

// TestRecoverRunsBeforeFirstClaim: the startup Recover runs before the
// first claim — an op lost by a restart is finished (its "lost" tool
// message lands in the log) before the job is claimed.
func TestRecoverRunsBeforeFirstClaim(t *testing.T) {
	eng := fake.New(1)
	l, store := recoverSetup(t, eng, "call_1", "shell", agentjob.OpRunning, 0)
	id, err := l.ClaimNext()
	if err != nil {
		t.Fatalf("ClaimNext: %v", err)
	}
	if id != tickJobID {
		t.Fatalf("ClaimNext = %q, want %q", id, tickJobID)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Claimed {
		t.Fatalf("job is %q, want claimed", j.Status)
	}
	if j.RanWith != agentjob.DriverLoop {
		t.Errorf("RanWith = %q, want %q", j.RanWith, agentjob.DriverLoop)
	}
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	lost := false
	for _, m := range msgs {
		if strings.Contains(string(m.Content), "lost") {
			lost = true
		}
	}
	if !lost {
		t.Error("no lost-op tool message: Recover did not run before the claim")
	}
}
