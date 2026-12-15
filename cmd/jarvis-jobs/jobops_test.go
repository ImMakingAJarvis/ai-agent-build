package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobops"
)

// Card jmc-2: skip, requeue, stop, add, hold and release run through
// internal/jobops. These tests pin both halves of the card per subcommand:
// the call goes through jobops (a Caller{Role: RoleReader} write is
// refused and the store is left alone), and the output and exit behaviour
// of the CLI are unchanged (nil error = exit 0, error = die's exit 2,
// stdout byte-for-byte what it was before the wiring).

// withReaderCaller swaps the CLI's caller seam to a reader for the duration
// of the test.
func withReaderCaller(t *testing.T) {
	t.Helper()
	old := cliCaller
	cliCaller = func() jobops.Caller {
		return jobops.Caller{ID: "test-reader", Role: jobops.RoleReader}
	}
	t.Cleanup(func() { cliCaller = old })
}

// captureOut runs fn with os.Stdout redirected to a pipe and returns what
// it printed plus its error. The cmd functions print with fmt.Printf,
// which reads os.Stdout at call time.
func captureOut(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	out := make(chan string)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		out <- buf.String()
	}()
	fnErr := fn()
	_ = w.Close()
	os.Stdout = old
	return <-out, fnErr
}

// ingestReady puts a ready job into a fresh store.
func ingestReady(t *testing.T, dir, id string) *agentjob.Store {
	t.Helper()
	s, err := agentjob.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ingest(agentjob.Spec{ID: id, Title: "T " + id, Instructions: "i"}); err != nil {
		t.Fatal(err)
	}
	return s
}

// --- skip ---

func TestSkipGoesThroughJobops(t *testing.T) {
	s := ingestReady(t, t.TempDir(), "sk1")
	withReaderCaller(t)

	err := cmdSkip(s, []string{"sk1"})
	if !errors.Is(err, jobops.ErrForbidden) {
		t.Fatalf("cmdSkip with a reader = %v, want jobops.ErrForbidden", err)
	}
	j, gerr := s.Get("sk1")
	if gerr != nil {
		t.Fatal(gerr)
	}
	if j.Status != agentjob.Ready {
		t.Fatalf("status = %q, want ready — a refused write must not touch the store", j.Status)
	}
}

func TestSkipOutputUnchanged(t *testing.T) {
	s := ingestReady(t, t.TempDir(), "sk2")

	out, err := captureOut(t, func() error { return cmdSkip(s, []string{"sk2"}) })
	if err != nil {
		t.Fatalf("cmdSkip: %v", err)
	}
	if out != "" {
		t.Fatalf("stdout = %q, want empty — skip prints nothing on success", out)
	}
	j, _ := s.Get("sk2")
	if j.Status != agentjob.Skipped {
		t.Fatalf("status = %q, want skipped", j.Status)
	}
	if err := cmdSkip(s, []string{"sk2", "extra"}); err == nil {
		t.Fatal("cmdSkip accepted two args, want the usage error (exit 2)")
	}
	// A missing or malformed id is an error (die, exit 2) — jobops loads
	// the job before writing, where the old direct SetStatus would have
	// written a stray state file.
	if err := cmdSkip(s, []string{"no-such-job"}); err == nil {
		t.Fatal("cmdSkip on a missing job = nil, want an error")
	}
	if err := cmdSkip(s, []string{"../escape"}); err == nil {
		t.Fatal("cmdSkip on a malformed id = nil, want an error")
	}
}

// --- requeue ---

func TestRequeueGoesThroughJobops(t *testing.T) {
	s := ingestReady(t, t.TempDir(), "rq1")
	if err := s.SetDriver("rq1", "igpu"); err != nil {
		t.Fatal(err)
	}
	withReaderCaller(t)

	err := cmdRequeue(s, []string{"-driver", "sonnet", "rq1"})
	if !errors.Is(err, jobops.ErrForbidden) {
		t.Fatalf("cmdRequeue with a reader = %v, want jobops.ErrForbidden", err)
	}
	j, _ := s.Get("rq1")
	if j.Driver != "igpu" || j.Status != agentjob.Ready {
		t.Fatalf("after refusal: driver=%q status=%q, want igpu/ready — the store is untouched", j.Driver, j.Status)
	}
}

