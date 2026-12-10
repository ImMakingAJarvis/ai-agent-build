// compact_test.go covers the compaction of long-lived conversations
// (cards m8-3d, m8-3e; M8.3d, M8.3e): the pure decisions — whether the
// tick compacts at all, where the keep window starts, and the
// transcript text the summary prompt receives — and the wiring: the
// summary round, the rewritten log, the snapshot and warm-slot drop,
// and the error contract (a failed summary round fails the tick, and
// the next tick retries on the same log).
package loop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
	"github.com/prometheus/client_golang/prometheus"
)

// longLivedJob builds a job with the long-lived tag and a measured context
// of tokens.
func longLivedJob(tokens int) agentjob.Job {
	j := agentjob.Job{}
	j.Spec.ID = "job1"
	j.Spec.Tags = []string{agentjob.TagLongLived}
	j.State.Tokens = tokens
	return j
}

func TestShouldCompact(t *testing.T) {
	tagged := longLivedJob(50_000)

	// Off with CompactAt 0, even for a tagged job far past any count.
	cfg := config.Config{CompactAt: 0, CompactKeep: 30}
	if shouldCompact(cfg, tagged) {
		t.Fatal("shouldCompact with CompactAt 0: want false, got true")
	}

	// Off for a non-tagged job at the threshold.
	cfg = config.Config{CompactAt: 50_000, CompactKeep: 30}
	plain := tagged
	plain.Spec.Tags = nil
	if shouldCompact(cfg, plain) {
		t.Fatal("shouldCompact for a non-tagged job at the threshold: want false, got true")
	}

	// On for a tagged job at the threshold.
	if !shouldCompact(cfg, tagged) {
		t.Fatal("shouldCompact for a tagged job at the threshold: want true, got false")
	}

	// Below the threshold the tagged job stays off: the check is on the
	// engine-measured context, >=, not a sum of per-message tokens.
	below := longLivedJob(49_999)
	if shouldCompact(cfg, below) {
		t.Fatal("shouldCompact below the threshold: want false, got true")
	}
}

func TestSplitPoint(t *testing.T) {
	// Ten mixed messages: the window of keep=3 starts at the assistant
	// message at index 7, keeping exactly three.
	msgs := []agentjob.LoopMessage{
		userMsg("1"),
		assistantMsg("a1", engine.ToolCall{ID: "c1", Name: "bash"}),
		toolMsg("c1", "r1"),
		userMsg("2"),
		assistantMsg("a2", engine.ToolCall{ID: "c2", Name: "bash"}),
		toolMsg("c2", "r2"),
		userMsg("3"),
		assistantMsg("a3", engine.ToolCall{ID: "c3", Name: "bash"}),
		toolMsg("c3", "r3"),
		userMsg("4"),
	}
	if got := splitPoint(msgs, 3); got != 7 {
		t.Fatalf("splitPoint keeps exactly keep: got %d, want 7", got)
	}

	// Walk back over trailing tool results: keep=5 lands on the second of
	// two results, so the window widens to start at the assistant message
	// that called them — the kept tail never starts with a tool result.
	walk := []agentjob.LoopMessage{
		userMsg("1"),
		assistantMsg("a1",
			engine.ToolCall{ID: "c1", Name: "bash"},
			engine.ToolCall{ID: "c2", Name: "bash"}),
		toolMsg("c1", "r1"),
		toolMsg("c2", "r2"),
		assistantMsg("a2", engine.ToolCall{ID: "c3", Name: "bash"}),
		toolMsg("c3", "r3"),
		userMsg("2"),
		assistantMsg("done"),
	}
	if got := splitPoint(walk, 5); got != 1 {
		t.Fatalf("splitPoint walk back over tool results: got %d, want 1", got)
	}

	// A log shorter than keep keeps nothing.
	if got := splitPoint(msgs[:2], 5); got != 0 {
		t.Fatalf("splitPoint on a log shorter than keep: got %d, want 0", got)
	}
	// keep >= len keeps nothing.
	if got := splitPoint(msgs, len(msgs)); got != 0 {
		t.Fatalf("splitPoint with keep == len: got %d, want 0", got)
	}
	if got := splitPoint(msgs, len(msgs)+5); got != 0 {
		t.Fatalf("splitPoint with keep > len: got %d, want 0", got)
	}
}

