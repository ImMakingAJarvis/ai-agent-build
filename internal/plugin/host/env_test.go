package host

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// fakePublisher records what Env.Publish delegates and can fail on
// demand — the seam a plugin's publish rides.
type fakePublisher struct {
	events []queue.Event
	err    error
}

func (f *fakePublisher) Publish(_ context.Context, e queue.Event) error {
	f.events = append(f.events, e)
	return f.err
}

// fakeResult is one RecordResult call.
type fakeResult struct{ id, corr, ref string }

// fakeJobs is the record-then-wake seam: it serves job records and
// records what Wake recorded and woke.
type fakeJobs struct {
	jobs     map[string]agentjob.Job
	ingested []agentjob.Spec
	recorded []fakeResult
	woken    []fakeResult
	getErr   error
	wakeErr  error
}

func (f *fakeJobs) Ingest(sp agentjob.Spec) (bool, error) {
	f.ingested = append(f.ingested, sp)
	return true, nil
}

func (f *fakeJobs) Get(id string) (agentjob.Job, error) {
	if f.getErr != nil {
		return agentjob.Job{}, f.getErr
	}
	j, ok := f.jobs[id]
	if !ok {
		return agentjob.Job{}, os.ErrNotExist
	}
	return j, nil
}

func (f *fakeJobs) RecordResult(id, corr, ref string) error {
	f.recorded = append(f.recorded, fakeResult{id: id, corr: corr, ref: ref})
	return nil
}

func (f *fakeJobs) Wake(id, ref string) (agentjob.WakeRecord, error) {
	f.woken = append(f.woken, fakeResult{id: id, ref: ref})
	if f.wakeErr != nil {
		return agentjob.WakeRecord{}, f.wakeErr
	}
	return agentjob.WakeRecord{Reason: agentjob.WakeAll, Trigger: ref}, nil
}

func waitingJob(id string) agentjob.Job {
	return agentjob.Job{
		Spec:  agentjob.Spec{ID: id},
		State: agentjob.State{Status: agentjob.Waiting},
	}
}