func TestRequeueOutputUnchanged(t *testing.T) {
	s := ingestReady(t, t.TempDir(), "rq2")
	if err := s.SetStatus("rq2", agentjob.State{Status: agentjob.Skipped}); err != nil {
		t.Fatal(err)
	}

	out, err := captureOut(t, func() error { return cmdRequeue(s, []string{"-driver", "local", "-priority", "7", "rq2"}) })
	if err != nil {
		t.Fatalf("cmdRequeue: %v", err)
	}
	if out != "" {
		t.Fatalf("stdout = %q, want empty — requeue prints nothing on success", out)
	}
	j, _ := s.Get("rq2")
	if j.Driver != "local" || j.Priority != 7 || j.Status != agentjob.Ready {
		t.Fatalf("after requeue: driver=%q prio=%d status=%q, want local/7/ready", j.Driver, j.Priority, j.Status)
	}
	// The bad-class and usage errors keep their exact text (exit 2 via die).
	if _, err := captureOut(t, func() error { return cmdRequeue(s, []string{"-class", "nope", "rq2"}) }); err == nil ||
		!strings.Contains(err.Error(), `bad class "nope"`) {
		t.Fatalf("bad class err = %v, want the unchanged refusal text", err)
	}
	if err := cmdRequeue(s, nil); err == nil || !strings.HasPrefix(err.Error(), "requeue [") {
		t.Fatalf("no-args err = %v, want the unchanged usage line", err)
	}
}

// --- stop ---

// shortStopWait lets a test reach stopJob's fallback park without waiting
// out the 20 s deadline.
func shortStopWait(t *testing.T) {
	t.Helper()
	oldGrace, oldPoll := stopParkGrace, stopPollInterval
	stopParkGrace, stopPollInterval = 150*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { stopParkGrace, stopPollInterval = oldGrace, oldPoll })
}

