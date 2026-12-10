package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/perm"
)

func permGuard(dir string) *perm.Guard { return &perm.Guard{WorkDir: dir} }

func runDownload(t *testing.T, d Download, args map[string]any) ops.Result {
	t.Helper()
	b, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return d.Run(context.Background(), ops.Call{Args: b}, func() {})
}

// serveBody serves body with an explicit Content-Length. When honorRange
// is set a "bytes=<n>-" Range header is answered with a 206 of the rest
// of the body; otherwise every request gets a 200 with the whole body
// (the range is ignored).
func serveBody(body []byte, honorRange bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := int64(0)
		if honorRange {
			if rng := r.Header.Get("Range"); strings.HasPrefix(rng, "bytes=") {
				end := strings.TrimPrefix(rng, "bytes=")
				if i := strings.IndexByte(end, '-'); i > 0 {
					start, _ = strconv.ParseInt(end[:i], 10, 64)
				}
			}
		}
		rest := body[start:]
		w.Header().Set("Content-Length", strconv.Itoa(len(rest)))
		if start > 0 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(body)-1, len(body)))
			w.WriteHeader(http.StatusPartialContent)
		}
		w.Write(rest)
	}))
}

func TestDownloadLandsExactBytes(t *testing.T) {
	body := bytes.Repeat([]byte("0123456789abcdef"), 1024) // 16 KiB
	srv := serveBody(body, true)
	defer srv.Close()
	dir := t.TempDir()
	res := runDownload(t, Download{Guard: permGuard(dir)}, map[string]any{"url": srv.URL, "path": "sub/file.bin"})
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q)", res.Status, res.Error)
	}
	if !strings.Contains(res.Output, "size verified") {
		t.Errorf("output %q, want size verified", res.Output)
	}
	got, err := os.ReadFile(filepath.Join(dir, "sub/file.bin"))
	if err != nil {
		t.Fatalf("final file: %v", err)
	}
	if !bytes.Equal(got, body) {
		t.Errorf("file is %d bytes, want the exact %d", len(got), len(body))
	}
	if _, err := os.Stat(filepath.Join(dir, "sub/file.bin.part")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("leftover .part file")
	}
}

func TestDownloadSHA256(t *testing.T) {
	body := []byte("verify me")
	sum := sha256.Sum256(body)
	hexSum := hex.EncodeToString(sum[:])
	srv := serveBody(body, true)
	defer srv.Close()
	dir := t.TempDir()
	d := Download{Guard: permGuard(dir)}

	// A matching digest passes; it is given uppercase to prove the
	// comparison is case-insensitive.
	res := runDownload(t, d, map[string]any{"url": srv.URL, "path": "ok.bin", "sha256": strings.ToUpper(hexSum)})
	if res.Status != agentjob.OpDone || !strings.Contains(res.Output, "sha256 verified") {
		t.Fatalf("status %q output %q (err %q)", res.Status, res.Output, res.Error)
	}

	// A wrong digest fails naming both digests and keeps the .part.
	wrong := strings.Repeat("0", len(hexSum))
	res = runDownload(t, d, map[string]any{"url": srv.URL, "path": "bad.bin", "sha256": wrong})
	if res.Status != agentjob.OpFailed {
		t.Fatalf("status %q (err %q)", res.Status, res.Error)
	}
	if !strings.Contains(res.Error, hexSum) || !strings.Contains(res.Error, wrong) {
		t.Errorf("error %q, want both digests named", res.Error)
	}
	if _, err := os.Stat(filepath.Join(dir, "bad.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no final file after a sha256 mismatch")
	}
	if _, err := os.Stat(filepath.Join(dir, "bad.bin.part")); err != nil {
		t.Errorf("the .part must be kept after a sha256 mismatch: %v", err)
	}
}

func TestDownloadResumesFromPartial(t *testing.T) {
	body := []byte("0123456789abcdef")
	const half = 8
	srv := serveBody(body, true) // 206 to a Range, 200 without one
	defer srv.Close()
	dir := t.TempDir()
	part := filepath.Join(dir, "f.bin.part")
	if err := os.WriteFile(part, body[:half], 0o644); err != nil {
		t.Fatal(err)
	}
	res := runDownload(t, Download{Guard: permGuard(dir)}, map[string]any{"url": srv.URL, "path": "f.bin"})
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q)", res.Status, res.Error)
	}
	got, err := os.ReadFile(filepath.Join(dir, "f.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Errorf("file %q, want the whole body %q", got, body)
	}
	if _, err := os.Stat(part); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("leftover .part file")
	}
}