// TestEnvPublishGoesThroughSeam: a plugin's Publish stamps the source
// "plugin:<id>" and the time, and rides the injected publisher; a
// broker failure comes back wrapped with the plugin id.
func TestEnvPublishGoesThroughSeam(t *testing.T) {
	pub := &fakePublisher{}
	env := NewEnv("echo", nil, Deps{Publish: pub})

	ctx := context.Background()
	if err := env.Publish(ctx, queue.Event{Kind: queue.PluginKind, State: "ping"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if len(pub.events) != 1 {
		t.Fatalf("publish seam saw %d events, want 1", len(pub.events))
	}
	got := pub.events[0]
	if got.Source != "plugin:echo" {
		t.Errorf("source = %q, want %q", got.Source, "plugin:echo")
	}
	if got.At.IsZero() {
		t.Error("At not stamped")
	}

	// An event that already carries a source (queue.PluginEvent's
	// "plugin") keeps it — the Env only fills the empty.
	if err := env.Publish(ctx, queue.PluginEvent("echo", "ping", nil)); err != nil {
		t.Fatalf("Publish (pre-sourced): %v", err)
	}
	if pub.events[1].Source != queue.SourcePlugin {
		t.Errorf("pre-sourced event's source = %q, want %q", pub.events[1].Source, queue.SourcePlugin)
	}

	// The broker failing is the plugin's error, wrapped.
	pub.err = errors.New("broker down")
	err := env.Publish(ctx, queue.Event{Kind: queue.PluginKind, State: "ping"})
	if err == nil || !strings.Contains(err.Error(), "plugin echo") {
		t.Errorf("Publish error = %v, want it wrapped with the plugin id", err)
	}
}

// TestEnvWakeRecordThenWake: Wake mirrors the switchboard's doWake —
// record the result against a waiting job, then wake it; the "corr:detail"
// shape records under the corr the job waits on.
func TestEnvWakeRecordThenWake(t *testing.T) {
	jobs := &fakeJobs{jobs: map[string]agentjob.Job{
		"job-waiting": waitingJob("job-waiting"),
		"job-running": {Spec: agentjob.Spec{ID: "job-running"}, State: agentjob.State{Status: agentjob.Running}},
	}}
	env := NewEnv("message-board", nil, Deps{Jobs: jobs})

	if err := env.Wake("job-waiting", "board:post-42"); err != nil {
		t.Fatalf("Wake: %v", err)
	}
	if len(jobs.recorded) != 1 || jobs.recorded[0] != (fakeResult{id: "job-waiting", corr: "board", ref: "board:post-42"}) {
		t.Errorf("recorded = %+v, want one record under corr \"board\"", jobs.recorded)
	}
	if len(jobs.woken) != 1 || jobs.woken[0] != (fakeResult{id: "job-waiting", ref: "board:post-42"}) {
		t.Errorf("woken = %+v, want job-waiting with the full ref", jobs.woken)
	}

	// A job that is not waiting is a no-op: nothing recorded, nothing
	// woken, no error (doWake's short-circuit).
	jobs.recorded, jobs.woken = nil, nil
	if err := env.Wake("job-running", "board:post-43"); err != nil {
		t.Fatalf("Wake (not waiting): %v", err)
	}
	if len(jobs.recorded) != 0 || len(jobs.woken) != 0 {
		t.Errorf("not-waiting wake touched the store: recorded=%+v woken=%+v", jobs.recorded, jobs.woken)
	}

	// Still waiting on other corrs is expected, not an error.
	jobs.wakeErr = agentjob.ErrWaitOnUnmet
	if err := env.Wake("job-waiting", "board:post-44"); err != nil {
		t.Errorf("Wake with ErrWaitOnUnmet = %v, want nil (stays parked)", err)
	}
	jobs.wakeErr = nil

	// A real wake failure comes back wrapped.
	jobs.wakeErr = errors.New("disk gone")
	err := env.Wake("job-waiting", "board:post-45")
	if err == nil || !strings.Contains(err.Error(), "plugin message-board") {
		t.Errorf("Wake error = %v, want it wrapped with the plugin id", err)
	}
}

// TestEnvSeamsCoverTheRest: Enqueue/Job ride the store, BoardComment
// prefixes "plugin:<id>", Notify rides the DM seam, Values resolves at
// call time, and unwired seams fail with a named error instead of
// panicking.
func TestEnvSeamsCoverTheRest(t *testing.T) {
	jobs := &fakeJobs{jobs: map[string]agentjob.Job{"job-1": waitingJob("job-1")}}
	var boardRef, boardModel, boardText string
	var notified string
	env := NewEnv("echo",
		func() plugin.Values { return plugin.Values{"depth": 3.0} },
		Deps{
			Jobs: jobs,
			Board: func(ref, model, msg string) error {
				boardRef, boardModel, boardText = ref, model, msg
				return nil
			},
			Notify: func(_ context.Context, text string) error { notified = text; return nil },
		})

	added, err := env.Enqueue(agentjob.Spec{ID: "job-2"})
	if err != nil || !added {
		t.Fatalf("Enqueue = (%v, %v), want (true, nil)", added, err)
	}
	if len(jobs.ingested) != 1 || jobs.ingested[0].ID != "job-2" {
		t.Errorf("ingested = %+v, want job-2", jobs.ingested)
	}
	j, err := env.Job("job-1")
	if err != nil || j.Status != agentjob.Waiting {
		t.Fatalf("Job = (%+v, %v), want the waiting job", j, err)
	}

	if err := env.BoardComment("PLG-1", "hello"); err != nil {
		t.Fatalf("BoardComment: %v", err)
	}
	if boardRef != "PLG-1" || boardModel != "plugin:echo" || boardText != "hello" {
		t.Errorf("BoardComment posted (%q, %q, %q), want (PLG-1, plugin:echo, hello)", boardRef, boardModel, boardText)
	}

	if err := env.Notify(context.Background(), "hi"); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if notified != "hi" {
		t.Errorf("notified = %q, want %q", notified, "hi")
	}

	n, err := env.Values().Int("depth")
	if err != nil || n != 3 {
		t.Errorf("Values().Int(depth) = (%v, %v), want (3, nil)", n, err)
	}
	if env.Redis() != nil {
		t.Error("Redis() = non-nil, want nil (not wired)")
	}

	// Unwired seams name the capability instead of panicking.
	bare := NewEnv("lonely", nil, Deps{})
	if err := bare.Publish(context.Background(), queue.Event{Kind: queue.PluginKind}); err == nil {
		t.Error("Publish with no publisher wired: want an error")
	}
	if _, err := bare.Enqueue(agentjob.Spec{ID: "x"}); err == nil {
		t.Error("Enqueue with no job store wired: want an error")
	}
	if err := bare.BoardComment("PLG-1", "x"); err == nil {
		t.Error("BoardComment with no board wired: want an error")
	}
	if err := bare.Notify(context.Background(), "x"); err == nil {
		t.Error("Notify with no notifier wired: want an error")
	}
	if err := bare.Wake("x", "y"); err == nil {
		t.Error("Wake with no job store wired: want an error")
	}
}

// TestNewRedisClientOff: "off"/"none" disables Redis with a nil client;
// a malformed URL is an error (the client itself connects lazily, so a
// live dial is not exercised here).
func TestNewRedisClientOff(t *testing.T) {
	t.Setenv("JARVIS_REDIS", "off")
	c, err := NewRedisClient()
	if err != nil || c != nil {
		t.Errorf("NewRedisClient (off) = (%v, %v), want (nil, nil)", c, err)
	}
	t.Setenv("JARVIS_REDIS", "redis://bad url")
	if _, err := NewRedisClient(); err == nil {
		t.Error("NewRedisClient (malformed): want an error")
	}
}