func TestRenderTranscript(t *testing.T) {
	msgs := []agentjob.LoopMessage{
		userMsg("do the thing"),
		assistantMsg("calling bash",
			engine.ToolCall{ID: "c1", Name: "bash"},
			engine.ToolCall{ID: "c2", Name: "read"}),
		toolMsg("c1", "exit 0"),
		assistantMsg("done, it worked"),
	}
	want := "USER: do the thing\n" +
		"ASSISTANT: calling bash (calls: bash, read)\n" +
		"TOOL: exit 0\n" +
		"ASSISTANT: done, it worked\n"
	if got := renderTranscript(msgs); got != want {
		t.Fatalf("renderTranscript:\ngot:\n%s\nwant:\n%s", got, want)
	}

	// An assistant message with only tool calls still names them.
	only := []agentjob.LoopMessage{
		assistantMsg("", engine.ToolCall{ID: "c1", Name: "bash"}),
	}
	if got, want := renderTranscript(only), "ASSISTANT: (calls: bash)\n"; got != want {
		t.Fatalf("renderTranscript tool-calls-only assistant:\ngot:\n%s\nwant:\n%s", got, want)
	}

	// A message longer than the cap is cut at 2000 runes with the marker.
	long := strings.Repeat("x", 2500)
	got := renderTranscript([]agentjob.LoopMessage{userMsg(long)})
	wantCut := "USER: " + strings.Repeat("x", 2000) + "...[truncated]\n"
	if got != wantCut {
		t.Fatalf("renderTranscript truncation: got %d runes, want %d",
			len([]rune(got)), len([]rune(wantCut)))
	}
}

// --- the wiring (card m8-3e) ---

// compactRecEngine records the Chat requests and the EraseSlot calls it
// forwards to the fake engine.
type compactRecEngine struct {
	*fake.Engine
	mu     sync.Mutex
	reqs   []engine.ChatRequest
	erased []int
}

func (r *compactRecEngine) Chat(ctx context.Context, req engine.ChatRequest) (engine.Stream, error) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	r.mu.Unlock()
	return r.Engine.Chat(ctx, req)
}

func (r *compactRecEngine) EraseSlot(ctx context.Context, slotNum int) error {
	r.mu.Lock()
	r.erased = append(r.erased, slotNum)
	r.mu.Unlock()
	return r.Engine.EraseSlot(ctx, slotNum)
}

func (r *compactRecEngine) requests() []engine.ChatRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]engine.ChatRequest, len(r.reqs))
	copy(out, r.reqs)
	return out
}

func (r *compactRecEngine) erasedSlots() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]int, len(r.erased))
	copy(out, r.erased)
	return out
}

// newCompactEnv builds a loop over a real file store: one ingested job
// (tagged when tags is non-empty) carrying msgs as its existing log, a
// measured context of tokens, and a snapshot reference for the wiring to
// clear. The job's instructions are the fake engine's ask key; the slot
// manager reads the gateJobs map (gate_test.go), so every lease starts
// cold.
func newCompactEnv(t *testing.T, eng engine.Engine, cfg config.Config, tags []string, tokens int, msgs ...agentjob.LoopMessage) (*Loop, *agentjob.Store) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Ingest(agentjob.Spec{
		ID: tickJobID, Title: "compact job", Instructions: tickInstructions,
		Driver: "loop", Workspace: "/ws/" + tickJobID, Tags: tags,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendMessages(tickJobID, msgs...); err != nil {
		t.Fatal(err)
	}
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	st := j.State
	st.Tokens = tokens
	st.Snapshot = &agentjob.SnapshotRef{File: tickJobID + ".bin", Fingerprint: "fake-model", Tokens: tokens}
	if err := store.SetStatus(tickJobID, st); err != nil {
		t.Fatal(err)
	}
	reg := ops.NewRegistry(captureTool{name: "shell"})
	mgr := slot.New(slot.Config{Slots: cfg.Slots, SnapshotMinTokens: cfg.SnapshotMinTokens},
		eng, &gateJobs{states: map[string]slot.JobState{}, warm: map[string]int{}})
	l := New(Deps{
		Engine: eng, Slots: mgr, Runner: &ops.Runner{Registry: reg}, Registry: reg,
		Store: store, Config: cfg, Now: time.Now,
	})
	return l, store
}

// counterValue gathers the current value of the counter named name from
// reg.
func counterValue(t *testing.T, reg *prometheus.Registry, name string) float64 {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		if ms := mf.GetMetric(); len(ms) > 0 {
			return ms[0].GetCounter().GetValue()
		}
	}
	t.Fatalf("metric %s not found in the registry", name)
	return 0
}

