package agentjob

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRunTranscriptSidecar: a real round through the stub driver writes its
// raw stream to the transcript sidecar (<job>-<round>.jsonl.zst under
// $JARVIS_TRANSCRIPT_DIR) and hands the compressed path to
// Runner.SetTranscriptRef — the jobs.transcript_ref write (pgq-13 /
// runner-transcript-ref). The raw .jsonl is compressed away.
func TestRunTranscriptSidecar(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	dir := filepath.Join(t.TempDir(), "sidecars")
	t.Setenv("JARVIS_TRANSCRIPT_DIR", dir)
	s := newStore(t)
	ingest(t, s, Spec{ID: "ts1", Title: "TS", Instructions: "do"})
	r := runner(t, s, `echo '{"type":"result","result":"ok"}'`)

	var refs map[string]string
	r.SetTranscriptRef = func(jobID, ref string) {
		if refs == nil {
			refs = map[string]string{}
		}
		refs[jobID] = ref
	}

	j, err := r.Run(context.Background(), "ts1", "7", "local", "")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != Done {
		t.Fatalf("round status = %q, want done", j.Status)
	}
	want := filepath.Join(dir, "ts1-7.jsonl.zst")
	if refs["ts1"] != want {
		t.Errorf("SetTranscriptRef got %q, want %q", refs["ts1"], want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Errorf("compressed sidecar missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ts1-7.jsonl")); !os.IsNotExist(err) {
		t.Errorf("raw .jsonl still on disk (err = %v)", err)
	}
	// The round's own transcript.txt is untouched by the sidecar.
	if b, _ := os.ReadFile(filepath.Join(s.JobDir("ts1"), "transcript.txt")); !strings.Contains(string(b), "ok") {
		t.Errorf("transcript.txt = %q", b)
	}
}

// TestRunTranscriptFailureKeepsRound: a transcript directory that cannot be
// created is logged and skipped — the round still completes and
// SetTranscriptRef is never called (jobs.transcript_ref stays NULL).
func TestRunTranscriptFailureKeepsRound(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	blocker := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARVIS_TRANSCRIPT_DIR", filepath.Join(blocker, "sub"))
	s := newStore(t)
	ingest(t, s, Spec{ID: "ts2", Title: "TS", Instructions: "do"})
	r := runner(t, s, `echo ok`)
	called := false
	r.SetTranscriptRef = func(jobID, ref string) { called = true }

	j, err := r.Run(context.Background(), "ts2", "1", "local", "")
	if err != nil {
		t.Fatalf("a dead transcript dir must not fail the round: %v", err)
	}
	if j.Status != Done {
		t.Fatalf("round status = %q, want done", j.Status)
	}
	if called {
		t.Error("SetTranscriptRef called despite the failed sidecar")
	}
}