// recover_test.go covers card m3-1b (ELR-32), card ELR-90 and card
// M8.5c: after loopd restarts, a running op of a Resumable tool whose
// process is gone is restarted instead of being lost, a running op of
// any other tool whose process is gone is finished from its .exit file
// (done or failed with the real exit code) or lost with the check-first
// advice, a running op whose process survived is adopted and the job
// comes back ready when the process exits, a pending op is started
// again through the same path the tick uses, and every job that ends up
// ready is submitted.
package loop

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
)

// recoverSetup builds a loop over a fresh store whose one job has a last
// tick with a single tool call (callID to the named tool), that call's op
// written with the given status and PID, and the job waiting on it — the
// shape a restart finds. Extra tools are registered after the default
// one (the registry keeps the last).
func recoverSetup(t *testing.T, eng engine.Engine, callID, tool, status string, pid int, tools ...ops.Tool) (*Loop, *agentjob.Store) {
	t.Helper()
	all := append([]ops.Tool{captureTool{name: tool}}, tools...)
	l, store, _ := newTickEnv(t, eng, all...)
	content, err := json.Marshal(assistantContent{
		ToolCalls: []engine.ToolCall{{ID: callID, Name: tool, Arguments: json.RawMessage(`{}`)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendMessages(tickJobID, agentjob.LoopMessage{Role: "assistant", Content: content}); err != nil {
		t.Fatal(err)
	}
	if err := store.PutOp(tickJobID, agentjob.LoopOp{
		ID: callID, ToolCallID: callID, Tool: tool,
		Args: json.RawMessage(`{}`), Status: status, PID: pid,
	}); err != nil {
		t.Fatal(err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	j.Status = agentjob.Waiting
	j.WaitReason = agentjob.WaitOperation
	if err := store.SetStatus(tickJobID, j.State); err != nil {
		t.Fatal(err)
	}
	return l, store
}

// TestRecoverLostOp: an op running with PID 0 cannot be adopted — it is
// lost, the job gets a tool message containing "lost", and it becomes
// ready.
func TestRecoverLostOp(t *testing.T) {
	eng := fake.New(1)
	l, store := recoverSetup(t, eng, "call_1", "shell", agentjob.OpRunning, 0)
	if err := l.Recover([]string{tickJobID}); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("job is %q, want ready", j.Status)
	}
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range msgs {
		if m.Role == "tool" && strings.Contains(string(m.Content), "lost") {
			found = true
		}
	}
	if !found {
		t.Errorf("no tool message containing %q in the log", "lost")
	}
}

// TestRecoverReadsExitFile: a running op whose process is gone but whose
// .exit file (the shell wrapper's, card ELR-90) holds 3 is reported
// failed with exit code 3 — not lost.
func TestRecoverReadsExitFile(t *testing.T) {
	eng := fake.New(1)
	l, store := recoverSetup(t, eng, "call_1", "shell", agentjob.OpRunning, deadPID(t))
	logPath := store.OpLogPath(tickJobID, "call_1")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("some output\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath+".exit", []byte("3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := l.Recover([]string{tickJobID}); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("job is %q, want ready", j.Status)
	}
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range msgs {
		if m.Role != "tool" {
			continue
		}
		if strings.Contains(string(m.Content), "lost") {
			t.Errorf("tool message says the op was lost: %s", m.Content)
		}
		if strings.Contains(string(m.Content), "failed") && strings.Contains(string(m.Content), "exit code 3") {
			found = true
		}
	}
	if !found {
		t.Errorf("no tool message with the failure and exit code 3: %v", msgs)
	}
}

// TestRecoverLostTellsModelToCheck: a running op whose process is gone
// and that left no .exit file is lost, and the tool message tells the
// model to check the result before repeating the operation (card
// ELR-90).
func TestRecoverLostTellsModelToCheck(t *testing.T) {
	eng := fake.New(1)
	l, store := recoverSetup(t, eng, "call_1", "shell", agentjob.OpRunning, 0)
	if err := l.Recover([]string{tickJobID}); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range msgs {
		if m.Role == "tool" && strings.Contains(string(m.Content), "may or may not have taken effect") {
			found = true
		}
	}
	if !found {
		t.Errorf("no tool message with the check-first advice in the log")
	}
}

// resumableCaptureTool is a captureTool whose Spec reports Resumable
// (card M8.5c) — the fake of a tool whose work can be re-run after a
// daemon restart and continue from its on-disk state.
type resumableCaptureTool struct {
	captureTool
}

func (r resumableCaptureTool) Spec() ops.Spec {
	s := r.captureTool.Spec()
	s.Resumable = true
	return s
}

// TestRecoverResumableOpRestarts: after a restart (a fresh Loop over the
// same store), a running op of a Resumable tool whose PID is dead and
// that left no .exit file is not lost — it is running again, started
// again through startOp (card M8.5c).
func TestRecoverResumableOpRestarts(t *testing.T) {
	got := make(chan ops.Call, 1)
	eng := fake.New(1)
	l, store := recoverSetup(t, eng, "call_1", "download", agentjob.OpRunning, deadPID(t),
		resumableCaptureTool{captureTool{name: "download", gotCh: got}})
	if err := l.Recover([]string{tickJobID}); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	op, err := store.GetOp(tickJobID, "call_1")
	if err != nil {
		t.Fatal(err)
	}
	if op.Status != agentjob.OpRunning {
		t.Fatalf("op is %q after Recover, want running (the tool is Resumable)", op.Status)
	}
	select {
	case c := <-got:
		if c.OpID != "call_1" || c.Workspace != "/ws/"+tickJobID {
			t.Errorf("call = %+v, want call_1 in the job workspace", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the runner never received the restarted op")
	}
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if m.Role == "tool" && strings.Contains(string(m.Content), "lost") {
			t.Errorf("tool message says the op was lost: %s", m.Content)
		}
	}
}

// TestRecoverNonResumableOpLost: the same restart for an op of a tool
// whose Spec is not Resumable keeps today's path: the dead PID and the
// missing .exit file end the op lost with the lostOpText (card M8.5c).
func TestRecoverNonResumableOpLost(t *testing.T) {
	eng := fake.New(1)
	l, store := recoverSetup(t, eng, "call_1", "download", agentjob.OpRunning, deadPID(t))
	if err := l.Recover([]string{tickJobID}); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	op, err := store.GetOp(tickJobID, "call_1")
	if err != nil {
		t.Fatal(err)
	}
	if op.Status != agentjob.OpLost {
		t.Fatalf("op is %q, want lost", op.Status)
	}
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	// The tool message is JSON and the marshal escapes the "<branch>"
	// in lostOpText, so match the prefix before it (card ELR-90).
	found := false
	for _, m := range msgs {
		if m.Role == "tool" && strings.Contains(string(m.Content), "operation was lost when loopd restarted") {
			found = true
		}
	}
	if !found {
		t.Errorf("no tool message with the lostOpText advice in the log")
	}
}

// deadPID starts and reaps a short-lived process and returns its (now
// dead) PID.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

// TestRecoverLiveOp: an op running with the PID of a live `sleep 1` is
// adopted; when the process exits the watcher reports it done and the
// job becomes ready — within 5 s.
func TestRecoverLiveOp(t *testing.T) {
	cmd := exec.Command("sleep", "1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	// Reap the process when it exits: an un-reaped zombie would still
	// answer kill(pid, 0) and the watcher would wait forever.
	go func() { _ = cmd.Wait() }()

	eng := fake.New(1)
	l, store := recoverSetup(t, eng, "call_1", "shell", agentjob.OpRunning, pid)
	if err := l.Recover([]string{tickJobID}); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		j, err := store.Get(tickJobID)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status == agentjob.Ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job is %q after 5 s, want ready", j.Status)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestRecoverPendingOpStarts: an op left pending is started again — the
// same startOp the tick uses: marked running, and the Runner receives
// the call with the job's workspace.
func TestRecoverPendingOpStarts(t *testing.T) {
	got := make(chan ops.Call, 1)
	eng := fake.New(1)
	l, store := recoverSetup(t, eng, "call_1", "shell", agentjob.OpPending, 0,
		captureTool{name: "shell", gotCh: got})
	if err := l.Recover([]string{tickJobID}); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	jobOps, err := store.Ops(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobOps) != 1 || jobOps[0].Status != agentjob.OpRunning {
		t.Fatalf("ops = %+v, want the op running", jobOps)
	}
	select {
	case c := <-got:
		if c.OpID != "call_1" || c.Workspace != "/ws/"+tickJobID {
			t.Errorf("call = %+v, want call_1 in the job workspace", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the runner never received the call")
	}
}

// toolMessagesFor returns the contents of the tool messages in msgs that
// answer tool call callID.
func toolMessagesFor(msgs []agentjob.LoopMessage, callID string) []string {
	var out []string
	for _, m := range msgs {
		if m.Role != "tool" {
			continue
		}
		var tc toolContent
		if err := json.Unmarshal(m.Content, &tc); err != nil {
			continue
		}
		if tc.ToolCallID == callID {
			out = append(out, tc.Content)
		}
	}
	return out
}

// TestRecoverCapabilityOp: a running capability op is re-attached by
// recover (card m6-4e) — no PID is adopted; a Result with status ok and
// one artifact, delivered for the op through the router the way the
// taskreplies consumer would, completes the op exactly once (HandleOpDone
// with the artifact path, the op done) and the waiter is then
// unregistered (a redelivery is dropped).
func TestRecoverCapabilityOp(t *testing.T) {
	eng := fake.New(1)
	l, store := recoverSetup(t, eng, "call_1", "capability", agentjob.OpRunning, 0)
	if err := l.Recover([]string{tickJobID}); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	op, err := store.GetOp(tickJobID, "call_1")
	if err != nil {
		t.Fatal(err)
	}
	if op.Status != agentjob.OpRunning {
		t.Fatalf("op is %q after Recover, want running (the waiter is attached, nothing finished it)", op.Status)
	}
	// The waiter registers in the goroutine Recover started; wait for
	// the registration before delivering, so the delivery never races
	// it — a delivery that wins the race claims no waiter and is
	// dropped, and the op would never finish.
	attachDeadline := time.Now().Add(2 * time.Second)
	for {
		l.capMu.Lock()
		attached := l.capWaiters[capKey(tickJobID, "call_1")] != nil
		l.capMu.Unlock()
		if attached {
			break
		}
		if time.Now().After(attachDeadline) {
			t.Fatal("the recovered op's waiter never attached")
		}
		time.Sleep(10 * time.Millisecond)
	}
	errc := make(chan error, 1)
	go func() {
		errc <- l.deliverCapResults(tickJobID, queue.Result{
			CorrelationID: "call_1", Status: queue.ResultOK,
			Summary: "one image", Worker: "image.generate@gpu",
			Artifacts: []string{"/artifacts/j1/out.png"},
		})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		op, err := store.GetOp(tickJobID, "call_1")
		if err != nil {
			t.Fatal(err)
		}
		if op.Status == agentjob.OpDone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("op is %q after its Result, want done", op.Status)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := <-errc; err != nil {
		t.Fatalf("delivery: %v", err)
	}
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	got := toolMessagesFor(msgs, "call_1")
	if len(got) != 1 {
		t.Fatalf("%d tool messages for the op, want 1", len(got))
	}
	if !strings.Contains(got[0], "/artifacts/j1/out.png") {
		t.Errorf("tool message lacks the artifact path: %s", got[0])
	}
	// The waiter is unregistered after the delivery: a second Result for
	// the same op finds no waiter, is dropped (nil), and adds no second
	// tool message.
	if err := l.deliverCapResults(tickJobID, queue.Result{CorrelationID: "call_1", Status: queue.ResultOK}); err != nil {
		t.Fatalf("redelivery: %v", err)
	}
	msgs, err = store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if got := toolMessagesFor(msgs, "call_1"); len(got) != 1 {
		t.Errorf("%d tool messages after the redelivery, want 1", len(got))
	}
}

// TestRecoverCapabilityOpNoResult: no Result arrives before the loop's
// context ends (the test finishes, the process would exit): HandleOpDone
// never runs — no tool message, the op stays recorded as running — and
// nothing panics (card m6-4e).
func TestRecoverCapabilityOpNoResult(t *testing.T) {
	eng := fake.New(1)
	l, store := recoverSetup(t, eng, "call_1", "capability", agentjob.OpRunning, 0)
	if err := l.Recover([]string{tickJobID}); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	time.Sleep(200 * time.Millisecond) // no delivery: the waiter just waits
	op, err := store.GetOp(tickJobID, "call_1")
	if err != nil {
		t.Fatal(err)
	}
	if op.Status != agentjob.OpRunning {
		t.Errorf("op is %q without its Result, want running", op.Status)
	}
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if got := toolMessagesFor(msgs, "call_1"); len(got) != 0 {
		t.Errorf("HandleOpDone ran without a Result: %v", got)
	}
}

// TestRecoverSubmitsReady: a job whose tool calls are all answered comes
// back ready through RecoverLoop and is submitted.
func TestRecoverSubmitsReady(t *testing.T) {
	eng := fake.New(1)
	l, store := recoverSetup(t, eng, "call_1", "shell", agentjob.OpDone, 0)
	answered, err := json.Marshal(toolContent{ToolCallID: "call_1", Content: "ok"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendMessages(tickJobID, agentjob.LoopMessage{Role: "tool", Content: answered}); err != nil {
		t.Fatal(err)
	}
	if err := l.Recover([]string{tickJobID}); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("job is %q, want ready", j.Status)
	}
	l.mu.Lock()
	ready := append([]string(nil), l.ready...)
	l.mu.Unlock()
	if len(ready) != 1 || ready[0] != tickJobID {
		t.Errorf("ready list = %v, want [%s]", ready, tickJobID)
	}
}
