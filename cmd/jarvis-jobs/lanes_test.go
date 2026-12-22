package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

func laneStore(t *testing.T) *agentjob.Store {
	t.Helper()
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(up.Close)
	t.Setenv("JARVIS_BRAIN_URL", up.URL)
	t.Setenv("JARVIS_IGPU_URL", up.URL)
	t.Setenv("JARVIS_GAME_HOLD_FILE", filepath.Join(t.TempDir(), "game-hold"))
	t.Setenv("JARVIS_BRAIN_HOLD_FILE", filepath.Join(t.TempDir(), "brain-hold"))
	t.Setenv("JARVIS_CONF", t.TempDir())
	// localLaneFree asks the real resourced for the brain-slot pool. On a
	// busy box all slots can be leased by running rounds, and the local
	// lane then answers "full" — the lane assertions below got "" instead
	// of a job and failed depending on machine load (PR #810's round saw
	// this on main at 5b29c215; a clean re-run passed). Point the client at
	// a dead port so the pool is unknown and the cap fails open, the same
	// way it does when resourced is down. Connection-refused is instant, so
	// this adds no poll latency.
	t.Setenv("RESOURCED_URL", "http://127.0.0.1:1")
	return s
}

func nextID(t *testing.T, s *agentjob.Store, lane string) string {
	t.Helper()
	j, err := nextRunnableLane(s, lane)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil {
		return ""
	}
	return j.ID
}

// Each lane sees only its own drivers; the default lane sees everything
// in queue order, as one agent-run always did.
func TestNextLaneFiltersByDriver(t *testing.T) {
	s := laneStore(t)
	seedWithDriver(t, s, "son", "sonnet", 30)
	seedWithDriver(t, s, "loc", "local", 20)
	seedWithDriver(t, s, "op", "opus", 10)
	seedWithDriver(t, s, "ig", "igpu", 5)

	if got := nextID(t, s, ""); got != "son" {
		t.Fatalf("default lane: got %q, want son (top of the queue)", got)
	}
	if got := nextID(t, s, laneLocal); got != "loc" {
		t.Fatalf("local lane: got %q, want loc", got)
	}
	if got := nextID(t, s, laneCloud); got != "son" {
		t.Fatalf("cloud lane: got %q, want son", got)
	}
	// With the local job claimed, the local lane falls through to igpu and
	// never offers a cloud job.
	if _, err := s.Claim("loc", "r", "local", 0); err != nil {
		t.Fatal(err)
	}
	if got := nextID(t, s, laneLocal); got != "ig" {
		t.Fatalf("local lane after claim: got %q, want ig", got)
	}
}

