package agentjob

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	jobrunner "github.com/ImMakingAJarvis/ai-agent-build/internal/runner"
)

// TestPromptJobNotesSpec: every round's prompt ends with the job-notes
// specification (pgq-28 / runner-job-notes), after the job text — the
// closing instructions ask for job-notes.md by exact name, with the 40-line
// cap and the four topics.
func TestPromptJobNotesSpec(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "jn1", Title: "jn", Instructions: "do the thing", Priority: 5, CreatedAt: time.Now().UTC()})
	j, err := s.Get("jn1")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: s, Brief: func(string) string { return "RULES" }, StackStatus: func() string { return "" }, Capabilities: func() string { return "" }}
	p := r.Prompt(j, "local", "")
	if !strings.Contains(p, jobrunner.JobNotesSpec) {
		t.Fatalf("prompt lacks the job-notes spec:\n%s", p)
	}
	if !strings.Contains(p, "job-notes.md") || !strings.Contains(p, "at most 40 lines") {
		t.Errorf("spec does not name the file and cap:\n%s", p)
	}
	// It closes the prompt: after the job instructions, last block in.
	si, ti := strings.Index(p, jobrunner.JobNotesSpec), strings.Index(p, "do the thing")
	if si < ti {
		t.Errorf("job-notes spec must come after the instructions (spec=%d instructions=%d)", si, ti)
	}
	if tail := strings.TrimSpace(p); !strings.HasSuffix(tail, "is stored instead.") {
		t.Errorf("prompt does not end with the job-notes spec: %q", tail[max(0, len(tail)-60):])
	}
}

// TestFinishStoresJobNotes: a round that wrote job-notes.md in its working
// directory gets it stored under the job with the exact file name (pgq-28).
func TestFinishStoresJobNotes(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingestJob(t, s, "jn2")
	setRunning(t, s, "jn2")
	tree := t.TempDir()
	if err := os.WriteFile(filepath.Join(tree, jobrunner.JobNotesFileName),
		[]byte("- decided X because Y\n- gotcha: Z\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: s, MainlineDir: t.TempDir(), TreeRelease: func(string) error { return nil }}
	j, err := s.Get("jn2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.finish(j, nil, "round output", nil, 0, tree); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadFile("jn2", jobrunner.JobNotesFileName)
	if err != nil {
		t.Fatalf("job-notes.md not stored under the job: %v", err)
	}
	if !strings.Contains(string(got), "decided X because Y") {
		t.Errorf("stored note wrong: %q", got)
	}
}

// TestFinishJobNotesFallback: a round that wrote no notes stores its final
// result text instead (capped, marker on overflow — here it fits).
func TestFinishJobNotesFallback(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingestJob(t, s, "jn3")
	setRunning(t, s, "jn3")
	r := &Runner{Store: s, MainlineDir: t.TempDir(), TreeRelease: func(string) error { return nil }}
	j, err := s.Get("jn3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.finish(j, nil, "the round's final answer", nil, 0, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadFile("jn3", jobrunner.JobNotesFileName)
	if err != nil {
		t.Fatalf("fallback not stored under the job: %v", err)
	}
	if strings.TrimSpace(string(got)) != "the round's final answer" {
		t.Errorf("stored fallback wrong: %q", got)
	}
}
