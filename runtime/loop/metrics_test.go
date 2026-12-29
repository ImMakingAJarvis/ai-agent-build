// metrics_test.go runs the Gate A scenario with the loop's metrics on
// (card ELR-33): the numbers the scenario must produce — three ticks
// (one tool_calls, two final), the ops gauge raised only while a tool
// runs, and, with a low SnapshotMinTokens, the snapshot saves and
// restore the interleaving causes.
package loop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// gateAEnv builds the Gate A scenario (gate_test.go) with the loop's
// metrics on and the snapshot threshold at minTokens.
func gateAEnv(t *testing.T, minTokens int) (*Loop, *agentjob.Store, *Metrics, *fake.Engine, chan struct{}) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for id, task := range map[string]string{"a": "task A", "b": "task B"} {
		if _, err := store.Ingest(agentjob.Spec{ID: id, Title: task, Instructions: task, Driver: "loop"}); err != nil {
			t.Fatal(err)
		}
	}

	eng := fake.New(1)
	eng.Script("task A",
		fake.Step{
			Reply: engine.Message{
				Role: "assistant",
				ToolCalls: []engine.ToolCall{
					{ID: "call_1", Name: "slow", Arguments: json.RawMessage(`{}`)},
				},
			},
			PromptTokens: 100,
			OutputTokens: 50,
		},
		fake.Step{
			Reply:        engine.Message{Role: "assistant", Content: "A done"},
			PromptTokens: 150,
			OutputTokens: 10,
		},
	)
	eng.Script("task B",
		fake.Step{
			Reply:        engine.Message{Role: "assistant", Content: "B done"},
			PromptTokens: 100,
			OutputTokens: 10,
		},
	)

	release := make(chan struct{})
	reg := ops.NewRegistry(slowTool{release: release})

	cfg := config.Default()
	cfg.SnapshotMinTokens = minTokens
	m, _ := NewMetrics()
	mgr := slot.New(
		slot.Config{Slots: cfg.Slots, SnapshotMinTokens: cfg.SnapshotMinTokens, OnSave: m.countSnapshotSave},
		eng,
		&gateJobs{states: map[string]slot.JobState{}, warm: map[string]int{}},
	)

	l := New(Deps{
		Engine:   eng,
		Slots:    mgr,
		Registry: reg,
		Store:    store,
		Config:   cfg,
		Now:      time.Now,
		Metrics:  m,
	})
	l.deps.Runner = &ops.Runner{
		Registry: reg,
		OnDone: func(jobID, opID string, res ops.Result) {
			if err := l.HandleOpDone(jobID, opID, res); err != nil {
				t.Errorf("HandleOpDone(%s, %s): %v", jobID, opID, err)
			}
		},
	}
	return l, store, m, eng, release
}

