// Download is the download tool (ELR-1, M8.5 design, card m8-5b): a
// Class Long, Resumable tool that writes an http(s) URL's body to a
// file in the work dir. It streams to a partial file <path>.part next
// to the target, so a stalled stream or a daemon restart resumes from
// the partial's size with a Range request; it reports progress (at
// most one tick per second), checks the free disk before writing, and
// verifies the finished file (sha256 when given, else the server's
// Content-Length).
//
// Class Long means no duration deadline (card M8.5a's stall rule
// governs the op instead), so the Client carries no timeout of its own
// — the op's context and the StreamStall bound the download. A stream
// that makes no byte for StreamStall cancels the attempt, which is
// retried by resuming; up to downloadAttempts attempts.
package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/perm"
)

const (
	downloadChunk        = 256 << 10 // 256 KiB stream chunk
	downloadAttempts     = 3         // max attempts per download
	defaultStreamStall   = 60 * time.Second
)

// Download downloads an http(s) URL to a file. A nil Client is a plain
// *http.Client with no timeout (Class Long: the context and the stream
// stall bound it, never a duration); a nil FreeDisk is syscall.Statfs
// (Bavail * Bsize) on the target's directory; a zero StreamStall is
// 60 seconds.
type Download struct {
	Guard *perm.Guard
	// Client performs the GETs; nil is a plain &http.Client{}.
	Client *http.Client
	// FreeDisk reports the free bytes under dir; nil is Statfs.
	FreeDisk func(dir string) (uint64, error)
	// StreamStall is how long the body may go without a byte before the
	// attempt is cancelled and retried by resuming; zero is 60 s.
	StreamStall time.Duration
}

// DownloadTool returns the download tool confined by guard.
func DownloadTool(guard *perm.Guard) ops.Tool {
	return Download{Guard: guard}
}

func (Download) Spec() ops.Spec {
	return ops.Spec{
		Name:        "download",
		Description: "Download an http(s) URL to a file: resumes with range requests, reports progress, verifies sha256 or size",
		Schema: schema(map[string]any{
			"url":    map[string]any{"type": "string", "description": "http or https URL"},
			"path":   map[string]any{"type": "string", "description": "destination file path, relative to the work dir"},
			"sha256": map[string]any{"type": "string", "description": "expected sha256 hex digest of the file (optional)"},
		}, "url", "path"),
		Class:     ops.Long,
		Resumable: true,
	}
}

func (t Download) Run(ctx context.Context, c ops.Call, progress func()) ops.Result {
	var a struct {
		URL    string `json:"url"`
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal(c.Args, &a); err != nil {
		return fail(fmt.Errorf("download args: %w", err))
	}
	if !strings.HasPrefix(a.URL, "http://") && !strings.HasPrefix(a.URL, "https://") {
		return fail(errors.New("download needs an http(s) url"))
	}
	if a.Path == "" {
		return fail(errors.New("download needs a path"))
	}
	abs, reason, blocked := t.Guard.CheckPath(a.Path)
	if blocked {
		return blockedResult(reason)
	}
	client := t.Client
	if client == nil {
		client = &http.Client{} // Class Long: no client-level timeout
	}
	free := t.FreeDisk
	if free == nil {
		free = freeDisk
	}
	stall := t.StreamStall
	if stall <= 0 {
		stall = defaultStreamStall
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return fail(err)
	}
	part := abs + ".part"

	var lastErr error
	for attempt := 1; attempt <= downloadAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return fail(err) // the op was cancelled: stop at once
		}
		start, err := fileSize(part)
		if err != nil {
			return fail(err)
		}
		expected, term, err := t.attempt(ctx, client, free, stall, a.URL, part, start, progress)
		if term.Status != "" {
			return term // a bad status line or a short disk: no retry helps
		}
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return fail(ctx.Err()) // the op was cancelled: stop at once
			}
			continue // stalled or network error: retry from the partial's new size
		}
		// The stream completed: verify, then move the partial over the
		// target. A verification failure keeps the .part in place.
		n, err := fileSize(part)
		if err != nil {
			return fail(err)
		}
		switch {
		case a.SHA256 != "":
			sum, herr := sha256File(part)
			if herr != nil {
				return fail(herr)
			}
			if !strings.EqualFold(sum, a.SHA256) {
				return ops.Result{Status: agentjob.OpFailed,
					Error: fmt.Sprintf("sha256 mismatch: got %s, want %s", sum, a.SHA256)}
			}
			if err := os.Rename(part, abs); err != nil {
				return fail(err)
			}
			return done(fmt.Sprintf("downloaded %s: %d bytes, sha256 verified%s", a.Path, n, attemptNote(attempt)))
		case expected > 0:
			if n != expected {
				return ops.Result{Status: agentjob.OpFailed,
					Error: fmt.Sprintf("size mismatch: got %d bytes, want %d", n, expected)}
			}
			if err := os.Rename(part, abs); err != nil {
				return fail(err)
			}
			return done(fmt.Sprintf("downloaded %s: %d bytes, size verified%s", a.Path, n, attemptNote(attempt)))
		default: // no sha256 asked and no Content-Length: nothing to verify
			if err := os.Rename(part, abs); err != nil {
				return fail(err)
			}
			return done(fmt.Sprintf("downloaded %s: %d bytes%s", a.Path, n, attemptNote(attempt)))
		}
	}
	return fail(fmt.Errorf("download failed after %d attempts: %w", downloadAttempts, lastErr))
}