// TestCompactTick: a long-lived job past the threshold compacts before
// its model round — one extra, tool-less Chat with the transcript of
// the dropped head — and then runs its normal ask. The log becomes the
// summary message (carrying the summary round's output tokens) plus the
// kept tail, renumbered; the snapshot reference is cleared and the
// engine's slot is erased, so the ask re-prefills the compacted
// conversation cold. One compaction is counted.
func TestCompactTick(t *testing.T) {
	log := []agentjob.LoopMessage{
		userMsg("step 1"),
		assistantMsg("doing 1", engine.ToolCall{ID: "c1", Name: "bash"}),
		toolMsg("c1", "ok 1"),
		userMsg("step 2"),
		assistantMsg("doing 2", engine.ToolCall{ID: "c2", Name: "bash"}),
		toolMsg("c2", "ok 2"),
		assistantMsg("halfway there"),
	}
	cfg := config.Default()
	cfg.CompactAt = 50_000
	cfg.CompactKeep = 3
	eng := fake.New(1)
	rec := &compactRecEngine{Engine: eng}
	m, reg := NewMetrics()
	l, store := newCompactEnv(t, rec, cfg, []string{agentjob.TagLongLived}, 60_000, log...)
	l.deps.Metrics = m

	// Seven messages, keep 3: the split is at index 4, an assistant
	// message — no walk back — so the transcript is the first four.
	transcript := renderTranscript(log[:4])
	eng.Script(transcript, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "the summary"},
		PromptTokens: 500, OutputTokens: 42,
	})
	eng.Script(tickInstructions, fake.Step{
		Reply:        engine.Message{Role: "assistant", Content: "all done"},
		PromptTokens: 100, OutputTokens: 10,
	})
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick: %v", err)
	}

	// Two model rounds: the summary, then the normal ask with the job's
	// tools and prompt cache.
	reqs := rec.requests()
	if len(reqs) != 2 {
		t.Fatalf("chats = %d, want 2 (summary + ask)", len(reqs))
	}
	sum := reqs[0]
	if len(sum.Tools) != 0 || sum.CachePrompt {
		t.Errorf("summary round: %d tools, cachePrompt %v, want no tools and no cache", len(sum.Tools), sum.CachePrompt)
	}
	if len(sum.Messages) != 2 || sum.Messages[0].Role != "system" || sum.Messages[0].Content != compactSummaryPrompt {
		t.Errorf("summary round's first message = %+v, want the fixed prompt", sum.Messages[0])
	}
	if sum.Messages[1].Role != "user" || sum.Messages[1].Content != transcript {
		t.Errorf("summary round's second message = role %q content %q, want the transcript", sum.Messages[1].Role, sum.Messages[1].Content)
	}
	if ask := reqs[1]; len(ask.Tools) != 1 || !ask.CachePrompt {
		t.Errorf("ask: %d tools, cachePrompt %v, want the shell tool and the cache", len(ask.Tools), ask.CachePrompt)
	}

	// The log: the summary as one user message at the front, carrying
	// the summary round's output tokens, then the kept tail, then the
	// ask's reply — the Seq renumbered from 1.
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 5 {
		t.Fatalf("messages = %d, want 5 (summary + kept tail + ask reply)", len(msgs))
	}
	var head string
	if err := json.Unmarshal(msgs[0].Content, &head); err != nil {
		t.Fatalf("head content %s: %v", msgs[0].Content, err)
	}
	if want := "[runtime] compacted summary of the first 4 messages: the summary"; head != want {
		t.Errorf("head = %q, want %q", head, want)
	}
	if msgs[0].Role != "user" || msgs[0].Tokens != 42 {
		t.Errorf("head = role %q tokens %d, want user with the summary round's 42 output tokens", msgs[0].Role, msgs[0].Tokens)
	}
	if msgs[1].Role != "assistant" || msgs[2].Role != "tool" || msgs[3].Role != "assistant" {
		t.Errorf("kept tail roles = %s %s %s, want assistant tool assistant", msgs[1].Role, msgs[2].Role, msgs[3].Role)
	}
	for i, msg := range msgs {
		if msg.Seq != i+1 {
			t.Errorf("message %d has Seq %d, want %d (renumbered)", i, msg.Seq, i+1)
		}
	}

	// The snapshot reference is cleared — the stale-drop convention —
	// and the engine's slot was erased, so the ask re-prefilled cold.
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Snapshot != nil && j.Snapshot.File != "" {
		t.Errorf("snapshot = %+v, want cleared", j.Snapshot)
	}
	if got := rec.erasedSlots(); len(got) != 1 || got[0] != 0 {
		t.Errorf("erased slots = %v, want [0]", got)
	}
	if got := counterValue(t, reg, "loopd_compactions_total"); got != 1 {
		t.Errorf("loopd_compactions_total = %v, want 1", got)
	}

	// The tick continued into its normal ask: the job is done with the
	// ask's reply, and the slot went back to the pool.
	if j.Status != agentjob.Done || j.Summary != "all done" {
		t.Errorf("job is %q (summary %q), want done (summary %q)", j.Status, j.Summary, "all done")
	}
	if _, err := l.deps.Slots.Acquire(context.Background(), "other"); err != nil {
		t.Errorf("slot not released: Acquire(other) = %v", err)
	}
}