// runGateA drives the scenario to the end: A ticks and starts its slow
// tool, B ticks to done while it runs, the tool is released, and A
// finishes. afterFirstTick runs between the first and second Step.
func runGateA(t *testing.T, l *Loop, store *agentjob.Store, release chan struct{}, afterFirstTick func()) {
	t.Helper()
	ctx := context.Background()
	if err := l.Submit("a"); err != nil {
		t.Fatal(err)
	}
	if err := l.Submit("b"); err != nil {
		t.Fatal(err)
	}
	if ran, err := l.Step(ctx); err != nil || !ran {
		t.Fatalf("step 1 = %v, %v", ran, err)
	}
	if j, _ := store.Get("a"); j.Status != agentjob.Waiting {
		t.Fatalf("after A's first tick: job a is %q, want waiting", j.Status)
	}
	if afterFirstTick != nil {
		afterFirstTick()
	}
	if ran, err := l.Step(ctx); err != nil || !ran {
		t.Fatalf("step 2 = %v, %v", ran, err)
	}
	if j, _ := store.Get("b"); j.Status != agentjob.Done {
		t.Fatalf("after B's tick: job b is %q, want done", j.Status)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		j, err := store.Get("a")
		if err == nil && j.Status == agentjob.Ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job a did not come back to ready (status %q, err %v)", j.Status, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The store says ready a moment before the loop queues the job, so an
	// early Step can find nothing to run: step until it does.
	for {
		ran, err := l.Step(ctx)
		if err != nil {
			t.Fatalf("step 3: %v", err)
		}
		if ran {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("step 3: job a was never queued")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestGateAMetrics: the scenario records three ticks — one tool_calls,
// two final, no errors — and the ops gauge is 1 only while A's slow
// tool runs.
func TestGateAMetrics(t *testing.T) {
	l, store, m, _, release := gateAEnv(t, config.Default().SnapshotMinTokens)

	opsDuringOp := -1.0
	runGateA(t, l, store, release, func() {
		opsDuringOp = testutil.ToFloat64(m.OpsRunning)
	})

	if got := testutil.ToFloat64(m.OpsRunning); got != 0 {
		t.Errorf("ops_running = %v after the scenario, want 0", got)
	}
	if opsDuringOp != 1 {
		t.Errorf("ops_running = %v while A's tool was running, want 1", opsDuringOp)
	}

	final := testutil.ToFloat64(m.TicksTotal.WithLabelValues(tickOutcomeFinal))
	toolCalls := testutil.ToFloat64(m.TicksTotal.WithLabelValues(tickOutcomeToolCalls))
	errTicks := testutil.ToFloat64(m.TicksTotal.WithLabelValues(tickOutcomeError))
	if got := final + toolCalls + errTicks; got != 3 {
		t.Errorf("ticks_total sums to %v (final %v, tool_calls %v, error %v), want 3", got, final, toolCalls, errTicks)
	}
	if toolCalls != 1 {
		t.Errorf("ticks with outcome tool_calls = %v, want 1", toolCalls)
	}
	if final != 2 {
		t.Errorf("ticks with outcome final = %v, want 2", final)
	}
	if errTicks != 0 {
		t.Errorf("ticks with outcome error = %v, want 0", errTicks)
	}

	// 100+100+150 prompt, 50+10+10 output, across the three ticks.
	if got := testutil.ToFloat64(m.PromptTokens); got != 350 {
		t.Errorf("prompt_tokens_total = %v, want 350", got)
	}
	if got := testutil.ToFloat64(m.OutputTokens); got != 70 {
		t.Errorf("output_tokens_total = %v, want 70", got)
	}

	if n := testutil.CollectAndCount(m.WarmHits); n != 1 {
		t.Errorf("loopd_warm_hits_total: collected %d series, want 1", n)
	}
	if got := testutil.ToFloat64(m.WarmHits); got < 0 {
		t.Errorf("warm_hits_total = %v, want >= 0", got)
	}
}

// TestGateAMetricsSnapshotSaves: with a low SnapshotMinTokens, the
// interleaving evicts both jobs once each — two saves — and A's second
// tick restores from a.bin.
func TestGateAMetricsSnapshotSaves(t *testing.T) {
	l, store, m, eng, release := gateAEnv(t, 100)

	runGateA(t, l, store, release, nil)

	if got := testutil.ToFloat64(m.SnapshotSaves); got != 2 {
		t.Errorf("snapshot_saves_total = %v, want 2 (a evicted for b, b for a)", got)
	}
	if got := len(eng.Saved()); got != 2 {
		t.Errorf("the engine saved %d snapshots, want 2: %v", got, eng.Saved())
	}
	if got := testutil.ToFloat64(m.SnapshotRestores); got != 1 {
		t.Errorf("snapshot_restores_total = %v, want 1 (a refilled from a.bin)", got)
	}
}

// TestMetricsIdleWhileReady: the idle counter counts the time the
// ready list sat non-empty while no tick was running.
func TestMetricsIdleWhileReady(t *testing.T) {
	eng := fake.New(1)
	l, _, _ := newTickEnv(t, eng, captureTool{name: "shell"})
	m, _ := NewMetrics()
	l.deps.Metrics = m
	eng.Script(tickInstructions, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "x"},
		PromptTokens: 10, OutputTokens: 10,
	})

	now := time.Now()
	l.deps.Now = func() time.Time { return now }
	if err := l.Submit(tickJobID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Second)
	if ran, err := l.Step(context.Background()); err != nil || !ran {
		t.Fatalf("step = %v, %v", ran, err)
	}
	if got := testutil.ToFloat64(m.IdleWhileReadySeconds); got != 2 {
		t.Errorf("idle_while_ready_seconds = %v, want 2", got)
	}
}

// TestChatMetricsOutcomes: one chat per outcome — ok, error, busy and
// canceled — and each is counted exactly once under its labels in
// jarvis_loop_chat_total (card m5-5f).
func TestChatMetricsOutcomes(t *testing.T) {
	eng := fake.New(2)
	l, _, _ := newChatEnv(t, eng)
	m, _ := NewMetrics()
	l.deps.Metrics = m
	req := engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}}
	emit := func(ch engine.Chunk) error { return nil }

	// ok: a normal reply to the Done chunk.
	eng.Script(chatKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "ok"},
		PromptTokens: 10, OutputTokens: 5,
	})
	if _, err := l.Chat(context.Background(), "chat", req, emit); err != nil {
		t.Fatalf("ok chat: %v", err)
	}

	// error: the emit fails, so the stream ends without a Done chunk.
	eng.Script(chatKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "boom"},
		PromptTokens: 10, OutputTokens: 5,
	})
	emitErr := errors.New("emit failed")
	if _, err := l.Chat(context.Background(), "chat", req,
		func(ch engine.Chunk) error { return emitErr }); !errors.Is(err, emitErr) {
		t.Fatalf("error chat = %v, want the emit error", err)
	}

	// busy and canceled: both slots held by blocked build ticks.
	if _, err := l.deps.Slots.Acquire(context.Background(), "b0"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.deps.Slots.Acquire(context.Background(), "b1"); err != nil {
		t.Fatal(err)
	}
	l.deps.Config.ChatWaitMs = 20
	l.chatPoll = time.Millisecond
	clk := &stepClock{now: time.Unix(0, 0), step: 5 * time.Millisecond}
	l.deps.Now = clk.Now
	if _, err := l.Chat(context.Background(), "chat", req, emit); !errors.Is(err, ErrChatBusy) {
		t.Fatalf("busy chat = %v, want ErrChatBusy", err)
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := l.Chat(cctx, "chat", req, emit); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled chat = %v, want context.Canceled", err)
	}

	for _, outcome := range []string{chatOutcomeOK, chatOutcomeBusy, chatOutcomeCanceled, chatOutcomeError} {
		if got := testutil.ToFloat64(m.ChatTotal.WithLabelValues("chat", outcome)); got != 1 {
			t.Errorf("chat_total{class=\"chat\",outcome=%q} = %v, want 1", outcome, got)
		}
	}
	if got := testutil.ToFloat64(m.ChatTotal.WithLabelValues("voice", chatOutcomeOK)); got != 0 {
		t.Errorf("chat_total{class=\"voice\",outcome=\"ok\"} = %v, want 0 (no voice chats ran)", got)
	}
}

