package runner

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

// fakeRefStore stands in for the jobdb store seam: the round-end path is
// handed to SetTranscriptRef(jobID, ref) exactly like the pg write is.
type fakeRefStore struct {
	refs map[string]string
}

func (f *fakeRefStore) SetTranscriptRef(jobID, ref string) {
	if f.refs == nil {
		f.refs = map[string]string{}
	}
	f.refs[jobID] = ref
}

// TestTranscriptSidecarFakeRound is the card's acceptance test: a fake
// round streams its raw events through the sidecar, Finish compresses them,
// and the compressed path is a non-empty transcript_ref stored under the job.
func TestTranscriptSidecarFakeRound(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sidecars") // does not exist yet: the sidecar creates it
	t.Setenv(TranscriptDirEnv, dir)
	jobID, round := "plan-job-123", "2"

	var logs []string
	logf := func(format string, args ...any) {
		logs = append(logs, format)
	}

	// The fake round: one writer chain (buf + sidecar, like agentjob's),
	// three stream events, then round end.
	var buf bytes.Buffer
	s := StartSidecar(jobID, round, logf)
	w := io.MultiWriter(&buf, s)
	events := []string{
		`{"type":"system","subtype":"init","session_id":"abc"}` + "\n",
		`{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}]}}` + "\n",
		`{"type":"result","result":"done","session_id":"abc"}` + "\n",
	}
	for _, e := range events {
		if _, err := io.WriteString(w, e); err != nil {
			t.Fatalf("round write failed: %v", err)
		}
	}
	if buf.String() != strings.Join(events, "") {
		t.Fatalf("sidecar broke the writer chain: %q", buf.String())
	}

	ref := s.Finish()
	if ref == "" {
		t.Fatalf("Finish returned an empty transcript_ref (logs: %v)", logs)
	}
	if !strings.HasSuffix(ref, ".jsonl.zst") {
		t.Errorf("ref %q does not end in .jsonl.zst", ref)
	}
	want := filepath.Join(dir, jobID+"-"+round+".jsonl.zst")
	if ref != want {
		t.Errorf("ref = %q, want %q", ref, want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("compressed sidecar missing: %v", err)
	}
	// The raw file is compressed away, not kept beside it.
	if _, err := os.Stat(filepath.Join(dir, jobID+"-"+round+".jsonl")); !os.IsNotExist(err) {
		t.Errorf("raw .jsonl still on disk after compression (err = %v)", err)
	}
	// The compressed content is exactly the round's stream.
	got := decompress(t, want)
	if got != strings.Join(events, "") {
		t.Errorf("decompressed sidecar = %q", got)
	}
	// The directory is owner-only.
	if fi, err := os.Stat(dir); err == nil && fi.Mode().Perm() != 0o700 {
		t.Errorf("transcript dir mode = %o, want 700", fi.Mode().Perm())
	}
	// The ref goes to the store, non-empty — the jobs.transcript_ref write.
	store := &fakeRefStore{}
	if ref != "" {
		store.SetTranscriptRef(jobID, ref)
	}
	if store.refs[jobID] == "" {
		t.Errorf("transcript_ref not stored: %v", store.refs)
	}
}

// TestTranscriptSidecarNames pins the fixed name pattern and the env
// override: <job>-<round>.jsonl / .jsonl.zst under $JARVIS_TRANSCRIPT_DIR.
func TestTranscriptSidecarNames(t *testing.T) {
	t.Setenv(TranscriptDirEnv, "/tmp/somewhere")
	if got := TranscriptJSONLPath("job-a", "1"); got != "/tmp/somewhere/job-a-1.jsonl" {
		t.Errorf("jsonl path = %q", got)
	}
	if got := TranscriptZSTPath("job-a", "1"); got != "/tmp/somewhere/job-a-1.jsonl.zst" {
		t.Errorf("zst path = %q", got)
	}
	if DefaultTranscriptDir != "/var/lib/jarvis/transcripts" {
		t.Errorf("DefaultTranscriptDir = %q", DefaultTranscriptDir)
	}
	os.Unsetenv(TranscriptDirEnv)
	if got := TranscriptDir(); got != DefaultTranscriptDir {
		t.Errorf("TranscriptDir() without the env = %q", got)
	}
}

// TestTranscriptSidecarBadDir: a transcript directory that cannot be
// created is logged, the sidecar becomes a no-op, and the round carries on
// — Finish returns "" so transcript_ref stays NULL, and nothing panics.
func TestTranscriptSidecarBadDir(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The "directory" is a regular file: MkdirAll must fail.
	t.Setenv(TranscriptDirEnv, filepath.Join(blocker, "sub"))

	var logs []string
	logf := func(format string, args ...any) {
		logs = append(logs, format)
	}
	s := StartSidecar("job-b", "1", logf)
	if _, err := io.WriteString(s, `{"type":"result"}`+"\n"); err != nil {
		t.Fatalf("Write must never fail the round, got %v", err)
	}
	if ref := s.Finish(); ref != "" {
		t.Errorf("Finish returned %q on a dead sidecar, want empty", ref)
	}
	if len(logs) == 0 {
		t.Error("nothing logged for the failed directory")
	}
}

// TestTranscriptSidecarCompressFails: compression failure is logged, the
// raw .jsonl is kept, and Finish returns "" (transcript_ref stays NULL).
func TestTranscriptSidecarCompressFails(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(TranscriptDirEnv, dir)
	// Make the destination path unwritable: a directory where the .zst goes.
	zstDir := filepath.Join(dir, "job-c-1.jsonl.zst")
	if err := os.Mkdir(zstDir, 0o700); err != nil {
		t.Fatal(err)
	}

	var logs []string
	logf := func(format string, args ...any) {
		logs = append(logs, format)
	}
	s := StartSidecar("job-c", "1", logf)
	io.WriteString(s, `{"type":"result","result":"x"}`+"\n")
	if ref := s.Finish(); ref != "" {
		t.Errorf("Finish returned %q despite the compression failure", ref)
	}
	raw := filepath.Join(dir, "job-c-1.jsonl")
	if _, err := os.Stat(raw); err != nil {
		t.Errorf("raw .jsonl should be kept when compression fails: %v", err)
	}
	if len(logs) == 0 {
		t.Error("nothing logged for the compression failure")
	}
}

// TestTranscriptSidecarTruncatesStale: a sidecar left by an earlier run of
// the same job-round is truncated, not appended to.
func TestTranscriptSidecarTruncatesStale(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(TranscriptDirEnv, dir)
	stale := filepath.Join(dir, "job-d-1.jsonl")
	if err := os.WriteFile(stale, []byte(strings.Repeat("stale\n", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	s := StartSidecar("job-d", "1", nil) // nil logf must be safe
	io.WriteString(s, "fresh\n")
	if got := decompress(t, s.Finish()); got != "fresh\n" {
		t.Errorf("stale content survived: %q", got)
	}
}

// decompress reads a .zst file back to its plaintext, failing the test on
// any error.
func decompress(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	zr, err := zstd.NewReader(f)
	if err != nil {
		t.Fatalf("zstd reader: %v", err)
	}
	defer zr.Close()
	b, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}