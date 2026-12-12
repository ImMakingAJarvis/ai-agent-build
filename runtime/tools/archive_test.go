package tools

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
)

// archiveStore opens a temp store with one finished-looking job whose
// transcript is a multi-line conversation: a two-line user brief, an
// assistant message with one tool call, the tool result, and a final
// assistant summary.
func archiveStore(t *testing.T) *agentjob.Store {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	sp := agentjob.Spec{
		ID:           "job-1",
		Title:        "child job",
		Instructions: "the brief",
		Driver:       agentjob.DriverLoop,
	}
	if _, err := store.Ingest(sp); err != nil {
		t.Fatalf("ingest job: %v", err)
	}
	brief, _ := json.Marshal("Fix the login bug\nand add tests")
	call, _ := json.Marshal(archiveAssistant{
		Content: "Looking at the login code.",
		ToolCalls: []archiveCall{{
			Name:      "shell",
			Arguments: json.RawMessage(`{"cmd":"ls"}`),
		}},
	})
	tool, _ := json.Marshal(archiveTool{ToolCallID: "call_1", Content: "main.go\nauth.go"})
	final, _ := json.Marshal(archiveAssistant{Content: "Fixed. The bug was a missing nil check."})
	if _, err := store.AppendMessages("job-1",
		agentjob.LoopMessage{Role: "user", Content: brief},
		agentjob.LoopMessage{Role: "assistant", Content: call},
		agentjob.LoopMessage{Role: "tool", Content: tool},
		agentjob.LoopMessage{Role: "assistant", Content: final},
	); err != nil {
		t.Fatalf("append messages: %v", err)
	}
	return store
}

func runArchive(t *testing.T, store *agentjob.Store, args string) ops.Result {
	t.Helper()
	return NewReadArchive(store).Run(context.Background(), ops.Call{
		Args: json.RawMessage(args),
	}, nil)
}

const archiveAllWant = "Fix the login bug\n" +
	"and add tests\n" +
	"Looking at the login code.\n" +
	"tool_call: shell {\"cmd\":\"ls\"}\n" +
	"main.go\n" +
	"auth.go\n" +
	"Fixed. The bug was a missing nil check."

func TestReadArchiveAll(t *testing.T) {
	store := archiveStore(t)
	res := runArchive(t, store, `{"task_id":"job-1"}`)
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q), want done", res.Status, res.Error)
	}
	if res.Output != archiveAllWant {
		t.Errorf("output:\n%s\nwant:\n%s", res.Output, archiveAllWant)
	}
}

func TestReadArchiveQuery(t *testing.T) {
	store := archiveStore(t)

	// Case-insensitive substring: "BUG" matches both lines that hold it.
	res := runArchive(t, store, `{"task_id":"job-1","query":"BUG"}`)
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q), want done", res.Status, res.Error)
	}
	want := "Fix the login bug\nFixed. The bug was a missing nil check."
	if res.Output != want {
		t.Errorf("output %q, want %q", res.Output, want)
	}

	// A query can match rendered tool_call lines too.
	res = runArchive(t, store, `{"task_id":"job-1","query":"TOOL_CALL"}`)
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q), want done", res.Status, res.Error)
	}
	if res.Output != `tool_call: shell {"cmd":"ls"}` {
		t.Errorf("output %q", res.Output)
	}

	// No match at all: a marker, not an error.
	res = runArchive(t, store, `{"task_id":"job-1","query":"no-such-text"}`)
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q), want done", res.Status, res.Error)
	}
	if res.Output != "(no matches)" {
		t.Errorf("output %q, want (no matches)", res.Output)
	}
}

func TestReadArchiveCaps(t *testing.T) {
	store := archiveStore(t)

	// 120 more one-line user messages: the transcript is 127 lines, so the
	// result is the first 100 lines plus the trailer.
	for i := 1; i <= 120; i++ {
		line, _ := json.Marshal("line " + strconv.Itoa(i))
		if _, err := store.AppendMessages("job-1",
			agentjob.LoopMessage{Role: "user", Content: line}); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	res := runArchive(t, store, `{"task_id":"job-1"}`)
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q), want done", res.Status, res.Error)
	}
	lines := strings.Split(res.Output, "\n")
	if len(lines) != searchMax+1 {
		t.Fatalf("%d lines, want %d (cap + trailer)", len(lines), searchMax+1)
	}
	if lines[0] != "Fix the login bug" {
		t.Errorf("first line %q", lines[0])
	}
	if lines[searchMax-1] != "line 93" { // 7 base lines, then line 1..120
		t.Errorf("line %d %q, want the 100th kept line", searchMax, lines[searchMax-1])
	}
	if lines[searchMax] != "… (27 more lines)" {
		t.Errorf("trailer %q", lines[searchMax])
	}

	// A line longer than spillLineChars runes is cut and marked.
	if _, err := store.Ingest(agentjob.Spec{
		ID: "job-2", Title: "long line", Instructions: "x",
		Driver: agentjob.DriverLoop,
	}); err != nil {
		t.Fatalf("ingest job-2: %v", err)
	}
	long, _ := json.Marshal(strings.Repeat("a", spillLineChars+100))
	if _, err := store.AppendMessages("job-2",
		agentjob.LoopMessage{Role: "user", Content: long}); err != nil {
		t.Fatalf("append: %v", err)
	}
	res = runArchive(t, store, `{"task_id":"job-2"}`)
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q), want done", res.Status, res.Error)
	}
	r := []rune(res.Output)
	if len(r) != spillLineChars+1 || !strings.HasSuffix(res.Output, "…") {
		t.Errorf("output is %d runes, want %d ending in …", len(r), spillLineChars+1)
	}
}

func TestReadArchiveBadID(t *testing.T) {
	store := archiveStore(t)
	for _, id := range []string{"../x", "", "a/b"} {
		res := runArchive(t, store, `{"task_id":"`+id+`"}`)
		if res.Status != agentjob.OpFailed {
			t.Errorf("id %q: status %q, want failed", id, res.Status)
		}
		if res.Error != "bad task id" {
			t.Errorf("id %q: error %q, want bad task id", id, res.Error)
		}
	}
}

func TestReadArchiveUnknown(t *testing.T) {
	store := archiveStore(t)
	res := runArchive(t, store, `{"task_id":"ghost-1"}`)
	if res.Status != agentjob.OpFailed {
		t.Fatalf("status %q, want failed", res.Status)
	}
	if res.Error != "no such task" {
		t.Errorf("error %q, want no such task", res.Error)
	}
}