// A needs-brain cloud job is still offered while brain work runs, but its
// run only reserves the brain: it exits held, the reservation keeps the
// local lane from starting new local work, and it runs once the running
// work is done — a stream of short local jobs cannot starve it.
func TestNeedsBrainReservesThenRuns(t *testing.T) {
	s := laneStore(t)
	seedWithDriver(t, s, "bench", "sonnet", 30)
	seedWithDriver(t, s, "loc", "local", 20)
	seedWithDriver(t, s, "loc2", "local", 10)
	if err := s.AddTag("bench", agentjob.TagNeedsBrain); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus("loc", agentjob.State{Status: agentjob.Running, RanWith: "local", PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if got := nextID(t, s, laneCloud); got != "bench" {
		t.Fatalf("cloud lane: got %q, want bench (offered; the run reserves)", got)
	}
	if _, held, _ := takeBrainHold(s, "bench", laneCloud); held != "loc" {
		t.Fatalf("takeBrainHold with a local round running: held %q, want loc", held)
	}
	// The reservation holds the local lane: loc2 must not start.
	if got := nextID(t, s, laneLocal); got != "" {
		t.Fatalf("brain reserved: local lane got %q, want nothing", got)
	}
	// The running round ends; the bench now takes the brain.
	if err := s.SetStatus("loc", agentjob.State{Status: agentjob.Done}); err != nil {
		t.Fatal(err)
	}
	release, held, err := takeBrainHold(s, "bench", laneCloud)
	if err != nil || held != "" {
		t.Fatalf("brain free: held %q err %v", held, err)
	}
	release()
	if got := nextID(t, s, laneLocal); got != "loc2" {
		t.Fatalf("released: local lane got %q, want loc2", got)
	}
}

// A task-runner card records no driver: it must still count as brain work.
func TestTaskRunnerCardCountsAsBrainWork(t *testing.T) {
	s := laneStore(t)
	seedWithDriver(t, s, "bench", "sonnet", 30)
	if err := s.AddTag("bench", agentjob.TagNeedsBrain); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ingest(agentjob.Spec{ID: "plane-run_task-x", Source: "plane-bridge"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus("plane-run_task-x", agentjob.State{Status: agentjob.Running, PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if _, held, _ := takeBrainHold(s, "bench", laneCloud); held != "plane-run_task-x" {
		t.Fatalf("held %q, want the running task-runner card", held)
	}
}

// While a needs-brain cloud round holds the brain, the local lane skips
// driver-local jobs (igpu still runs); a stale marker holds nothing.
func TestLocalLaneYieldsToBrainHold(t *testing.T) {
	s := laneStore(t)
	seedWithDriver(t, s, "bench", "sonnet", 30)
	seedWithDriver(t, s, "loc", "local", 20)
	seedWithDriver(t, s, "ig", "igpu", 10)
	if err := s.AddTag("bench", agentjob.TagNeedsBrain); err != nil {
		t.Fatal(err)
	}
	release, held, err := takeBrainHold(s, "bench", laneCloud)
	if err != nil || held != "" {
		t.Fatalf("takeBrainHold: held %q err %v", held, err)
	}
	// A fresh marker of a job that has not started yet is a reservation:
	// it already holds driver-local work (igpu still runs).
	if got := nextID(t, s, laneLocal); got != "ig" {
		t.Fatalf("fresh reservation: got %q, want ig (loc stays ready)", got)
	}
	if err := s.SetStatus("bench", agentjob.State{Status: agentjob.Running, RanWith: "sonnet", PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if got := nextID(t, s, laneLocal); got != "ig" {
		t.Fatalf("brain held: got %q, want ig (loc stays ready)", got)
	}
	release()
	if got := nextID(t, s, laneLocal); got != "loc" {
		t.Fatalf("released: got %q, want loc", got)
	}
}

// The lane→pool table is the whole of a lane's reach: the unset lane
// takes every pool, the local lane the two that run on this machine, the
// cloud lane only the API drivers (card jobs-lanes-and-next-wait).
func TestLanesPoolTable(t *testing.T) {
	cases := []struct {
		lane string
		want []string
	}{
		{"", []string{PoolBrain, PoolIGPU, PoolCloud}},
		{laneLocal, []string{PoolBrain, PoolIGPU}},
		{laneCloud, []string{PoolCloud}},
	}
	for _, c := range cases {
		got := poolsForLane(c.lane)
		if len(got) != len(c.want) {
			t.Fatalf("lane %q: got %v, want %v", c.lane, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("lane %q: got %v, want %v", c.lane, got, c.want)
			}
		}
		// Every pool a lane offers is one the lane serves.
		for _, p := range got {
			if !laneServesPool(c.lane, p) {
				t.Fatalf("lane %q does not serve its own pool %q", c.lane, p)
			}
		}
	}
	// A lane outside the table offers nothing rather than guessing.
	if got := poolsForLane("igpu"); got != nil {
		t.Fatalf("unknown lane: got %v, want no pools", got)
	}
}

// A pool that is not in the table is never offered to a lane worker: a
// test pool such as pgqtest must not be able to wake agent-run and take a
// job off the real queue.
func TestLanesTestPoolNeverOffered(t *testing.T) {
	for _, lane := range []string{"", laneLocal, laneCloud} {
		for _, pool := range []string{"pgqtest", "cap", "review", ""} {
			if laneServesPool(lane, pool) {
				t.Fatalf("lane %q serves pool %q, which is not in the table", lane, pool)
			}
		}
		// And it is not in any lane's pool list either.
		for _, p := range poolsForLane(lane) {
			if p == "pgqtest" {
				t.Fatalf("lane %q offers the test pool", lane)
			}
		}
	}
	// The real pools are still served by the lanes that own them.
	if !laneServesPool(laneLocal, PoolIGPU) || laneServesPool(laneCloud, PoolIGPU) {
		t.Fatal("igpu pool: local must serve it, cloud must not")
	}
	if !laneServesPool("", PoolCloud) || !laneServesPool(laneCloud, PoolCloud) {
		t.Fatal("cloud pool: the default and the cloud lane must serve it")
	}
}

// The default affinity is what a lane's worker binds beside "any" and its
// own node: the box for a lane whose worker IS this box, anything for a
// lane with no box of its own.
func TestLanesDefaultAffinity(t *testing.T) {
	cases := []struct {
		lane string
		want string
	}{
		{"", "any"},
		{laneLocal, "box"},
		{laneCloud, "any"},
	}
	for _, c := range cases {
		got, ok := DefaultAffinityForLane(c.lane)
		if !ok || got != c.want {
			t.Fatalf("lane %q: got %q (ok=%v), want %q", c.lane, got, ok, c.want)
		}
	}
	if _, ok := DefaultAffinityForLane("nope"); ok {
		t.Fatal("unknown lane reported an affinity")
	}
}

// A worker listens on the catch-all, its lane's default and its own node,
// deduplicated — a node that IS the box is not subscribed to twice.
func TestLanesDoorbellAffinities(t *testing.T) {
	got := doorbellAffinities(laneLocal, "box")
	want := []string{"any", "box"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("local on box: got %v, want %v", got, want)
	}
	got = doorbellAffinities(laneCloud, "mac-2")
	want = []string{"any", "mac-2"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("cloud on mac-2: got %v, want %v", got, want)
	}
	// An empty node adds nothing.
	if n := len(doorbellAffinities("", "")); n != 1 {
		t.Fatalf("no node: got %d affinities, want 1", n)
	}
}

// The cloud lane polls its own signal files; agent-run's stay put. A
// multi-worker cloud lane gives each worker its own directory (card pq-1).
func TestLaneSignalDir(t *testing.T) {
	conf := t.TempDir()
	t.Setenv("JARVIS_CONF", conf)
	if got := laneSignalDir("", 0); got != conf {
		t.Fatalf("default lane: %q", got)
	}
	if got := laneSignalDir(laneLocal, 0); got != conf {
		t.Fatalf("local lane: %q", got)
	}
	if got := laneSignalDir(laneCloud, 0); got != filepath.Join(conf, "lanes", "cloud") {
		t.Fatalf("cloud lane: %q", got)
	}
	if got := laneSignalDir(laneCloud, 2); got != filepath.Join(conf, "lanes", "cloud-2") {
		t.Fatalf("cloud worker 2: %q", got)
	}
}
