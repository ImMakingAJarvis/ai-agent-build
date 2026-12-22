package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/lock"
)

func seedWithDriver(t *testing.T, s *agentjob.Store, id, driver string, priority int) {
	t.Helper()
	args := []string{"-id", id, "-title", "T " + id, "-priority", strconv.Itoa(priority)}
	if driver != "" {
		args = append(args, "-driver", driver)
	}
	if err := cmdAdd(s, args, strings.NewReader("do it")); err != nil {
		t.Fatal(err)
	}
}

// TestNextRunnableSkipsDownEngines: a local job ahead of an igpu job is
// skipped (left ready) while the brain is down, so the worker idles through
// a swap window instead of burning the local round.
func TestNextRunnableSkipsDownEngines(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seedWithDriver(t, s, "localjob", "local", 10)
	seedWithDriver(t, s, "igpujob", "igpu", 1)

	brain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(brain.Close)
	igpu := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(igpu.Close)
	t.Setenv("JARVIS_BRAIN_URL", brain.URL)
	t.Setenv("JARVIS_IGPU_URL", igpu.URL)

	// Both up: the higher-priority local job wins.
	j, err := nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "localjob" {
		t.Fatalf("nextRunnable with both engines up got %v, want localjob", j)
	}

	// The brain dies: localjob is skipped, igpujob runs.
	brain.Close()
	j, err = nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "igpujob" {
		t.Fatalf("nextRunnable with brain down got %v, want igpujob", j)
	}

	// Both engines down: nothing runnable.
	igpu.Close()
	j, err = nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j != nil {
		t.Fatalf("nextRunnable with all engines down got %v, want nil", j)
	}
}

// TestNextRunnableSkipsLocalJobsUnderGameHold: while resourced's
// game-hold marker exists (a game wants the 4090 — brain-out pending,
// brain out, or brain coming back), driver-local jobs are skipped even
// when the brain answers /health — the marker covers the gap the
// engine-down skip does not (the brain is still up while the cut round
// sits back in the ready queue). Non-local drivers are unaffected, and
// the local job is runnable again once the marker is cleared.
func TestNextRunnableSkipsLocalJobsUnderGameHold(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seedWithDriver(t, s, "localjob", "local", 10)
	seedWithDriver(t, s, "igpujob", "igpu", 1)

	brain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(brain.Close)
	igpu := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(igpu.Close)
	t.Setenv("JARVIS_BRAIN_URL", brain.URL)
	t.Setenv("JARVIS_IGPU_URL", igpu.URL)
	holdFile := filepath.Join(t.TempDir(), "game-hold")
	t.Setenv("JARVIS_GAME_HOLD_FILE", holdFile)

	// No marker: the higher-priority local job wins.
	j, err := nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "localjob" {
		t.Fatalf("no marker: nextRunnable got %v, want localjob", j)
	}

	// The marker is on (a game holds the 4090): localjob is skipped even
	// with the brain up, igpujob runs.
	if err := os.WriteFile(holdFile, []byte("2026-11-18T21:26:46Z"), 0o644); err != nil {
		t.Fatal(err)
	}
	j, err = nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "igpujob" {
		t.Fatalf("game-hold marker on: nextRunnable got %v, want igpujob (local stays ready)", j)
	}

	// The brain is back and the marker is cleared: localjob is runnable.
	if err := os.Remove(holdFile); err != nil {
		t.Fatal(err)
	}
	j, err = nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "localjob" {
		t.Fatalf("marker cleared: nextRunnable got %v, want localjob", j)
	}
}

