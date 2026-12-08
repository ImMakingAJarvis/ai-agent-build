// Tests for the operation runner (ELR-1, M3.1a, card ELR-24), using
// small fake tools.
package ops

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// doneEvent is one OnDone delivery tagged with its op id (TestTimeout
// starts several ops and must match the results to them).
type doneEvent struct {
	opID string
	res  Result
}

// fakeTool is a Tool whose behaviour the test scripts.
type fakeTool struct {
	spec Spec
	run  func(ctx context.Context, c Call, progress func()) Result
}

func (f *fakeTool) Spec() Spec { return f.spec }
func (f *fakeTool) Run(ctx context.Context, c Call, progress func()) Result {
	return f.run(ctx, c, progress)
}

// waitDone waits for the next OnDone result, failing the test when none
// arrives in 3 s.
func waitDone(t *testing.T, ch chan Result) Result {
	t.Helper()
	select {
	case res := <-ch:
		return res
	case <-time.After(3 * time.Second):
		t.Fatal("OnDone did not arrive")
		return Result{}
	}
}

// waitRunning polls until opID appears in Running, or fails.
func waitRunning(t *testing.T, r *Runner, opID string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		for _, id := range r.Running() {
			if id == opID {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("op %s never showed as running", opID)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestStartReturnsAtOnce: the tool sleeps 200 ms, so Start must come
// back well before that, and OnDone must carry the tool's result.
func TestStartReturnsAtOnce(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "sleep", Class: Normal}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		select {
		case <-time.After(200 * time.Millisecond):
		case <-ctx.Done():
		}
		return Result{Status: agentjob.OpDone, Output: "slept"}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry: NewRegistry(tool),
		OnDone:   func(jobID, opID string, res Result) { doneCh <- res },
	}

	started := time.Now()
	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "sleep"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if el := time.Since(started); el >= 50*time.Millisecond {
		t.Fatalf("Start took %v, want under 50 ms", el)
	}
	res := waitDone(t, doneCh)
	if res.Status != agentjob.OpDone || res.Output != "slept" {
		t.Fatalf("got %+v, want done with output %q", res, "slept")
	}
}

// TestTimeout: a class default and an explicit call timeout both kill
// the op with Status timeout; a Long op with no timeout runs past any
// class deadline untouched.
func TestTimeout(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "slow", Class: Normal}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		<-ctx.Done()
		return Result{}
	}
	long := &fakeTool{spec: Spec{Name: "long", Class: Long}}
	long.run = func(ctx context.Context, c Call, progress func()) Result {
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
		}
		return Result{Status: agentjob.OpDone, Output: "long done"}
	}
	doneCh := make(chan doneEvent, 4)
	r := &Runner{
		Registry: NewRegistry(tool, long),
		Timeouts: map[Class]time.Duration{Normal: 100 * time.Millisecond},
		OnDone:   func(jobID, opID string, res Result) { doneCh <- doneEvent{opID, res} },
	}

	// Class default: Normal 100 ms kills the sleeping op.
	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "slow"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Explicit call timeout wins: Long has no class deadline, but the
	// call asks for 100 ms and gets one.
	if err := r.Start(Call{JobID: "j1", OpID: "op2", Name: "long", Timeout: 100 * time.Millisecond}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Long with no timeout: no deadline, the op finishes normally.
	if err := r.Start(Call{JobID: "j1", OpID: "op3", Name: "long"}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	want := map[string]string{"op1": agentjob.OpTimeout, "op2": agentjob.OpTimeout, "op3": agentjob.OpDone}
	got := map[string]Result{}
	for len(got) < 3 {
		select {
		case ev := <-doneCh:
			got[ev.opID] = ev.res
		case <-time.After(3 * time.Second):
			t.Fatalf("OnDone results not all arrived: %v", got)
		}
	}
	for opID, wantStatus := range want {
		if got[opID].Status != wantStatus {
			t.Fatalf("op %s: status %q, want %q", opID, got[opID].Status, wantStatus)
		}
	}
}

// TestTimeoutShortOutput (card M8.4c): a timeout result that carries a
// 5 KB Output is shortened to its last 500 runes plus a pointer to the
// op's log; with no LogPath the pointer is omitted.
func TestTimeoutShortOutput(t *testing.T) {
	big := strings.Repeat("abcdefgh", 640) // 5 KB of output
	tool := &fakeTool{spec: Spec{Name: "chatty", Class: Normal}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		<-ctx.Done()
		return Result{Output: big}
	}
	tail := big[len(big)-500:]
	for _, tc := range []struct {
		name    string
		logPath string
		want    string
	}{
		{"with-log", "/var/log/ops/op.log", tail + "\n[truncated; full output in /var/log/ops/op.log]"},
		{"no-log", "", tail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ptr := ""
			if tc.logPath != "" {
				ptr = "\n[truncated; full output in " + tc.logPath + "]"
			}
			doneCh := make(chan Result, 1)
			r := &Runner{
				Registry: NewRegistry(tool),
				Timeouts: map[Class]time.Duration{Normal: 50 * time.Millisecond},
				OnDone:   func(jobID, opID string, res Result) { doneCh <- res },
			}
			if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "chatty", LogPath: tc.logPath}); err != nil {
				t.Fatalf("Start: %v", err)
			}
			res := waitDone(t, doneCh)
			if res.Status != agentjob.OpTimeout {
				t.Fatalf("got %+v, want status %q", res, agentjob.OpTimeout)
			}
			if !strings.HasPrefix(res.Output, tail) {
				t.Fatalf("output lost the last 500 runes of the original output:\n%s",
					res.Output[max(0, len(res.Output)-80):])
			}
			if n := len([]rune(res.Output)); n != 500+len([]rune(ptr)) {
				t.Fatalf("output is %d runes, want %d (500 tail + pointer)", n, 500+len([]rune(ptr)))
			}
			if res.Output != tc.want {
				t.Fatalf("output %q, want %q", res.Output, tc.want)
			}
		})
	}
}