// assertOneChatUntouched checks the tick ran exactly one model round —
// the normal ask, no summary — and the log is the original plus the
// ask's reply: no compaction summary at the head.
func assertOneChatUntouched(t *testing.T, rec *compactRecEngine, store *agentjob.Store, orig []agentjob.LoopMessage) {
	t.Helper()
	if reqs := rec.requests(); len(reqs) != 1 {
		t.Fatalf("chats = %d, want 1 (no summary round)", len(reqs))
	}
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != len(orig)+1 {
		t.Fatalf("messages = %d, want %d (the log plus the ask's reply)", len(msgs), len(orig)+1)
	}
	var head string
	if err := json.Unmarshal(msgs[0].Content, &head); err != nil {
		t.Fatalf("head content %s: %v", msgs[0].Content, err)
	}
	if strings.HasPrefix(head, "[runtime] compacted summary") {
		t.Error("the log head is a compaction summary: the job was compacted")
	}
}

// TestCompactUntaggedJobIsLeftAlone: a job without the long-lived tag at
// the threshold compacts nothing — no extra Chat, and the log and the
// snapshot reference stay put.
func TestCompactUntaggedJobIsLeftAlone(t *testing.T) {
	log := []agentjob.LoopMessage{
		userMsg("step 1"),
		assistantMsg("doing 1", engine.ToolCall{ID: "c1", Name: "bash"}),
		toolMsg("c1", "ok 1"),
		userMsg("step 2"),
	}
	cfg := config.Default()
	cfg.CompactAt = 50_000
	cfg.CompactKeep = 1
	eng := fake.New(1)
	rec := &compactRecEngine{Engine: eng}
	l, store := newCompactEnv(t, rec, cfg, nil, 60_000, log...)
	eng.Script(tickInstructions, fake.Step{
		Reply: engine.Message{Role: "assistant", Content: "done"}, PromptTokens: 10, OutputTokens: 1,
	})
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick: %v", err)
	}
	assertOneChatUntouched(t, rec, store, log)
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Snapshot == nil || j.Snapshot.File != tickJobID+".bin" {
		t.Errorf("snapshot = %+v, want the untouched reference", j.Snapshot)
	}
}

// TestCompactBelowThresholdIsLeftAlone: a tagged job under the
// threshold compacts nothing.
func TestCompactBelowThresholdIsLeftAlone(t *testing.T) {
	log := []agentjob.LoopMessage{
		userMsg("step 1"),
		assistantMsg("doing 1"),
		userMsg("step 2"),
	}
	cfg := config.Default()
	cfg.CompactAt = 50_000
	cfg.CompactKeep = 1
	eng := fake.New(1)
	rec := &compactRecEngine{Engine: eng}
	l, store := newCompactEnv(t, rec, cfg, []string{agentjob.TagLongLived}, 49_999, log...)
	eng.Script(tickInstructions, fake.Step{
		Reply: engine.Message{Role: "assistant", Content: "done"}, PromptTokens: 10, OutputTokens: 1,
	})
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick: %v", err)
	}
	assertOneChatUntouched(t, rec, store, log)
}