func TestEffectiveDriver(t *testing.T) {
	conf := t.TempDir()
	if err := os.WriteFile(filepath.Join(conf, "driver"), []byte("igpu\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARVIS_CONF", conf)

	if got := effectiveDriver(&agentjob.Job{Spec: agentjob.Spec{ID: "a"}}); got != "igpu" {
		t.Fatalf("no spec driver: got %q, want igpu (from conf)", got)
	}
	if got := effectiveDriver(&agentjob.Job{Spec: agentjob.Spec{ID: "a", Driver: "sonnet"}}); got != "sonnet" {
		t.Fatalf("spec driver: got %q, want sonnet", got)
	}
}

func TestRequeueDriverClassPriority(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedWithDriver(t, s, "rq1", "local", 5)

	// -driver + -priority: class is kept (cmdAdd defaults to build).
	if err := cmdRequeue(s, []string{"-driver", "igpu", "-priority", "42", "rq1"}); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get("rq1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Driver != "igpu" || j.Class != agentjob.ClassBuild || j.Priority != 42 {
		t.Fatalf("after requeue: driver=%q class=%q prio=%d, want igpu/build/42", j.Driver, j.Class, j.Priority)
	}
	if j.Status != agentjob.Ready {
		t.Fatalf("status %q, want ready", j.Status)
	}

	// -class only: priority is kept.
	if err := cmdRequeue(s, []string{"-class", "fix", "rq1"}); err != nil {
		t.Fatal(err)
	}
	j, _ = s.Get("rq1")
	if j.Class != agentjob.ClassFix || j.Priority != 42 {
		t.Fatalf("after class requeue: class=%q prio=%d, want fix/42", j.Class, j.Priority)
	}

	if err := cmdRequeue(s, []string{"-class", "nope", "rq1"}); err == nil {
		t.Fatal("requeue accepted a bad class")
	}
	if err := cmdRequeue(s, nil); err == nil {
		t.Fatal("requeue accepted no args")
	}
}

func TestHealthUp(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(ok.Close)
	loading := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(loading.Close)
	// A port nothing listens on: 127.0.0.1:1 is privileged, never bound on
	// a Linux runner, so the probe gets a deterministic connection
	// refused. The httptest new-then-close dance is not: the closed port
	// can be handed to another listener in between (CI run 50909199634
	// probed it and got an answer).
	deadURL := "http://127.0.0.1:1"
	// A single transient failure recovers on retry: the engine counts as down
	// only after 2 consecutive failed probes (postmortem: under load 5-8 a
	// slow /health read as down and local jobs backed off engine-down:local).
	var flakyCalls int32
	flaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&flakyCalls, 1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(flaky.Close)

	if !healthUp(ok.URL + "/health") {
		t.Error("200 should count as up")
	}
	if healthUp(loading.URL + "/health") {
		t.Error("503 (model loading) should count as down")
	}
	if healthUp(deadURL + "/health") {
		t.Error("connection refused should count as down")
	}
	if !healthUp(flaky.URL + "/health") {
		t.Error("a transient first failure should recover on the retry probe")
	}
	if got := atomic.LoadInt32(&flakyCalls); got != 2 {
		t.Errorf("flaky probe made %d requests, want 2 (one failed, one recovered)", got)
	}
}

// TestNextRunnableHoldsThinkWhileWorkStalled: while a non-think job is
// stalled in waiting past its wake deadline, the picker holds the think job
// (the only ready work) — the loop idles and the stderr line surfaces the
// stall, instead of burning hours thinking through parked real work
// (chat-1795918219-4739: "you had ELR work, but you chose to think
// instead"). Once the stalled job is woken (the switchboard's timeout pass),
// it outranks the think job and runs.
func TestNextRunnableHoldsThinkWhileWorkStalled(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-id", "thinkjob", "-title", "T thinkjob", "-priority", "-100", "-driver", "local", "-tags", "think"}
	if err := cmdAdd(s, args, strings.NewReader("think")); err != nil {
		t.Fatal(err)
	}
	brain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(brain.Close)
	t.Setenv("JARVIS_BRAIN_URL", brain.URL)
	t.Setenv("JARVIS_IGPU_URL", brain.URL)

	// No stall: the think job is the only ready work and runs.
	j, err := nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "thinkjob" {
		t.Fatalf("no stalled work: nextRunnable got %v, want thinkjob", j)
	}

	// Real work parks with a wake deadline about to pass and the wake
	// never fires (switchboard down or overdue): the deadline lapses and
	// the job is stalled, and the think job is held while it sits. Yield
	// refuses a past deadline (invariant 2), so the deadline is parked
	// just into the future and the test lets it lapse — through the
	// store's own clock, not a rewritten job.json, which the db modes
	// never read.
	seedWithDriver(t, s, "elrjob2", "local", 50)
	if _, err := s.Claim("elrjob2", "r1", "local", 0); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus("elrjob2", agentjob.State{Status: agentjob.Running}); err != nil {
		t.Fatal(err)
	}
	if err := s.Yield("elrjob2", []string{"c1"}, time.Now().UTC().Add(600*time.Millisecond), "parked"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(900 * time.Millisecond)
	j, err = nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j != nil {
		t.Fatalf("stalled work waiting: nextRunnable got %v, want nil (think held)", j.ID)
	}

	// Woken by the timeout pass: the real job outranks think and runs.
	if _, err := s.Wake("elrjob2", ""); err != nil {
		t.Fatal(err)
	}
	j, err = nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "elrjob2" {
		t.Fatalf("stalled work woken: nextRunnable got %v, want elrjob2", j)
	}
}


func upServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestJarvisJobsNextNeverPrintsLoopJob: with a ready loop job ahead of a
// ready local job, `next` (nextRunnable) returns the local one — agent-run
// never sees a job whose driver is loop (card ELR-112, M4.4b). The loop
// job stays ready for loopd's own picker.
func TestJarvisJobsNextNeverPrintsLoopJob(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedWithDriver(t, s, "loopjob", "loop", 100)
	seedWithDriver(t, s, "localjob", "local", 1)
	t.Setenv("JARVIS_BRAIN_URL", upServer(t))

	j, err := nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "localjob" {
		t.Fatalf("next returned %+v, want localjob (the loop job is invisible to agent-run)", j)
	}
	lj, err := s.Get("loopjob")
	if err != nil {
		t.Fatal(err)
	}
	if lj.Status != agentjob.Ready {
		t.Fatalf("loopjob must stay ready for loopd, got %s", lj.Status)
	}
}

// TestLoopJobClaimedByLiveLoopdNotReclaimedByNext: while loopd holds the
// runtime lock, a loop job it has claimed is neither returned by `next`
// nor requeued by it — the poll leaves the live claim alone
// (card ELR-112, M4.4b).
func TestLoopJobClaimedByLiveLoopdNotReclaimedByNext(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedWithDriver(t, s, "loopjob", "loop", 100)
	seedWithDriver(t, s, "localjob", "local", 1)

	if _, err := s.ClaimLoop("loopjob", "r"); err != nil {
		t.Fatal(err)
	}
	lk, err := lock.Acquire(filepath.Join(s.Dir(), "loop.lock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lk.Release() })
	t.Setenv("JARVIS_BRAIN_URL", upServer(t))

	j, err := nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "localjob" {
		t.Fatalf("next returned %+v, want localjob (the claimed loopjob is neither offered nor reclaimed)", j)
	}
	lj, err := s.Get("loopjob")
	if err != nil {
		t.Fatal(err)
	}
	if lj.Status != agentjob.Claimed {
		t.Fatalf("loopjob must stay claimed while loopd lives, got %s", lj.Status)
	}
}

// holdRuntime sets the M4.5a runtime hold on s's store dir: the marker
// (agentjob.SetRuntimeHold) plus the runtime lock held for the test's
// lifetime, the way a live loopd with unfinished tasks does.
func holdRuntime(t *testing.T, s *agentjob.Store) {
	t.Helper()
	if err := agentjob.SetRuntimeHold(s.Dir(), true); err != nil {
		t.Fatal(err)
	}
	lk, err := lock.Acquire(filepath.Join(s.Dir(), "loop.lock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lk.Release() })
}

// TestNextSkipsLocalWhileRuntimeHold: while loopd has unfinished tasks —
// its marker present and its loop.lock held — driver-local jobs are
// skipped (left ready) even with the brain answering /health, and a
// non-local job runs instead (card ELR-117, M4.5b).
func TestNextSkipsLocalWhileRuntimeHold(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedWithDriver(t, s, "localjob", "local", 10)
	seedWithDriver(t, s, "igpujob", "igpu", 1)
	t.Setenv("JARVIS_BRAIN_URL", upServer(t))
	t.Setenv("JARVIS_IGPU_URL", upServer(t))

	// No hold: the higher-priority local job wins.
	j, err := nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "localjob" {
		t.Fatalf("no hold: nextRunnable got %v, want localjob", j)
	}

	// The runtime holds: localjob is skipped even with the brain up,
	// igpujob runs.
	holdRuntime(t, s)
	j, err = nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "igpujob" {
		t.Fatalf("runtime hold: nextRunnable got %v, want igpujob (local stays ready)", j)
	}
}

// TestNextDoesNotSkipSonnetWhileRuntimeHold: only the local driver is
// held by the runtime hold — a sonnet job runs while the local one stays
// ready (card ELR-117).
func TestNextDoesNotSkipSonnetWhileRuntimeHold(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedWithDriver(t, s, "localjob", "local", 10)
	seedWithDriver(t, s, "sonnetjob", "sonnet", 1)
	t.Setenv("JARVIS_BRAIN_URL", upServer(t))

	holdRuntime(t, s)

	j, err := nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "sonnetjob" {
		t.Fatalf("runtime hold: nextRunnable got %v, want sonnetjob (only local is held)", j)
	}
}

// TestNextReturnsLocalAfterHoldClears: when loopd finishes — marker
// removed and lock released — the local job is runnable again
// (card ELR-117).
func TestNextReturnsLocalAfterHoldClears(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedWithDriver(t, s, "localjob", "local", 10)
	t.Setenv("JARVIS_BRAIN_URL", upServer(t))

	lk, err := lock.Acquire(filepath.Join(s.Dir(), "loop.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err := agentjob.SetRuntimeHold(s.Dir(), true); err != nil {
		t.Fatal(err)
	}
	j, err := nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j != nil {
		t.Fatalf("hold active: nextRunnable got %v, want nil (the only job is held)", j)
	}

	// loopd drains: it removes the marker and drops the lock.
	if err := agentjob.SetRuntimeHold(s.Dir(), false); err != nil {
		t.Fatal(err)
	}
	if err := lk.Release(); err != nil {
		t.Fatal(err)
	}
	j, err = nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "localjob" {
		t.Fatalf("hold cleared: nextRunnable got %v, want localjob", j)
	}
}

// TestNextStaleMarkerDoesNotHold: a marker left by a crashed loopd — its
// flock released by the kernel — holds nothing, so the local job runs
// (card ELR-117).
func TestNextStaleMarkerDoesNotHold(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedWithDriver(t, s, "localjob", "local", 10)
	t.Setenv("JARVIS_BRAIN_URL", upServer(t))

	if err := agentjob.SetRuntimeHold(s.Dir(), true); err != nil {
		t.Fatal(err)
	}

	j, err := nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "localjob" {
		t.Fatalf("stale marker (no lock held): nextRunnable got %v, want localjob", j)
	}
}

// TestGameHoldStillWorks: the game-hold skip is unchanged by the runtime
// hold — with the game-hold marker on and no runtime hold, driver-local
// jobs are still skipped (card ELR-117).
func TestGameHoldStillWorks(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedWithDriver(t, s, "localjob", "local", 10)
	seedWithDriver(t, s, "igpujob", "igpu", 1)
	t.Setenv("JARVIS_BRAIN_URL", upServer(t))
	t.Setenv("JARVIS_IGPU_URL", upServer(t))
	holdFile := filepath.Join(t.TempDir(), "game-hold")
	t.Setenv("JARVIS_GAME_HOLD_FILE", holdFile)
	if err := os.WriteFile(holdFile, []byte("hold"), 0o644); err != nil {
		t.Fatal(err)
	}

	j, err := nextRunnable(s)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "igpujob" {
		t.Fatalf("game hold, no runtime hold: nextRunnable got %v, want igpujob", j)
	}
}

// A fresh benchmark marker holds driver-local jobs; a stale one (the
// runner died) holds nothing.
func TestNextRunnableSkipsLocalJobsUnderBenchHold(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedWithDriver(t, s, "localjob", "local", 10)
	seedWithDriver(t, s, "igpujob", "igpu", 1)
	t.Setenv("JARVIS_BRAIN_URL", upServer(t))
	t.Setenv("JARVIS_IGPU_URL", upServer(t))
	t.Setenv("JARVIS_GAME_HOLD_FILE", filepath.Join(t.TempDir(), "none"))
	hold := filepath.Join(t.TempDir(), "bench-hold")
	t.Setenv("JARVIS_BENCH_HOLD_FILE", hold)
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	next := func() string {
		j, err := nextRunnable(s)
		if err != nil || j == nil {
			t.Fatalf("nextRunnable: %v %v", j, err)
		}
		return j.ID
	}
	if got := next(); got != "igpujob" {
		t.Fatalf("fresh marker: got %s, want igpujob", got)
	}
	old := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(hold, old, old); err != nil {
		t.Fatal(err)
	}
	if got := next(); got != "localjob" {
		t.Fatalf("stale marker: got %s, want localjob", got)
	}
}
