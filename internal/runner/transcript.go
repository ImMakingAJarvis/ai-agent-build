package runner

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/klauspost/compress/zstd"
)

// The transcript sidecar (plan runner-transcript-ref): every round's raw
// event stream (the stream-json bytes the agent writes) also lands in a
// JSONL file under a fixed directory, compressed with zstd at round end,
// and the compressed path goes into jobs.transcript_ref through the jobdb
// store. Transcripts are write-only: nothing reads them back to run a job.
//
// A transcript that cannot be written or compressed is logged and skipped —
// a job must never fail because its transcript could not be stored.

const (
	// DefaultTranscriptDir is where the per-round sidecars live. The
	// directory and the file name pattern (<job>-<round>.jsonl) are fixed.
	DefaultTranscriptDir = "/var/lib/jarvis/transcripts"
	// TranscriptDirEnv overrides DefaultTranscriptDir — tests point it at
	// a temp dir; production leaves it unset.
	TranscriptDirEnv = "JARVIS_TRANSCRIPT_DIR"
	// transcriptDirMode is the mode the directory is created with: the
	// streams can hold anything the round printed, so they stay owner-only.
	transcriptDirMode = 0o700
	// transcriptFileMode is the mode of the sidecar files.
	transcriptFileMode = 0o600
)

// TranscriptDir returns the transcript directory: $JARVIS_TRANSCRIPT_DIR
// when set, else DefaultTranscriptDir.
func TranscriptDir() string {
	if d := os.Getenv(TranscriptDirEnv); d != "" {
		return d
	}
	return DefaultTranscriptDir
}

// TranscriptName is the exact sidecar file name of a round: <job>-<round>.
func TranscriptName(jobID, round string) string {
	return fmt.Sprintf("%s-%s.jsonl", jobID, round)
}

// TranscriptJSONLPath returns the uncompressed sidecar path of a round.
func TranscriptJSONLPath(jobID, round string) string {
	return filepath.Join(TranscriptDir(), TranscriptName(jobID, round))
}

// TranscriptZSTPath returns the compressed sidecar path of a round.
func TranscriptZSTPath(jobID, round string) string {
	return TranscriptJSONLPath(jobID, round) + ".zst"
}

// Sidecar streams one round's raw events to <job>-<round>.jsonl and, at
// Finish, compresses the file to <job>-<round>.jsonl.zst and returns that
// path ("" when the sidecar failed at any step — the caller then leaves
// jobs.transcript_ref NULL).
//
// Sidecar is an io.Writer whose Write never returns an error: a failed
// write is logged once and swallowed, so a dead transcript directory can
// never break the runner's writer chain or fail the round.
type Sidecar struct {
	f     *os.File
	jsonl string
	zst   string
	logf  func(format string, args ...any)
	dead  bool // open failed, or a write failed: Writes are no-ops now
	// writeErrLogged keeps a broken sidecar to one log line per round.
	writeErrLogged bool
}

// StartSidecar begins the transcript sidecar of one round: it creates the
// directory (mode 0700) when missing and opens the JSONL file, truncating
// a stale sidecar of the same job-round. When the directory or the file
// cannot be set up, the returned Sidecar is still safe to use — every
// Write is a no-op and Finish returns "" (the failure was logged).
// logf may be nil (nothing is logged then).
func StartSidecar(jobID, round string, logf func(format string, args ...any)) *Sidecar {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	s := &Sidecar{
		jsonl: TranscriptJSONLPath(jobID, round),
		zst:   TranscriptZSTPath(jobID, round),
		logf:  logf,
	}
	if err := os.MkdirAll(TranscriptDir(), transcriptDirMode); err != nil {
		logf("transcript: create dir %s: %v", TranscriptDir(), err)
		s.dead = true
		return s
	}
	f, err := os.OpenFile(s.jsonl, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, transcriptFileMode)
	if err != nil {
		logf("transcript: open %s: %v", s.jsonl, err)
		s.dead = true
		return s
	}
	s.f = f
	return s
}

// Write implements io.Writer. It always reports len(p) and a nil error:
// stream bytes that do not reach the sidecar are logged (once) and dropped,
// never propagated into the round's output chain.
func (s *Sidecar) Write(p []byte) (int, error) {
	if s.dead || s.f == nil {
		return len(p), nil
	}
	if _, err := s.f.Write(p); err != nil {
		if !s.writeErrLogged {
			s.writeErrLogged = true
			s.logf("transcript: write %s: %v", s.jsonl, err)
		}
		s.dead = true
	}
	return len(p), nil
}

// Finish closes the JSONL file, compresses it to the .zst sidecar and
// removes the uncompressed file, returning the compressed path. It returns
// "" — after logging — when the sidecar was never opened or any step fails;
// a failed compression keeps the raw .jsonl on disk for a later look.
func (s *Sidecar) Finish() string {
	if s.f != nil {
		if err := s.f.Close(); err != nil {
			s.logf("transcript: close %s: %v", s.jsonl, err)
			s.f = nil
			return ""
		}
		s.f = nil
	}
	if s.dead {
		return ""
	}
	if err := compressFile(s.jsonl, s.zst); err != nil {
		s.logf("transcript: compress %s: %v", s.jsonl, err)
		return ""
	}
	if err := os.Remove(s.jsonl); err != nil {
		// The .zst is stored; a leftover raw file is untidy, not a failure.
		s.logf("transcript: remove %s: %v", s.jsonl, err)
	}
	return s.zst
}

// compressFile zstd-compresses src into dst (created/truncated, mode
// transcriptFileMode). Both files are closed on every path; a failed
// compression leaves a partial dst behind, which the next round of the same
// job (or a manual re-run) overwrites.
func compressFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, transcriptFileMode)
	if err != nil {
		return err
	}
	zw, err := zstd.NewWriter(out)
	if err != nil {
		out.Close()
		return err
	}
	if _, err := io.Copy(zw, in); err != nil {
		zw.Close()
		out.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}