// attempt runs one pass: a GET (resuming with a Range header from start
// when start > 0) streamed to the partial file in 256 KiB chunks, with
// progress() at most once per second. A 206 appends to the partial; a
// 200 means the server ignored the range, so the partial is truncated
// and started over. expected is the size the partial must have once the
// stream completes (start + the body for a 206, the body for a 200), or
// -1 when the server gave no Content-Length. A non-zero term is a
// terminal result (any other status line, or a short disk — no retry
// helps); a non-nil err (a stream stall or a network error) leaves the
// partial in place so the caller can retry from its new size.
func (t Download) attempt(ctx context.Context, client *http.Client, free func(string) (uint64, error), stall time.Duration, url, part string, start int64, progress func()) (expected int64, term ops.Result, err error) {
	attemptCtx, cancelAttempt := context.WithCancel(ctx)
	defer cancelAttempt()

	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, url, nil)
	if err != nil {
		return 0, ops.Result{}, err
	}
	if start > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", start))
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, ops.Result{}, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent:
	default:
		return 0, ops.Result{Status: agentjob.OpFailed, Error: "download: " + resp.Status}, nil
	}
	if resp.ContentLength > 0 {
		// Free-disk check before any byte is written: for a 206 the
		// Content-Length is the remaining bytes.
		avail, ferr := free(filepath.Dir(part))
		if ferr != nil {
			return 0, ops.Result{Status: agentjob.OpFailed, Error: ferr.Error()}, nil
		}
		if avail < uint64(resp.ContentLength) {
			return 0, ops.Result{Status: agentjob.OpFailed,
				Error: fmt.Sprintf("not enough free disk: need %d, have %d", resp.ContentLength, avail)}, nil
		}
	}
	flags := os.O_CREATE | os.O_WRONLY
	if resp.StatusCode == http.StatusPartialContent {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC // the server ignored the range: start over
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return 0, ops.Result{}, err
	}
	defer f.Close()

	// No byte for the full stall cancels this attempt: the watchdog
	// watches the timer, and the reset idiom (Stop, drain, Reset) keeps
	// a tick that fires just before a byte arrives from cancelling
	// after the byte.
	timer := time.NewTimer(stall)
	stopped := make(chan struct{})
	defer close(stopped)
	defer timer.Stop()
	go func() {
		select {
		case <-timer.C:
			cancelAttempt()
		case <-stopped:
		}
	}()
	tickStall := func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(stall)
	}

	buf := make([]byte, downloadChunk)
	var lastTick time.Time
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return 0, ops.Result{}, werr
			}
			tickStall()
			if time.Since(lastTick) >= time.Second { // progress at most once per second
				progress()
				lastTick = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return 0, ops.Result{}, rerr
		}
	}

	expected = -1
	if resp.ContentLength >= 0 {
		if resp.StatusCode == http.StatusPartialContent {
			expected = start + resp.ContentLength
		} else {
			expected = resp.ContentLength
		}
	}
	return expected, ops.Result{}, nil
}

// freeDisk reports the free bytes under dir as Bavail * Bsize.
func freeDisk(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}

// fileSize reports p's size, 0 when p does not exist yet.
func fileSize(p string) (int64, error) {
	st, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

// sha256File hashes p and returns the lowercase hex digest.
func sha256File(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// attemptNote appends the attempt count to a success line when more than
// one attempt was needed.
func attemptNote(attempt int) string {
	if attempt > 1 {
		return fmt.Sprintf(" (%d attempts)", attempt)
	}
	return ""
}