// TestDoneOutputUntouched (card M8.4c): the shortening applies to
// timeouts only — a done result keeps its full output, however long.
func TestDoneOutputUntouched(t *testing.T) {
	big := strings.Repeat("abcdefgh", 640)
	tool := &fakeTool{spec: Spec{Name: "fast", Class: Normal}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		return Result{Status: agentjob.OpDone, Output: big}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry: NewRegistry(tool),
		OnDone:   func(jobID, opID string, res Result) { doneCh <- res },
	}
	logPath := filepath.Join(t.TempDir(), "op.log")
	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "fast", LogPath: logPath}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	res := waitDone(t, doneCh)
	if res.Status != agentjob.OpDone {
		t.Fatalf("got %+v, want status %q", res, agentjob.OpDone)
	}
	if res.Output != big {
		t.Fatalf("done output was modified (got %d runes, want %d)", len(res.Output), len(big))
	}
}

func TestCancel(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "hang", Class: Normal}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		<-ctx.Done()
		return Result{}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry: NewRegistry(tool),
		Timeouts: map[Class]time.Duration{Normal: 10 * time.Second},
		OnDone:   func(jobID, opID string, res Result) { doneCh <- res },
	}

	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "hang"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitRunning(t, r, "op1")
	if !r.Cancel("op1") {
		t.Fatal("Cancel returned false for a running op")
	}
	res := waitDone(t, doneCh)
	if res.Status != agentjob.OpCancelled {
		t.Fatalf("got %+v, want status %q", res, agentjob.OpCancelled)
	}
	if r.Cancel("op1") {
		t.Fatal("Cancel returned true for a finished op")
	}
	if r.Cancel("nope") {
		t.Fatal("Cancel returned true for an unknown op")
	}
}

