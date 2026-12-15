// Package runner holds the round-end behaviours the job runner
// (internal/agentjob) calls: the job-notes specification appended to every
// round's closing instructions, and the storage of the round's notes under
// the job (plan pgq-28, card runner-job-notes).
//
// The package deliberately depends on nothing but the standard library:
// the store it writes through is an interface (FileStore) that the current
// file store (*agentjob.Store.WriteFile) satisfies today and the Postgres
// job_files store (pgq-6/pgq-9/pgq-13) will satisfy later.
package runner

import (
	"os"
	"path/filepath"
	"strings"
)

// JobNotesFileName is the exact file name a round writes its notes to, in
// its own working directory, and the exact name the runner stores them
// under in the job's files.
const JobNotesFileName = "job-notes.md"

const (
	// JobNotesMaxLines is the cap on the note itself: a longer note is
	// truncated at this many lines with a marker appended, never rejected.
	JobNotesMaxLines = 40
	// ResultFallbackMaxLines is the cap on the fallback content (the
	// round's final result text) when the round wrote no notes.
	ResultFallbackMaxLines = 200
)

// TruncatedMarker is the appended line that marks a truncated note or
// result text. The line contains the marker; nothing else is added.
const TruncatedMarker = "…(truncated)"

// JobNotesSpec is the job-notes specification the runner appends to every
// round's closing instructions (Runner.Prompt in internal/agentjob). It is
// worded for a small local model: one file, an exact name, a hard line cap,
// and four required topics.
const JobNotesSpec = `Before you finish this round, write a file named exactly ` + "`job-notes.md`" + ` (in the worktree root) of at most 40 lines. It covers: (1) decisions made and why, (2) discoveries a future round needs, (3) gotchas, (4) what is left. Code-level facts belong in code comments, and the change itself belongs in the commit and PR — not in the note. "Nothing worth keeping" is a valid note: if you truly wrote nothing, leave the file out and the round's final result text is stored instead.`

// FileStore is the job-file store the runner writes notes through.
// *agentjob.Store satisfies it (WriteFile stores a named artifact under
// the job); the Postgres job_files store (pgq-9) will too.
type FileStore interface {
	WriteFile(id, name string, data []byte) error
}

// TruncateLines caps text at maxLines lines. Text within the cap is
// returned unchanged (truncated == false). Longer text is cut at maxLines
// and one marker line (TruncatedMarker) is appended, so the returned text
// has maxLines content lines plus the marker. The trailing newline of the
// input is not counted as a line.
func TruncateLines(text string, maxLines int) (string, bool) {
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return "", false
	}
	lines := strings.Split(text, "\n")
	if len(lines) <= maxLines {
		return text, false
	}
	return strings.Join(lines[:maxLines], "\n") + "\n" + TruncatedMarker + "\n", true
}

// SaveRoundNotes stores the round's notes under the job with the file name
// JobNotesFileName:
//
//   - the round wrote <dir>/job-notes.md (non-empty): store it, truncated
//     at JobNotesMaxLines lines with a marker (and a log line) when longer;
//   - the round wrote no notes: log "job notes missing" and store the
//     round's final result text instead, truncated at
//     ResultFallbackMaxLines lines with a marker when longer.
//
// A long note is never a rejection and never fails the round; the only
// error returned is a store write failure, which the caller logs and moves
// on from. logf may be nil (nothing is logged then).
func SaveRoundNotes(store FileStore, jobID, dir, resultText string, logf func(format string, args ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	data := readNotes(dir)
	maxLines := JobNotesMaxLines
	if data == "" {
		logf("job notes missing")
		data = resultText
		maxLines = ResultFallbackMaxLines
	}
	stored, truncated := TruncateLines(data, maxLines)
	if truncated {
		logf("job notes truncated at %d lines", maxLines)
	}
	if store == nil {
		return nil // nothing to store through; the logs above still happened
	}
	return store.WriteFile(jobID, JobNotesFileName, []byte(stored))
}

// readNotes returns the round's job-notes.md content from dir, or "" when
// the file is missing, unreadable, or holds nothing but whitespace (a note
// that says nothing is a missing note: the result-text fallback applies).
func readNotes(dir string) string {
	if dir == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(dir, JobNotesFileName))
	if err != nil {
		return ""
	}
	if strings.TrimSpace(string(b)) == "" {
		return ""
	}
	return string(b)
}
