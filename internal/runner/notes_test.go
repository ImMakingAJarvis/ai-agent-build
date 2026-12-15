package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// memStore is the FileStore the tests record writes into.
type memStore struct {
	writes map[string][]byte // jobID/name -> content
	err    error
}

func newMemStore() *memStore { return &memStore{writes: map[string][]byte{}} }

func (m *memStore) WriteFile(id, name string, data []byte) error {
	if m.err != nil {
		return m.err
	}
	m.writes[id+"/"+name] = data
	return nil
}

func lines(s string) int {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return 0
	}
	return len(strings.Split(s, "\n"))
}

func numbered(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		b.WriteString("line ")
		b.WriteString(strings.Repeat("x", i%7))
		b.WriteByte('\n')
	}
	return b.String()
}

// TestTruncateNotesAt40Lines: a 40-line note is kept whole (no marker); a
// 41-line note loses everything past line 40 and gains the marker line.
func TestTruncateNotesAt40Lines(t *testing.T) {
	exact := numbered(JobNotesMaxLines)
	got, truncated := TruncateLines(exact, JobNotesMaxLines)
	if truncated {
		t.Errorf("a %d-line note must not be truncated", JobNotesMaxLines)
	}
	if got != strings.TrimRight(exact, "\n") {
		t.Errorf("40-line note changed: %q", got)
	}

	over := numbered(JobNotesMaxLines + 1)
	got, truncated = TruncateLines(over, JobNotesMaxLines)
	if !truncated {
		t.Fatal("41-line note was not truncated")
	}
	if lines(got) != JobNotesMaxLines+1 {
		t.Errorf("truncated note has %d lines, want %d content + marker", lines(got), JobNotesMaxLines)
	}
	if !strings.Contains(got, TruncatedMarker) {
		t.Errorf("truncated note lacks the %q marker line: %q", TruncatedMarker, got)
	}
	// The first 40 lines survive verbatim, in order.
	head := strings.Join(strings.Split(got, "\n")[:JobNotesMaxLines], "\n")
	if head != strings.TrimRight(exact, "\n") {
		t.Errorf("first %d lines changed", JobNotesMaxLines)
	}
}

// TestTruncateNotes400Lines: a 400-line note truncates at 40 lines plus the
// marker — never an error, never a rejection.
func TestTruncateNotes400Lines(t *testing.T) {
	got, truncated := TruncateLines(numbered(400), JobNotesMaxLines)
	if !truncated {
		t.Fatal("400-line note was not truncated")
	}
	if lines(got) != JobNotesMaxLines+1 {
		t.Errorf("got %d lines, want %d", lines(got), JobNotesMaxLines+1)
	}
	if !strings.HasPrefix(got, "line x\nline xx\n") {
		t.Errorf("truncated note lost its head: %q", got[:40])
	}
	if !strings.HasSuffix(got, TruncatedMarker+"\n") {
		t.Errorf("truncated note does not end with the marker: %q", got)
	}
}