// TestUnknownTool: starting a tool that is not in the registry is an
// error and starts nothing.
func TestUnknownTool(t *testing.T) {
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry: NewRegistry(),
		OnDone:   func(jobID, opID string, res Result) { doneCh <- res },
	}
	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "missing"}); err == nil {
		t.Fatal("Start of an unknown tool returned nil error")
	}
	select {
	case res := <-doneCh:
		t.Fatalf("OnDone arrived for an op that never started: %+v", res)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestPanicIsFailed: a panic inside Run is recovered and reported as a
// failed result carrying the panic text.
func TestPanicIsFailed(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "boom", Class: Quick}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		panic("kaboom")
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry: NewRegistry(tool),
		OnDone:   func(jobID, opID string, res Result) { doneCh <- res },
	}
	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "boom"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	res := waitDone(t, doneCh)
	if res.Status != agentjob.OpFailed || !strings.Contains(res.Error, "kaboom") {
		t.Fatalf("got %+v, want failed with the panic text", res)
	}
}

// TestProgressCallback: every progress() call the tool makes reaches
// OnProgress with the call's job and op ids.
func TestProgressCallback(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "chatty", Class: Normal}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		for i := 0; i < 3; i++ {
			progress()
			select {
			case <-time.After(10 * time.Millisecond):
			case <-ctx.Done():
				return Result{}
			}
		}
		return Result{Status: agentjob.OpDone}
	}
	var mu sync.Mutex
	var calls []string
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry: NewRegistry(tool),
		OnProgress: func(jobID, opID string) {
			mu.Lock()
			calls = append(calls, jobID+"/"+opID)
			mu.Unlock()
		},
		OnDone: func(jobID, opID string, res Result) { doneCh <- res },
	}

	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "chatty"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitDone(t, doneCh) // the op's goroutine made all progress calls before OnDone

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 3 {
		t.Fatalf("got %d progress calls, want 3: %v", len(calls), calls)
	}
	for _, c := range calls {
		if c != "j1/op1" {
			t.Fatalf("progress call with wrong ids %q", c)
		}
	}
}

// TestHeartbeatHung (card M8.4b): an op that emits a few progress ticks
// and then goes silent for one Heartbeat is hung — the watchdog cancels
// its context and it ends as a timeout carrying the hung reason, well
// under a second.
func TestHeartbeatHung(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "silent", Class: Normal}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		for i := 0; i < 3; i++ {
			progress()
			select {
			case <-time.After(5 * time.Millisecond):
			case <-ctx.Done():
				return Result{}
			}
		}
		<-ctx.Done() // silent from here on: the watchdog must kill us
		return Result{}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry:  NewRegistry(tool),
		Heartbeat: 50 * time.Millisecond,
		OnDone:    func(jobID, opID string, res Result) { doneCh <- res },
	}

	started := time.Now()
	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "silent"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	res := waitDone(t, doneCh)
	if el := time.Since(started); el >= time.Second {
		t.Fatalf("hung op took %v to end, want well under a second", el)
	}
	if res.Status != agentjob.OpTimeout {
		t.Fatalf("got %+v, want status %q", res, agentjob.OpTimeout)
	}
	if want := "hung: no output for 50ms"; res.Error != want {
		t.Fatalf("error %q, want %q", res.Error, want)
	}
}

// TestHeartbeatKeptAlive (card M8.4b): progress ticks faster than
// Heartbeat keep the silence timer re-armed, so an op that talks
// continuously for 3x Heartbeat ends done.
func TestHeartbeatKeptAlive(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "chatty", Class: Normal}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		for i := 0; i < 30; i++ { // 30 x 5 ms = 150 ms = 3x the 50 ms heartbeat
			progress()
			select {
			case <-time.After(5 * time.Millisecond):
			case <-ctx.Done():
				return Result{}
			}
		}
		return Result{Status: agentjob.OpDone}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry:  NewRegistry(tool),
		Heartbeat: 50 * time.Millisecond,
		OnDone:    func(jobID, opID string, res Result) { doneCh <- res },
	}
	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "chatty"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	res := waitDone(t, doneCh)
	if res.Status != agentjob.OpDone {
		t.Fatalf("got %+v, want status %q (ticks keep the op alive)", res, agentjob.OpDone)
	}
}

