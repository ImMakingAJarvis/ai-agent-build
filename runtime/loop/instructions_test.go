package loop

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/instructions"
)

// TestPromptStartsWithInstructions pins the card ELR-130 (M4.9a) shape:
// the instruction text is the FIRST message of the prompt, before the
// fixed system message and the job's instructions.
func TestPromptStartsWithInstructions(t *testing.T) {
	const brief = "DRIVER BRIEF\nwork in the workspace, finish with a summary"
	l, _, _ := newTickEnv(t, fake.New(1))
	l.deps.Instructions = func(workdir string) (string, error) { return brief, nil }

	msgs, err := l.prompt(tickJobID)
	if err != nil {
		t.Fatalf("prompt = %v", err)
	}
	if len(msgs) < 3 {
		t.Fatalf("prompt has %d messages, want at least 3", len(msgs))
	}
	if msgs[0].Role != "system" || msgs[0].Content != brief {
		t.Errorf("first message = %+v, want the instruction text", msgs[0])
	}
	if msgs[1].Role != "system" || msgs[1].Content != systemPrompt {
		t.Errorf("second message = %+v, want the fixed system prompt", msgs[1])
	}
	if msgs[2].Role != "user" || msgs[2].Content != tickInstructions {
		t.Errorf("third message = %+v, want the job's instructions", msgs[2])
	}
	// Without Deps.Instructions the prompt keeps its old shape.
	l2, _, _ := newTickEnv(t, fake.New(1))
	msgs2, err := l2.prompt(tickJobID)
	if err != nil {
		t.Fatalf("prompt (no Instructions) = %v", err)
	}
	if msgs2[0].Content != systemPrompt {
		t.Errorf("first message without Instructions = %q, want the fixed system prompt", msgs2[0].Content)
	}
}

// TestPromptPrefixStableAfterFileEdit proves the cache: once the
// instruction text is computed, editing a CLAUDE.md does not change a
// running task's prompt, so the prefix stays byte-identical for the
// engine's prompt cache (card ELR-130).
func TestPromptPrefixStableAfterFileEdit(t *testing.T) {
	l, store, _ := newTickEnv(t, fake.New(1))
	workdir := filepath.Join(t.TempDir(), "wd")
	if err := os.MkdirAll(workdir, 0o755); err != nil {
		t.Fatal(err)
	}
	claude := filepath.Join(workdir, "CLAUDE.md")
	if err := os.WriteFile(claude, []byte("rules: version one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Ingest(agentjob.Spec{
		ID: "instrjob", Title: "instr job", Instructions: "do the thing",
		Driver: "loop", Workspace: workdir,
	}); err != nil {
		t.Fatal(err)
	}
	l.deps.Instructions = func(workdir string) (string, error) {
		return instructions.Load(nil, workdir, nil)
	}

	p1, err := l.prompt("instrjob")
	if err != nil {
		t.Fatalf("prompt = %v", err)
	}
	if !strings.Contains(p1[0].Content, "version one") {
		t.Fatalf("first prompt does not carry CLAUDE.md:\n%s", p1[0].Content)
	}

	// A later edit of the file must not reach a running task.
	if err := os.WriteFile(claude, []byte("rules: version two"), 0o644); err != nil {
		t.Fatal(err)
	}
	p2, err := l.prompt("instrjob")
	if err != nil {
		t.Fatalf("prompt after edit = %v", err)
	}
	if !reflect.DeepEqual(p1, p2) {
		t.Errorf("prompt changed after a CLAUDE.md edit:\nfirst:  %q\nsecond: %q",
			p1[0].Content, p2[0].Content)
	}
}