// TestChatMetricsNilSafe: a nil *Metrics records nothing and does not
// panic — the methods are safe to call, and a loop without metrics runs
// its chat paths quietly (card m5-5f).
func TestChatMetricsNilSafe(t *testing.T) {
	var m *Metrics
	m.chatDone("chat", chatOutcomeOK, time.Second)
	m.chatPreempted()

	eng := fake.New(2)
	l, _, _ := newChatEnv(t, eng) // Deps.Metrics is nil
	eng.Script(chatKey, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "ok"},
		PromptTokens: 10, OutputTokens: 5,
	})
	if _, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error { return nil }); err != nil {
		t.Fatalf("Chat through a nil *Metrics: %v", err)
	}
}

// TestChatWaitBuckets: the wait of a busy chat lands in the right
// bucket — a 2s wait in the 3s bucket, not the 1s one (card m5-5f).
func TestChatWaitBuckets(t *testing.T) {
	eng := fake.New(2)
	l, _, _ := newChatEnv(t, eng)
	m, _ := NewMetrics()
	l.deps.Metrics = m
	// Both slots held: the chat will give up busy.
	if _, err := l.deps.Slots.Acquire(context.Background(), "b0"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.deps.Slots.Acquire(context.Background(), "b1"); err != nil {
		t.Fatal(err)
	}
	// A 2s step clock and a 1s budget: the first poll finds 2s gone, so
	// the whole wait — and the observed one — is exactly 2s.
	l.deps.Config.ChatWaitMs = 1000
	l.chatPoll = time.Millisecond
	clk := &stepClock{now: time.Unix(0, 0), step: 2 * time.Second}
	l.deps.Now = clk.Now
	_, err := l.Chat(context.Background(), "chat",
		engine.ChatRequest{Messages: []engine.Message{{Role: "user", Content: chatKey}}},
		func(ch engine.Chunk) error { return nil })
	if !errors.Is(err, ErrChatBusy) {
		t.Fatalf("Chat = %v, want ErrChatBusy", err)
	}
	if err := testutil.CollectAndCompare(m.ChatWaitSeconds, strings.NewReader(`
		# HELP jarvis_loop_chat_wait_seconds Time from a chat request to its slot lease; the whole wait for a busy chat.
		# TYPE jarvis_loop_chat_wait_seconds histogram
		jarvis_loop_chat_wait_seconds_bucket{class="chat",le="0.05"} 0
		jarvis_loop_chat_wait_seconds_bucket{class="chat",le="0.25"} 0
		jarvis_loop_chat_wait_seconds_bucket{class="chat",le="1"} 0
		jarvis_loop_chat_wait_seconds_bucket{class="chat",le="3"} 1
		jarvis_loop_chat_wait_seconds_bucket{class="chat",le="10"} 1
		jarvis_loop_chat_wait_seconds_bucket{class="chat",le="30"} 1
		jarvis_loop_chat_wait_seconds_bucket{class="chat",le="+Inf"} 1
		jarvis_loop_chat_wait_seconds_sum{class="chat"} 2
		jarvis_loop_chat_wait_seconds_count{class="chat"} 1
	`)); err != nil {
		t.Errorf("chat_wait_seconds after a 2s busy wait: %v", err)
	}
}

// TestSuspendMetrics: a Suspend that cuts one running tick and saves one
// warm cache records the gauge, the histogram and both counters (card
// m6-2l); Resume lowers the gauge.
func TestSuspendMetrics(t *testing.T) {
	eng := fake.New(2)
	hold := &holdEngine{Engine: eng, release: make(chan struct{})}
	l, store, mgr := newSuspendSlotEnv(t, []int{0, 1}, hold)
	m, _ := NewMetrics()
	l.deps.Metrics = m
	if _, err := store.Ingest(agentjob.Spec{
		ID: "j2", Title: "second job", Instructions: "count to four",
		Driver: "loop", Workspace: "/ws/j2",
	}); err != nil {
		t.Fatal(err)
	}

	// One tick blocked mid-reply (cut by the short grace) and one warm
	// cache over the snapshot threshold (saved by the Suspend).
	done := startBlockedTick(t, l, eng)
	warmSlot(t, mgr, "j2", 5000)

	res, err := l.Suspend(context.Background(), 50*time.Millisecond)
	if err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if res.Preempted != tickJobID || len(res.Snapshots) != 1 || res.Snapshots[0] != "j2" {
		t.Fatalf("Suspend = %+v, want the preempted tick and the j2 snapshot", res)
	}
	if got := testutil.ToFloat64(m.ModelSuspended); got != 1 {
		t.Errorf("model_suspended = %v after Suspend, want 1", got)
	}
	if n := testutil.CollectAndCount(m.SuspendSeconds); n != 1 {
		t.Errorf("suspend_seconds: collected %d series, want 1 (one observed suspend)", n)
	}
	if got := testutil.ToFloat64(m.SuspendPreemptionsTotal); got != 1 {
		t.Errorf("suspend_preemptions_total = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.SuspendSnapshotsTotal); got != 1 {
		t.Errorf("suspend_snapshots_total = %v, want 1", got)
	}

	if _, err := l.Resume(context.Background()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := testutil.ToFloat64(m.ModelSuspended); got != 0 {
		t.Errorf("model_suspended = %v after Resume, want 0", got)
	}
	<-done
}