// TestHeartbeatCancelWins (card M8.4b): a user Cancel that lands before
// any silence ends the op cancelled, not as a hung timeout.
func TestHeartbeatCancelWins(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "hang", Class: Normal}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		<-ctx.Done()
		return Result{}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry:  NewRegistry(tool),
		Heartbeat: 200 * time.Millisecond,
		OnDone:    func(jobID, opID string, res Result) { doneCh <- res },
	}
	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "hang"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitRunning(t, r, "op1")
	if !r.Cancel("op1") {
		t.Fatal("Cancel returned false for a running op")
	}
	res := waitDone(t, doneCh)
	if res.Status != agentjob.OpCancelled {
		t.Fatalf("got %+v, want status %q (cancel landed before the silence)", res, agentjob.OpCancelled)
	}
}

// TestHeartbeatExemptsLong (card M8.4b): a Long-class op is exempt from
// the heartbeat — it may stay silent past the heartbeat and still ends
// done (M8.5's stall rule governs those).
func TestHeartbeatExemptsLong(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "long", Class: Long}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		select {
		case <-time.After(150 * time.Millisecond): // 3x the 50 ms heartbeat, silent
		case <-ctx.Done():
			return Result{}
		}
		return Result{Status: agentjob.OpDone, Output: "long"}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry:  NewRegistry(tool),
		Heartbeat: 50 * time.Millisecond,
		OnDone:    func(jobID, opID string, res Result) { doneCh <- res },
	}
	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "long"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	res := waitDone(t, doneCh)
	if res.Status != agentjob.OpDone {
		t.Fatalf("got %+v, want status %q (Long is exempt from the heartbeat)", res, agentjob.OpDone)
	}
}

// TestStallKillsSilentLong (card M8.5a): a Long op that emits a few
// progress ticks and then goes silent for one Stall is stalled — the
// watchdog cancels its context and it ends as a timeout carrying the
// stalled reason.
func TestStallKillsSilentLong(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "long", Class: Long}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		for i := 0; i < 3; i++ {
			progress()
			select {
			case <-time.After(5 * time.Millisecond):
			case <-ctx.Done():
				return Result{}
			}
		}
		<-ctx.Done() // silent from here on: the stall watchdog must kill us
		return Result{}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry: NewRegistry(tool),
		Stall:    100 * time.Millisecond,
		OnDone:   func(jobID, opID string, res Result) { doneCh <- res },
	}

	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "long"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	res := waitDone(t, doneCh)
	if res.Status != agentjob.OpTimeout {
		t.Fatalf("got %+v, want status %q", res, agentjob.OpTimeout)
	}
	if want := "stalled: no progress for 100ms"; res.Error != want {
		t.Fatalf("error %q, want %q", res.Error, want)
	}
}

// TestStallKeptAliveByTicks (card M8.5a): a Long op that keeps ticking
// faster than Stall is not killed by duration — it is still running
// after two full Stall windows have passed.
func TestStallKeptAliveByTicks(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "long", Class: Long}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		for i := 0; i < 30; i++ { // 30 x 20 ms = 600 ms, ticking every 20 ms
			progress()
			select {
			case <-time.After(20 * time.Millisecond):
			case <-ctx.Done():
				return Result{}
			}
		}
		return Result{Status: agentjob.OpDone}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry: NewRegistry(tool),
		Stall:    100 * time.Millisecond,
		OnDone:   func(jobID, opID string, res Result) { doneCh <- res },
	}
	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "long"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Two full Stall windows have passed; the ticking op must still be
	// running — stall, not duration, is what kills a Long op.
	time.Sleep(250 * time.Millisecond)
	if !r.Cancel("op1") {
		t.Fatal("Cancel returned false: the ticking Long op died early")
	}
	res := waitDone(t, doneCh)
	if res.Status != agentjob.OpCancelled {
		t.Fatalf("got %+v, want cancelled (we cancelled a still-running op)", res)
	}
}