// runningLocalJob puts a running local job in a store whose signal dir is a
// temp JARVIS_CONF.
func runningLocalJob(t *testing.T, id string) *agentjob.Store {
	t.Helper()
	conf := t.TempDir()
	t.Setenv("JARVIS_CONF", conf)
	s := ingestReady(t, t.TempDir(), id)
	if err := s.SetStatus(id, agentjob.State{Status: agentjob.Running}); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStopGoesThroughJobops(t *testing.T) {
	s := runningLocalJob(t, "sp1")
	shortStopWait(t)
	withReaderCaller(t)

	out, err := captureOut(t, func() error { return stopJob(s, "sp1") })
	if !errors.Is(err, jobops.ErrForbidden) {
		t.Fatalf("stopJob with a reader = %v, want jobops.ErrForbidden", err)
	}
	if out != "" {
		t.Fatalf("stdout = %q, want empty — a refused stop prints nothing", out)
	}
	j, _ := s.Get("sp1")
	if j.Status != agentjob.Running {
		t.Fatalf("status = %q, want running — the refused park must not touch the store", j.Status)
	}
	// The stale stop-signal is cleared, as the fallback park always clears
	// it when the write fails.
	if _, err := os.Stat(filepath.Join(os.Getenv("JARVIS_CONF"), "stop-signal")); !os.IsNotExist(err) {
		t.Fatalf("stop-signal still on disk (stat err = %v), want removed", err)
	}
}

func TestStopOutputUnchanged(t *testing.T) {
	s := runningLocalJob(t, "sp2")
	shortStopWait(t)
	// The watcher's job, played by a goroutine: park the job shortly after
	// the signal is written, so the poll ends on the success line.
	go func() {
		time.Sleep(80 * time.Millisecond)
		_ = s.Stop("sp2")
	}()

	out, err := captureOut(t, func() error { return stopJob(s, "sp2") })
	if err != nil {
		t.Fatalf("stopJob: %v", err)
	}
	want := "stopped: sp2 — parked (re-queue with: jarvis-jobs requeue sp2)\n"
	if out != want {
		t.Fatalf("stdout = %q, want %q", out, want)
	}
	// A job that is not running keeps the old refusal (exit 2 via die):
	// an error out of the store read, nothing printed.
	if _, err := captureOut(t, func() error { return stopJob(s, "sp3") }); err == nil {
		t.Fatal("stopJob on a missing job = nil, want an error")
	}
}

// --- hold ---

func TestHoldGoesThroughJobops(t *testing.T) {
	s := ingestReady(t, t.TempDir(), "h1")
	withReaderCaller(t)

	err := cmdHold(s, []string{"-reason", "waiting on Nathan", "h1"})
	if !errors.Is(err, jobops.ErrForbidden) {
		t.Fatalf("cmdHold with a reader = %v, want jobops.ErrForbidden", err)
	}
	j, _ := s.Get("h1")
	if j.Status != agentjob.Ready || j.Held {
		t.Fatalf("after refusal: status=%q held=%v, want ready/false — the store is untouched", j.Status, j.Held)
	}
}

func TestHoldOutputUnchanged(t *testing.T) {
	s := ingestReady(t, t.TempDir(), "h2")

	out, err := captureOut(t, func() error { return cmdHold(s, []string{"h2"}) })
	if err != nil {
		t.Fatalf("cmdHold: %v", err)
	}
	if out != "held h2\n" {
		t.Fatalf("stdout = %q, want %q", out, "held h2\n")
	}
	j, _ := s.Get("h2")
	if j.Status != agentjob.Parked || !j.Held {
		t.Fatalf("status=%q held=%v, want parked/true", j.Status, j.Held)
	}
	if err := cmdRelease(s, []string{"h2"}); err != nil {
		t.Fatal(err)
	}
	// With a reason the reason rides along on the line.
	out, err = captureOut(t, func() error { return cmdHold(s, []string{"-reason", "dep swap", "h2"}) })
	if err != nil {
		t.Fatalf("cmdHold -reason: %v", err)
	}
	if out != "held h2: dep swap\n" {
		t.Fatalf("stdout = %q, want %q", out, "held h2: dep swap\n")
	}
	// Only a ready job can be held; the store's refusal is the CLI's error
	// (exit 2 via die).
	if _, err := captureOut(t, func() error { return cmdHold(s, []string{"no-such-job"}) }); err == nil {
		t.Fatal("cmdHold on a missing job = nil, want an error")
	}
	if err := cmdHold(s, nil); err == nil || !strings.HasPrefix(err.Error(), "hold <id>") {
		t.Fatalf("no-args err = %v, want the usage line", err)
	}
}

// --- release ---

func TestReleaseGoesThroughJobops(t *testing.T) {
	s := ingestReady(t, t.TempDir(), "r1")
	if err := s.Hold("r1", "because"); err != nil {
		t.Fatal(err)
	}
	withReaderCaller(t)

	err := cmdRelease(s, []string{"r1"})
	if !errors.Is(err, jobops.ErrForbidden) {
		t.Fatalf("cmdRelease with a reader = %v, want jobops.ErrForbidden", err)
	}
	j, _ := s.Get("r1")
	if j.Status != agentjob.Parked || !j.Held {
		t.Fatalf("after refusal: status=%q held=%v, want parked/true — the store is untouched", j.Status, j.Held)
	}
}

func TestReleaseOutputUnchanged(t *testing.T) {
	s := ingestReady(t, t.TempDir(), "r2")
	if err := s.Hold("r2", "because"); err != nil {
		t.Fatal(err)
	}

	out, err := captureOut(t, func() error { return cmdRelease(s, []string{"r2"}) })
	if err != nil {
		t.Fatalf("cmdRelease: %v", err)
	}
	if out != "released r2\n" {
		t.Fatalf("stdout = %q, want %q", out, "released r2\n")
	}
	j, _ := s.Get("r2")
	if j.Status != agentjob.Ready || j.Held {
		t.Fatalf("status=%q held=%v, want ready/false", j.Status, j.Held)
	}
	// A job that is not held keeps the store's refusal (exit 2 via die).
	if _, err := captureOut(t, func() error { return cmdRelease(s, []string{"r2"}) }); err == nil {
		t.Fatal("cmdRelease on a non-held job = nil, want an error")
	}
	if err := cmdRelease(s, nil); err == nil || !strings.HasPrefix(err.Error(), "release <id>") {
		t.Fatalf("no-args err = %v, want the usage line", err)
	}
}

// --- add ---

func TestAddGoesThroughJobops(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	withReaderCaller(t)

	err = cmdAdd(s, []string{"-id", "ad1", "-title", "T"}, strings.NewReader("body"))
	if !errors.Is(err, jobops.ErrForbidden) {
		t.Fatalf("cmdAdd with a reader = %v, want jobops.ErrForbidden", err)
	}
	if _, gerr := s.Get("ad1"); gerr == nil {
		t.Fatal("a refused add must not ingest the job")
	}
}

func TestAddOutputUnchanged(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	out, err := captureOut(t, func() error {
		return cmdAdd(s, []string{"-id", "ad2", "-title", "T"}, strings.NewReader("body"))
	})
	if err != nil {
		t.Fatalf("cmdAdd: %v", err)
	}
	if out != "ad2\n" {
		t.Fatalf("stdout = %q, want %q", out, "ad2\n")
	}
	// The CLI caller is recorded on the job (Spec.CreatedBy), so an
	// agent-role caller may change the job it created later.
	j, _ := s.Get("ad2")
	if want := "cli:" + os.Getenv("USER"); j.CreatedBy != want {
		t.Fatalf("CreatedBy = %q, want %q", j.CreatedBy, want)
	}
	// A duplicate id prints "exists", as the old !added branch did.
	out, err = captureOut(t, func() error {
		return cmdAdd(s, []string{"-id", "ad2", "-title", "T"}, strings.NewReader("body"))
	})
	if err != nil {
		t.Fatalf("duplicate cmdAdd: %v", err)
	}
	if out != "exists\n" {
		t.Fatalf("duplicate stdout = %q, want %q", out, "exists\n")
	}
}