func TestDownload200TruncatesPartial(t *testing.T) {
	body := []byte("the complete new body")
	srv := serveBody(body, false) // always 200, the Range is ignored
	defer srv.Close()
	dir := t.TempDir()
	part := filepath.Join(dir, "f.bin.part")
	stale := []byte("stale partial garbage that is longer than the real body")
	if err := os.WriteFile(part, stale, 0o644); err != nil {
		t.Fatal(err)
	}
	res := runDownload(t, Download{Guard: permGuard(dir)}, map[string]any{"url": srv.URL, "path": "f.bin"})
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q)", res.Status, res.Error)
	}
	got, err := os.ReadFile(filepath.Join(dir, "f.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Errorf("file %q, want %q (the pre-seeded partial must be truncated)", got, body)
	}
}

func TestDownloadLowFreeDisk(t *testing.T) {
	body := make([]byte, 1000)
	srv := serveBody(body, true)
	defer srv.Close()
	dir := t.TempDir()
	d := Download{Guard: permGuard(dir), FreeDisk: func(string) (uint64, error) { return 10, nil }}
	res := runDownload(t, d, map[string]any{"url": srv.URL, "path": "big.bin"})
	if res.Status != agentjob.OpFailed {
		t.Fatalf("status %q (err %q)", res.Status, res.Error)
	}
	if !strings.Contains(res.Error, "not enough free disk") ||
		!strings.Contains(res.Error, "need 1000") || !strings.Contains(res.Error, "have 10") {
		t.Errorf("error %q, want need 1000, have 10", res.Error)
	}
	if _, err := os.Stat(filepath.Join(dir, "big.bin.part")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no .part may be created when the disk is short")
	}
}

func TestDownloadStreamStallRetriesByResuming(t *testing.T) {
	body := []byte("abcdefghijklmnopqrstuvwxyz") // 26 bytes
	const half = 13
	var mu sync.Mutex
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		first := calls == 1
		mu.Unlock()
		if first {
			// Send half the body, then block until the attempt is
			// cancelled by the stream stall.
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.Write(body[:half])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		if rng := r.Header.Get("Range"); rng != fmt.Sprintf("bytes=%d-", half) {
			t.Errorf("retry request Range = %q, want bytes=%d-", rng, half)
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)-half))
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", half, len(body)-1, len(body)))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(body[half:])
	}))
	defer srv.Close()
	dir := t.TempDir()
	d := Download{Guard: permGuard(dir), StreamStall: 50 * time.Millisecond}
	res := runDownload(t, d, map[string]any{"url": srv.URL, "path": "f.bin"})
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q)", res.Status, res.Error)
	}
	got, err := os.ReadFile(filepath.Join(dir, "f.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Errorf("file %q, want the whole body %q", got, body)
	}
	if !strings.Contains(res.Output, "(2 attempts)") {
		t.Errorf("output %q, want the attempt count", res.Output)
	}
}

func TestDownloadCancelledContext(t *testing.T) {
	body := make([]byte, 1<<16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.Write(body[:1024])
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	b, _ := json.Marshal(map[string]any{"url": srv.URL, "path": "big.bin"})
	res := Download{Guard: permGuard(dir), StreamStall: time.Minute}.Run(ctx, ops.Call{Args: b}, func() {})
	if res.Status == agentjob.OpDone {
		t.Fatalf("a cancelled op must not be done (output %q)", res.Output)
	}
	if _, err := os.Stat(filepath.Join(dir, "big.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no final file after a cancel")
	}
}

func TestDownloadRejectsNonHTTP(t *testing.T) {
	res := runDownload(t, Download{Guard: permGuard(t.TempDir())},
		map[string]any{"url": "file:///etc/passwd", "path": "x"})
	if res.Status != agentjob.OpFailed || !strings.Contains(res.Error, "http(s)") {
		t.Fatalf("status %q err %q", res.Status, res.Error)
	}
}