// TestStallCancelWins (card M8.5a): a user Cancel of a Long op that
// lands before the stall window ends the op cancelled, not as a stalled
// timeout.
func TestStallCancelWins(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "long", Class: Long}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		<-ctx.Done()
		return Result{}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry: NewRegistry(tool),
		Stall:    300 * time.Millisecond,
		OnDone:   func(jobID, opID string, res Result) { doneCh <- res },
	}
	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "long"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitRunning(t, r, "op1")
	if !r.Cancel("op1") {
		t.Fatal("Cancel returned false for a running op")
	}
	res := waitDone(t, doneCh)
	if res.Status != agentjob.OpCancelled {
		t.Fatalf("got %+v, want status %q (cancel landed before the stall)", res, agentjob.OpCancelled)
	}
}

// TestStallExemptsNonLong (card M8.5a): a silent quick/normal op is
// untouched by the stall rule — its own deadline governs it, not Stall
// (the M8.4b heartbeat is its other watchdog). The op's 400 ms deadline
// is longer than the 100 ms Stall, so if the stall rule applied it would
// end at 100 ms with the stalled reason; it must not.
func TestStallExemptsNonLong(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "quick", Class: Quick}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		<-ctx.Done()
		return Result{}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry: NewRegistry(tool),
		Timeouts: map[Class]time.Duration{Quick: 400 * time.Millisecond},
		Stall:    100 * time.Millisecond,
		OnDone:   func(jobID, opID string, res Result) { doneCh <- res },
	}

	started := time.Now()
	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "quick"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	res := waitDone(t, doneCh)
	if res.Status != agentjob.OpTimeout {
		t.Fatalf("got %+v, want status %q (the op's own deadline governs it)", res, agentjob.OpTimeout)
	}
	if strings.Contains(res.Error, "stalled") {
		t.Fatalf("silent non-Long op was killed by the stall rule: %q", res.Error)
	}
	if el := time.Since(started); el < 350*time.Millisecond {
		t.Fatalf("op ended after %v, before its 400 ms deadline — the stall rule touched it", el)
	}
}

// TestStallOffRunsUntilCancelled (card M8.5a): with Stall unset, a
// silent Long op has no watchdog — it survives past where a stall
// window would have fired and runs until it is cancelled.
func TestStallOffRunsUntilCancelled(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "long", Class: Long}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		<-ctx.Done()
		return Result{}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry: NewRegistry(tool), // Stall: 0 (off)
		OnDone:   func(jobID, opID string, res Result) { doneCh <- res },
	}
	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "long"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Silent well past a 100 ms stall window; with Stall off nothing
	// may have killed it.
	time.Sleep(150 * time.Millisecond)
	if !r.Cancel("op1") {
		t.Fatal("Cancel returned false: a silent Long op with Stall off died early")
	}
	res := waitDone(t, doneCh)
	if res.Status != agentjob.OpCancelled {
		t.Fatalf("got %+v, want status %q", res, agentjob.OpCancelled)
	}
}

// TestSpecsSorted: Specs returns every registered spec, sorted by name.
func TestSpecsSorted(t *testing.T) {
	reg := NewRegistry(
		&fakeTool{spec: Spec{Name: "zeta", Class: Long, NeedsGPU: true}},
		&fakeTool{spec: Spec{Name: "alpha", Class: Quick, ExpectFast: true}},
		&fakeTool{spec: Spec{Name: "mid", Class: Normal}},
	)
	specs := reg.Specs()
	if len(specs) != 3 {
		t.Fatalf("got %d specs, want 3", len(specs))
	}
	for i, want := range []string{"alpha", "mid", "zeta"} {
		if specs[i].Name != want {
			t.Fatalf("specs[%d].Name = %q, want %q", i, specs[i].Name, want)
		}
	}
	if !specs[0].ExpectFast || !specs[2].NeedsGPU {
		t.Fatalf("spec fields lost: %+v", specs)
	}
}