// writeNotes drops a job-notes.md into dir.
func writeNotes(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, JobNotesFileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func recorder(logs *[]string) func(string, ...any) {
	return func(format string, args ...any) {
		*logs = append(*logs, strings.TrimSpace(fmt.Sprintf(format, args...)))
	}
}

// TestSaveRoundNotesStored: a round that wrote job-notes.md gets it in the
// store under the job, under the exact file name.
func TestSaveRoundNotesStored(t *testing.T) {
	dir := t.TempDir()
	writeNotes(t, dir, "# notes\n- decided X because Y\n- gotcha: Z\n")
	st := newMemStore()
	var logs []string
	if err := SaveRoundNotes(st, "job1", dir, "result text", recorder(&logs)); err != nil {
		t.Fatal(err)
	}
	got, ok := st.writes["job1/"+JobNotesFileName]
	if !ok {
		t.Fatalf("note not stored under %s; writes: %v", JobNotesFileName, st.writes)
	}
	if !strings.Contains(string(got), "decided X because Y") {
		t.Errorf("stored content wrong: %q", got)
	}
	for _, l := range logs {
		if l == "job notes missing" {
			t.Error("notes were present but the missing log fired")
		}
	}
}

// TestSaveRoundNotesLongTruncated: a note over 40 lines is truncated at 40
// with the marker line, the truncation is logged, and the round still
// succeeds (no error, no rejection).
func TestSaveRoundNotesLongTruncated(t *testing.T) {
	dir := t.TempDir()
	writeNotes(t, dir, numbered(400))
	st := newMemStore()
	var logs []string
	if err := SaveRoundNotes(st, "job2", dir, "result text", recorder(&logs)); err != nil {
		t.Fatalf("a long note must never fail the round: %v", err)
	}
	got := string(st.writes["job2/"+JobNotesFileName])
	if lines(got) != JobNotesMaxLines+1 || !strings.Contains(got, TruncatedMarker) {
		t.Errorf("stored note not truncated at %d lines + marker: %d lines", JobNotesMaxLines, lines(got))
	}
	found := false
	for _, l := range logs {
		if strings.Contains(l, "truncated") {
			found = true
		}
	}
	if !found {
		t.Errorf("truncation not logged: %v", logs)
	}
}

// TestSaveRoundNotesFallback: a round that wrote no notes stores its final
// result text instead (capped at 200 lines) and logs "job notes missing".
func TestSaveRoundNotesFallback(t *testing.T) {
	dir := t.TempDir() // no job-notes.md
	st := newMemStore()
	var logs []string
	if err := SaveRoundNotes(st, "job3", dir, numbered(50), recorder(&logs)); err != nil {
		t.Fatal(err)
	}
	got, ok := st.writes["job3/"+JobNotesFileName]
	if !ok {
		t.Fatalf("fallback not stored; writes: %v", st.writes)
	}
	if lines(string(got)) != 50 || strings.Contains(string(got), TruncatedMarker) {
		t.Errorf("fallback text altered: %d lines", lines(string(got)))
	}
	missing := false
	for _, l := range logs {
		if l == "job notes missing" {
			missing = true
		}
	}
	if !missing {
		t.Errorf("\"job notes missing\" not logged: %v", logs)
	}
}

// TestSaveRoundNotesFallbackCapped: a 400-line result text falls back capped
// at 200 lines with the marker — truncation, not an error.
func TestSaveRoundNotesFallbackCapped(t *testing.T) {
	dir := t.TempDir()
	st := newMemStore()
	var logs []string
	if err := SaveRoundNotes(st, "job4", dir, numbered(400), recorder(&logs)); err != nil {
		t.Fatalf("capped fallback must not fail: %v", err)
	}
	got := string(st.writes["job4/"+JobNotesFileName])
	if lines(got) != ResultFallbackMaxLines+1 || !strings.Contains(got, TruncatedMarker) {
		t.Errorf("fallback not capped at %d lines + marker: %d lines", ResultFallbackMaxLines, lines(got))
	}
}

// TestSaveRoundNotesEmptyIsMissing: a whitespace-only job-notes.md counts as
// no notes — the result-text fallback applies.
func TestSaveRoundNotesEmptyIsMissing(t *testing.T) {
	dir := t.TempDir()
	writeNotes(t, dir, "   \n\n")
	st := newMemStore()
	var logs []string
	if err := SaveRoundNotes(st, "job5", dir, "the result", recorder(&logs)); err != nil {
		t.Fatal(err)
	}
	if string(st.writes["job5/"+JobNotesFileName]) != "the result" {
		t.Errorf("empty note did not fall back to the result text: %q", st.writes["job5/"+JobNotesFileName])
	}
}

// TestJobNotesSpecWording: the closing-instructions spec names the file,
// the cap and the four required topics, so a small model can follow it.
func TestJobNotesSpecWording(t *testing.T) {
	for _, w := range []string{
		"job-notes.md",
		"at most 40 lines",
		"decisions made and why",
		"discoveries a future round needs",
		"gotchas",
		"what is left",
		"code comments",
		"commit and PR",
	} {
		if !strings.Contains(JobNotesSpec, w) {
			t.Errorf("JobNotesSpec lacks %q", w)
		}
	}
}