// TestCompactShortLogIsLeftAlone: a tagged job at the threshold whose
// log is shorter than the keep window compacts nothing — there is no
// head to summarize, and the job keeps growing until it has more.
func TestCompactShortLogIsLeftAlone(t *testing.T) {
	log := []agentjob.LoopMessage{userMsg("step 1"), assistantMsg("doing 1")}
	cfg := config.Default()
	cfg.CompactAt = 50_000
	cfg.CompactKeep = 3
	eng := fake.New(1)
	rec := &compactRecEngine{Engine: eng}
	l, store := newCompactEnv(t, rec, cfg, []string{agentjob.TagLongLived}, 60_000, log...)
	eng.Script(tickInstructions, fake.Step{
		Reply: engine.Message{Role: "assistant", Content: "done"}, PromptTokens: 10, OutputTokens: 1,
	})
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("tick: %v", err)
	}
	assertOneChatUntouched(t, rec, store, log)
}

// TestCompactFailedSummary: a summary round that fails fails the tick
// with the engine's error: no runtime note, the log untouched, the
// snapshot reference still set, the slot released, the job back to
// ready — and the next tick retries on the same log, where the summary
// succeeds.
func TestCompactFailedSummary(t *testing.T) {
	log := []agentjob.LoopMessage{
		userMsg("step 1"),
		assistantMsg("doing 1", engine.ToolCall{ID: "c1", Name: "bash"}),
		toolMsg("c1", "ok 1"),
		userMsg("step 2"),
		assistantMsg("doing 2", engine.ToolCall{ID: "c2", Name: "bash"}),
		toolMsg("c2", "ok 2"),
		assistantMsg("halfway there"),
	}
	cfg := config.Default()
	cfg.CompactAt = 50_000
	cfg.CompactKeep = 3
	eng := fake.New(1)
	rec := &compactRecEngine{Engine: eng}
	l, store := newCompactEnv(t, rec, cfg, []string{agentjob.TagLongLived}, 60_000, log...)
	boom := errors.New("the summary round died")
	transcript := renderTranscript(log[:4])
	eng.Script(transcript,
		fake.Step{Err: boom},
		fake.Step{Reply: engine.Message{Role: "assistant", Content: "the summary"}, PromptTokens: 500, OutputTokens: 42},
	)
	eng.Script(tickInstructions, fake.Step{
		Reply: engine.Message{Role: "assistant", Content: "all done"}, PromptTokens: 100, OutputTokens: 10,
	})

	// The first tick fails in the summary round.
	err := l.tick(context.Background(), tickJobID)
	if !errors.Is(err, boom) {
		t.Fatalf("tick err = %v, want the summary round's error", err)
	}
	// The log is untouched: no summary, no runtime note.
	msgs, err := store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != len(log) {
		t.Fatalf("messages = %d, want %d (the log untouched)", len(msgs), len(log))
	}
	// The snapshot reference is still set: nothing was invalidated, and
	// the job is back to ready.
	j, err := store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("status = %q, want ready", j.Status)
	}
	if j.Snapshot == nil || j.Snapshot.File != tickJobID+".bin" {
		t.Errorf("snapshot = %+v, want the untouched reference", j.Snapshot)
	}
	// The slot went back: another job can take it — and give it back to
	// the job for the retry.
	other, err := l.deps.Slots.Acquire(context.Background(), "other")
	if err != nil {
		t.Fatalf("slot not released: Acquire(other) = %v", err)
	}
	l.deps.Slots.Release(other, 0)

	// The next tick retries on the same log: the summary now succeeds
	// and the tick continues into its ask.
	if err := l.tick(context.Background(), tickJobID); err != nil {
		t.Fatalf("retry tick: %v", err)
	}
	msgs, err = store.Messages(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 5 {
		t.Fatalf("messages after the retry = %d, want 5 (summary + kept tail + ask reply)", len(msgs))
	}
	var head string
	if err := json.Unmarshal(msgs[0].Content, &head); err != nil {
		t.Fatalf("head content %s: %v", msgs[0].Content, err)
	}
	if want := "[runtime] compacted summary of the first 4 messages: the summary"; head != want {
		t.Errorf("head = %q, want %q", head, want)
	}
	j, err = store.Get(tickJobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Done || j.Summary != "all done" {
		t.Errorf("job is %q (summary %q), want done (summary %q)", j.Status, j.Summary, "all done")
	}
}