// TestLeaseTakenForNeedsGPU (card M8.4e): an op whose Spec marks NeedsGPU
// takes the Runner's lease exactly once before Run starts and releases
// it exactly once after Run ends.
func TestLeaseTakenForNeedsGPU(t *testing.T) {
	var seq int32
	next := func() int32 { return atomic.AddInt32(&seq, 1) }
	var acquires, releases int32
	var acq, rel int32 // sequence numbers of the acquire and the release
	tool := &fakeTool{spec: Spec{Name: "gpu", Class: Normal, NeedsGPU: true}}
	var runStart, runEnd int32
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		runStart = next()
		select {
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			return Result{}
		}
		runEnd = next()
		return Result{Status: agentjob.OpDone, Output: "ran"}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry: NewRegistry(tool),
		Lease: func(ctx context.Context, opID string, spec Spec) (func(), error) {
			atomic.AddInt32(&acquires, 1)
			acq = next()
			var released int32
			return func() {
				if atomic.CompareAndSwapInt32(&released, 0, 1) {
					atomic.AddInt32(&releases, 1)
					rel = next()
				}
			}, nil
		},
		OnDone: func(jobID, opID string, res Result) { doneCh <- res },
	}

	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "gpu"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	res := waitDone(t, doneCh)
	if res.Status != agentjob.OpDone || res.Output != "ran" {
		t.Fatalf("got %+v, want done with output %q", res, "ran")
	}
	if acquires != 1 || releases != 1 {
		t.Fatalf("acquires=%d releases=%d, want 1 and 1", acquires, releases)
	}
	if !(acq < runStart && runStart < runEnd && runEnd < rel) {
		t.Fatalf("order wrong: acquire=%d runStart=%d runEnd=%d release=%d",
			acq, runStart, runEnd, rel)
	}
	if len(r.Running()) != 0 {
		t.Fatalf("finished op still listed as running: %v", r.Running())
	}
}

// TestLeaseErrorStartsNothing (card M8.4e): a leaser that errors means
// Start returns the error, the tool never runs, and OnDone never fires.
func TestLeaseErrorStartsNothing(t *testing.T) {
	tool := &fakeTool{spec: Spec{Name: "gpu", Class: Normal, NeedsGPU: true}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		t.Error("Run started despite the lease error")
		return Result{}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry: NewRegistry(tool),
		Lease: func(ctx context.Context, opID string, spec Spec) (func(), error) {
			return nil, errors.New("no unit left")
		},
		OnDone: func(jobID, opID string, res Result) { doneCh <- res },
	}

	err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "gpu"})
	if err == nil {
		t.Fatal("Start returned nil error for a leaser that errors")
	}
	if !strings.Contains(err.Error(), "no unit left") {
		t.Fatalf("Start error %q does not carry the leaser's error", err)
	}
	select {
	case res := <-doneCh:
		t.Fatalf("OnDone arrived for an op that never started: %+v", res)
	case <-time.After(100 * time.Millisecond):
	}
	if ids := r.Running(); len(ids) != 0 {
		t.Fatalf("a failed lease left a running op: %v", ids)
	}
}

// TestLeaseNotCalledForNonGPU (card M8.4e): an op whose Spec does not
// mark NeedsGPU never calls the Runner's lease, and ends done.
func TestLeaseNotCalledForNonGPU(t *testing.T) {
	var calls int32
	tool := &fakeTool{spec: Spec{Name: "cpu", Class: Normal}}
	tool.run = func(ctx context.Context, c Call, progress func()) Result {
		return Result{Status: agentjob.OpDone, Output: "cpu ok"}
	}
	doneCh := make(chan Result, 1)
	r := &Runner{
		Registry: NewRegistry(tool),
		Lease: func(ctx context.Context, opID string, spec Spec) (func(), error) {
			atomic.AddInt32(&calls, 1)
			return func() {}, nil
		},
		OnDone: func(jobID, opID string, res Result) { doneCh <- res },
	}

	if err := r.Start(Call{JobID: "j1", OpID: "op1", Name: "cpu"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	res := waitDone(t, doneCh)
	if res.Status != agentjob.OpDone {
		t.Fatalf("got %+v, want done", res)
	}
	if calls != 0 {
		t.Fatalf("leaser called %d times for a non-NeedsGPU op, want 0", calls)
	}
}
