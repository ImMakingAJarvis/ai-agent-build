// compact_test.go covers the pure decisions of compaction (card m8-3d,
// M8.3d): whether the tick compacts at all, where the keep window starts,
// and the transcript text the summary prompt receives. The wiring — the
// summary round, the snapshot and warm-slot drop — comes in a later card.
package loop

import (
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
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
