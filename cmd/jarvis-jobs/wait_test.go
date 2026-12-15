package main

// wait_test.go — card pgq-18: the doorbell wait, checked against a fake
// source so it runs without RabbitMQ. The broker itself is covered by
// internal/queue's dispatch tests (skipped without a broker).

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// fakeDoorbell is a doorbell source the test drives: it fails the first
// n calls (the broker-down path) and then blocks until the test rings it.
type fakeDoorbell struct {
	calls   atomic.Int64
	failNow atomic.Int64 // calls that still fail
	ring    chan struct{}
	keys    atomic.Value // last keys seen
}

func newFakeDoorbell() *fakeDoorbell {
	return &fakeDoorbell{ring: make(chan struct{})}
}

func (f *fakeDoorbell) Wait(ctx context.Context, keys []string) error {
	f.calls.Add(1)
	f.keys.Store(strings.Join(keys, ","))
	if f.failNow.Load() > 0 {
		f.failNow.Add(-1)
		return errors.New("dial tcp: dial amqp://jarvis:topsecret@111.1.2.27:5672: connect: connection refused")
	}
	select {
	case <-f.ring:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// startNextWait runs nextWait in the background and hands back a channel of
// its result, so the test can ring the doorbell while it is waiting.
func startNextWait(s *agentjob.Store, lane string, pools []string, d time.Duration, src doorbellSource) (<-chan waitResult, func()) {
	ch := make(chan waitResult, 1)
	done := make(chan struct{})
	go func() {
		j, err := nextWait(s, lane, pools, d, src)
		ch <- waitResult{j: j, err: err}
		close(done)
	}()
	return ch, func() { <-done }
}

type waitResult struct {
	j   *agentjob.Job
	err error
}

// A job and its doorbell arriving while the picker waits ends the wait with
// the job — well inside the deadline.
func TestNextWaitReturnsOnDoorbell(t *testing.T) {
	s := laneStore(t)
	src := newFakeDoorbell()
	ch, done := startNextWait(s, laneLocal, lanePools(laneLocal), 10*time.Second, src)
	defer done()

	// The picker is listening: nothing to run yet.
	time.Sleep(100 * time.Millisecond)
	seedWithDriver(t, s, "ringjob", "local", 10)
	start := time.Now()
	close(src.ring)

	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.j == nil {
			t.Fatal("next -wait returned no job after the doorbell")
		}
		if r.j.ID != "ringjob" {
			t.Fatalf("got %q, want ringjob", r.j.ID)
		}
		// The spec's promise: within a second of the job and its doorbell
		// appearing. Generous here (the box runs at load 15) — the point
		// is that the wait ended on the doorbell, not on the 10s deadline.
		if el := time.Since(start); el > 2*time.Second {
			t.Fatalf("took %s after the doorbell", el)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("next -wait never returned")
	}
	if n := src.calls.Load(); n != 1 {
		t.Fatalf("Wait called %d times, want 1", n)
	}
	// It listened on both the anywhere hint and this node's queue.
	keys, _ := src.keys.Load().(string)
	if !strings.Contains(keys, "dispatch.brain.any") || !strings.Contains(keys, "dispatch.brain.box") ||
		!strings.Contains(keys, "dispatch.igpu.any") {
		t.Fatalf("consumed %q, want the brain and igpu queues for box", keys)
	}
}

// With the broker down the wait says so once and keeps polling until the
// deadline instead of failing.
func TestNextWaitPollsWithoutBroker(t *testing.T) {
	s := laneStore(t)
	src := newFakeDoorbell()
	src.failNow.Store(1 << 30)
	// Capture stderr for the one-line broker warning.
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	ch, done := startNextWait(s, laneCloud, lanePools(laneCloud), 2*time.Second, src)
	j, err := nextWaitResult(ch)
	w.Close()
	os.Stderr = old
	out := readAll(t, r)
	done()

	if err != nil {
		t.Fatal(err)
	}
	if j != nil {
		t.Fatalf("got a job with the broker down and an empty queue: %s", j.ID)
	}
	if !strings.Contains(out, "dispatch: broker unavailable") || !strings.Contains(out, "polling every 30s") {
		t.Fatalf("stderr missing the broker warning: %q", out)
	}
	if strings.Contains(out, "topsecret") {
		t.Fatalf("the broker warning leaked the password: %q", out)
	}
	if n := src.calls.Load(); n < 1 {
		t.Fatal("the wait never polled the broker")
	}
}

// A job that becomes ready while the broker is down is picked up on the
// next poll: the broker is an optimisation, and a dead one costs latency,
// not work. (pgq-20 finding — the error path used to sleep and re-wait
// without ever looking at the jobs table, so a requeued job sat until the
// broker came back.)
func TestNextWaitPollsTableWithoutBroker(t *testing.T) {
	s := laneStore(t)
	src := newFakeDoorbell()
	src.failNow.Store(1 << 30) // the broker never comes back
	old := pollInterval
	pollInterval = 50 * time.Millisecond
	t.Cleanup(func() { pollInterval = old })

	ch, done := startNextWait(s, laneLocal, lanePools(laneLocal), 10*time.Second, src)
	defer done()

	// The picker is in its poll loop; the job becomes ready mid-wait.
	time.Sleep(100 * time.Millisecond)
	seedWithDriver(t, s, "polled", "local", 10)

	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.j == nil || r.j.ID != "polled" {
			t.Fatalf("got %v, want the job picked while the broker was down", r.j)
		}
		if n := src.calls.Load(); n < 1 {
			t.Fatal("the wait never touched the broker at all")
		}
	case <-time.After(12 * time.Second):
		t.Fatal("next -wait never polled the table with the broker down")
	}
}

// A dead broker must not stretch the wait past its deadline: the poll
// interval is capped by the time left.
func TestNextWaitDeadlineWinsOverPollInterval(t *testing.T) {
	s := laneStore(t)
	src := newFakeDoorbell()
	src.failNow.Store(1 << 30)
	start := time.Now()
	j, err := nextWait(s, laneCloud, lanePools(laneCloud), 300*time.Millisecond, src)
	el := time.Since(start)
	if err != nil || j != nil {
		t.Fatalf("got (%v, %v), want (nil, nil)", j, err)
	}
	if el > 2*time.Second {
		t.Fatalf("waited %s with a 300ms deadline", el)
	}
}

// A drain-first wait never touches the broker when a job is already ready.
func TestNextWaitDrainsFirst(t *testing.T) {
	s := laneStore(t)
	seedWithDriver(t, s, "already", "local", 10)
	src := newFakeDoorbell()
	j, err := nextWait(s, laneLocal, lanePools(laneLocal), 5*time.Second, src)
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "already" {
		t.Fatalf("got %v, want the ready job", j)
	}
	if n := src.calls.Load(); n != 0 {
		t.Fatalf("Wait called %d times with a job already ready", n)
	}
}

// nextWaitResult pulls the result off the channel, failing on a timeout.
func nextWaitResult(ch <-chan waitResult) (*agentjob.Job, error) {
	select {
	case r := <-ch:
		return r.j, r.err
	case <-time.After(12 * time.Second):
		return nil, errors.New("next -wait never returned")
	}
}

func readAll(t *testing.T, r io.Reader) string {
	t.Helper()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The worker id and the workers row: JARVIS_WORKER_ID wins, else
// <node>/<lane|all>/<n>, and a row survives a round trip.
func TestWorkerRowUpsert(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	t.Setenv("JARVIS_NODE", "")
	t.Setenv("JARVIS_WORKER_ID", "")

	upsertWorkerRow(s, laneCloud, lanePools(laneCloud), 2)
	ws, err := s.Workers()
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 1 {
		t.Fatalf("got %d workers, want 1", len(ws))
	}
	w := ws[0]
	if w.ID != "box/cloud/2" {
		t.Fatalf("worker id %q, want box/cloud/2", w.ID)
	}
	if w.Node != "box" || w.Pool != "cloud" {
		t.Fatalf("node %q pool %q", w.Node, w.Pool)
	}
	if w.JobID != "" {
		t.Fatalf("an idle worker must show no job, got %q", w.JobID)
	}
	if w.Info["pid"] == "" {
		t.Fatal("the workers row carries no pid")
	}

	// The environment names the worker: it wins over the default.
	t.Setenv("JARVIS_WORKER_ID", "m1/cloud/1")
	if got := workerID(laneCloud, 1); got != "m1/cloud/1" {
		t.Fatalf("workerID = %q", got)
	}
	// An unnamed lane is "all", with no id in the environment.
	t.Setenv("JARVIS_WORKER_ID", "")
	if got := workerID("", 1); got != "box/all/1" {
		t.Fatalf("workerID = %q, want box/all/1", got)
	}
}

// `jarvis-jobs nodes` prints one line per worker, idle ones included.
func TestCmdNodesPrintsIdleWorkers(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	t.Setenv("JARVIS_NODE", "")
	t.Setenv("JARVIS_WORKER_ID", "")
	upsertWorkerRow(s, "", lanePools(""), 1)
	var out strings.Builder
	if err := cmdNodes(s, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{"WORKER", "box/all/1", "brain,igpu,cloud", "-"} {
		if !strings.Contains(got, want) {
			t.Fatalf("nodes output missing %q:\n%s", want, got)
		}
	}
}

// A job that reappears under the same id keeps its start time.
func TestWorkerStartedAtSurvives(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	first := agentjob.Worker{ID: "box/local/1", Node: "box", Pool: "brain"}
	if err := s.UpsertWorker(first); err != nil {
		t.Fatal(err)
	}
	ws, err := s.Workers()
	if err != nil {
		t.Fatal(err)
	}
	start := ws[0].StartedAt
	if start.IsZero() {
		t.Fatal("no started_at on the first write")
	}
	time.Sleep(10 * time.Millisecond)
	if err := s.UpsertWorker(agentjob.Worker{ID: "box/local/1", Node: "box", Pool: "brain", JobID: "x"}); err != nil {
		t.Fatal(err)
	}
	ws, _ = s.Workers()
	if !ws[0].StartedAt.Equal(start) {
		t.Fatalf("started_at moved: %s -> %s", start, ws[0].StartedAt)
	}
	if ws[0].JobID != "x" {
		t.Fatalf("job_id = %q", ws[0].JobID)
	}
}
