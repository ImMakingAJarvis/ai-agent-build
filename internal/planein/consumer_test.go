package planein

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/fit"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planetask"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

// stubPlanQueue records PublishPlan calls.
type stubPlanQueue struct {
	msgs []queue.Message
	err  error
}

func (s *stubPlanQueue) PublishPlan(ctx context.Context, m queue.Message) (int, error) {
	s.msgs = append(s.msgs, m)
	if s.err != nil {
		return 0, s.err
	}
	return 0, nil
}

// stubLocationQueue records PublishLocation calls.
type stubLocationQueue struct {
	locs []string
	msgs []queue.Message
	err  error
}

func (s *stubLocationQueue) PublishLocation(ctx context.Context, loc string, m queue.Message) error {
	s.locs = append(s.locs, loc)
	s.msgs = append(s.msgs, m)
	return s.err
}

// stubFit answers Readings with fixed numbers.
type stubFit struct{ r fit.Readings }

func (s stubFit) Readings(ctx context.Context) (fit.Readings, error) { return s.r, nil }

func testLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// testRegistry is a registry with one enabled cpu model and a cpu
// default split executor; the stub fit readings make it placeable.
func testRegistry() *registry.File {
	return &registry.File{
		Models: []registry.Model{{
			ID:               "split-model",
			DisplayName:      "Split Model",
			Enabled:          true,
			HomeLocation:     "cpu",
			FallbackLocation: "",
			RAMGB:            4,
		}},
		DefaultSplitExecutor: "split-model",
	}
}

func newTestConsumer(t *testing.T) (*Consumer, *agentjob.Store, *stubPlanQueue, *stubLocationQueue) {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("opening store: %v", err)
	}
	pq := &stubPlanQueue{}
	lq := &stubLocationQueue{}
	c := New(Config{
		Store:         store,
		Registry:      testRegistry(),
		Fit:           stubFit{r: fit.Readings{FreeVRAMGB: 8, FreeRAMGB: 64}},
		PlanQueue:     pq,
		LocationQueue: lq,
		Log:           testLog(),
	})
	return c, store, pq, lq
}

func TestApplyCreateIngestsAndPublishes(t *testing.T) {
	c, store, pq, _ := newTestConsumer(t)
	e := planetask.Event{
		Action:      planetask.ActionCreate,
		ItemID:      "item-1",
		Title:       "Plan the epic",
		Description: "the epic body",
		Model:       "split-model",
	}
	if err := c.Apply(e); err != nil {
		t.Fatalf("Apply create: %v", err)
	}
	id := "plane-plan_epic-item-1"
	job, err := store.Get(id)
	if err != nil {
		t.Fatalf("get %s: %v", id, err)
	}
	if job.Title != "Plan the epic" || job.Instructions != "the epic body" || job.WantModel != "split-model" {
		t.Errorf("ingested job wrong: %+v", job)
	}
	if len(pq.msgs) != 1 {
		t.Fatalf("plan publishes = %d, want 1", len(pq.msgs))
	}
	m := pq.msgs[0]
	if m.ID != id || m.Type != queue.BackgroundQueue || m.Priority != queue.PlanEpicPriority ||
		m.Kind != queue.KindAgent || m.Title != "Plan the epic" || m.Instructions != "the epic body" {
		t.Errorf("plan message wrong: %+v", m)
	}
}

func TestApplyCreatePlanIDWins(t *testing.T) {
	c, store, _, _ := newTestConsumer(t)
	// The plan pipeline's create events carry the plan job's own id.
	e := planetask.Event{Action: planetask.ActionCreate, PlanID: "plane-plan_epic-epic-9", Title: "t"}
	if err := c.Apply(e); err != nil {
		t.Fatalf("Apply create: %v", err)
	}
	if _, err := store.Get("plane-plan_epic-epic-9"); err != nil {
		t.Fatalf("plan-id job missing: %v", err)
	}
	if _, err := store.Get("plane-plan_epic-"); err == nil {
		t.Error("unexpected fallback-id job")
	}
}

func TestApplyCreateDuplicateSkips(t *testing.T) {
	c, _, pq, _ := newTestConsumer(t)
	e := planetask.Event{Action: planetask.ActionCreate, ItemID: "item-1", Title: "t"}
	if err := c.Apply(e); err != nil {
		t.Fatalf("first create: %v", err)
	}
	if err := c.Apply(e); err != nil {
		t.Fatalf("duplicate create: %v", err)
	}
	if len(pq.msgs) != 1 {
		t.Errorf("plan publishes = %d, want 1 (duplicate must not republish)", len(pq.msgs))
	}
}

func TestApplySchedulePublishesToLane(t *testing.T) {
	c, store, _, lq := newTestConsumer(t)
	e := planetask.Event{
		Action:      planetask.ActionSchedule,
		ItemID:      "task-7",
		Title:       "Do the task",
		Description: "task body",
		Model:       "split-model",
	}
	if err := c.Apply(e); err != nil {
		t.Fatalf("Apply schedule: %v", err)
	}
	id := "plane-run_task-task-7"
	job, err := store.Get(id)
	if err != nil {
		t.Fatalf("get %s: %v", id, err)
	}
	if job.Instructions != "task body" || job.WantModel != "split-model" {
		t.Errorf("ingested job wrong: %+v", job)
	}
	if len(lq.locs) != 1 || lq.locs[0] != "cpu" {
		t.Fatalf("lane publishes = %v, want [cpu]", lq.locs)
	}
	lane, _ := queue.LocationQueueFor("cpu")
	m := lq.msgs[0]
	if m.ID != id || m.Type != lane || m.Kind != queue.KindAgent || m.Title != "Do the task" {
		t.Errorf("run message wrong: %+v", m)
	}
}

func TestApplyScheduleDefaultExecutor(t *testing.T) {
	c, _, _, lq := newTestConsumer(t)
	// No model on the event: the registry's default split executor places it.
	e := planetask.Event{Action: planetask.ActionSchedule, ItemID: "task-8", Title: "t"}
	if err := c.Apply(e); err != nil {
		t.Fatalf("Apply schedule: %v", err)
	}
	if len(lq.locs) != 1 || lq.locs[0] != "cpu" {
		t.Fatalf("lane publishes = %v, want [cpu] via the default executor", lq.locs)
	}
}

func TestApplyScheduleBlockedSettlesDone(t *testing.T) {
	c, store, _, lq := newTestConsumer(t)
	e := planetask.Event{Action: planetask.ActionSchedule, ItemID: "task-9", Title: "t", Model: "ghost-model"}
	if err := c.Apply(e); err != nil {
		t.Fatalf("Apply schedule: %v", err)
	}
	if len(lq.locs) != 0 {
		t.Errorf("unplaceable job published: %v", lq.locs)
	}
	job, err := store.Get("plane-run_task-task-9")
	if err != nil {
		t.Fatalf("blocked entry missing: %v", err)
	}
	if job.Status != agentjob.Done {
		t.Errorf("blocked status = %s, want done", job.Status)
	}
}

func TestApplyScheduleInFlightNoop(t *testing.T) {
	c, store, _, lq := newTestConsumer(t)
	id := "plane-run_task-task-10"
	if _, err := store.Ingest(agentjob.Spec{ID: id, Title: "t", Class: agentjob.ClassBackground, Priority: 100}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	e := planetask.Event{Action: planetask.ActionSchedule, ItemID: "task-10", Title: "t", Model: "split-model"}
	if err := c.Apply(e); err != nil {
		t.Fatalf("Apply schedule: %v", err)
	}
	if len(lq.locs) != 0 {
		t.Errorf("in-flight job republished: %v", lq.locs)
	}
}

func TestApplyScheduleTerminalReTriggers(t *testing.T) {
	c, store, _, lq := newTestConsumer(t)
	id := "plane-run_task-task-11"
	if _, err := store.Ingest(agentjob.Spec{ID: id, Title: "t", Class: agentjob.ClassBackground, Priority: 100}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if err := store.SetStatus(id, agentjob.State{Status: agentjob.Done, Summary: "finished"}); err != nil {
		t.Fatalf("set done: %v", err)
	}
	e := planetask.Event{Action: planetask.ActionSchedule, ItemID: "task-11", Title: "t", Model: "split-model"}
	if err := c.Apply(e); err != nil {
		t.Fatalf("Apply schedule: %v", err)
	}
	if len(lq.locs) != 1 {
		t.Fatalf("re-trigger did not republish: %v", lq.locs)
	}
	job, _ := store.Get(id)
	if job.Status != agentjob.Ready {
		t.Errorf("re-triggered status = %s, want ready", job.Status)
	}
}

func TestApplyCancelParks(t *testing.T) {
	c, store, _, _ := newTestConsumer(t)
	id := "plane-run_task-task-12"
	if _, err := store.Ingest(agentjob.Spec{ID: id, Title: "t", Class: agentjob.ClassBackground, Priority: 100}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	e := planetask.Event{Action: planetask.ActionCancel, ItemID: "task-12"}
	if err := c.Apply(e); err != nil {
		t.Fatalf("Apply cancel: %v", err)
	}
	job, err := store.Get(id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if job.Status != agentjob.Parked {
		t.Errorf("cancelled status = %s, want parked", job.Status)
	}
}

func TestApplyCancelMissingJob(t *testing.T) {
	c, _, _, _ := newTestConsumer(t)
	e := planetask.Event{Action: planetask.ActionCancel, ItemID: "nope"}
	if err := c.Apply(e); err != nil {
		t.Fatalf("cancel of a missing job must not fail: %v", err)
	}
}

func TestApplyUpdateGrowsMessageLog(t *testing.T) {
	c, store, _, _ := newTestConsumer(t)
	id := "plane-run_task-task-13"
	if _, err := store.Ingest(agentjob.Spec{ID: id, Title: "t", Class: agentjob.ClassBackground, Priority: 100}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	e := planetask.Event{Action: planetask.ActionUpdate, ItemID: "task-13", Comments: []string{"first", "second"}}
	if err := c.Apply(e); err != nil {
		t.Fatalf("Apply update: %v", err)
	}
	msgs, err := store.Messages(id)
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("message log = %d, want 2", len(msgs))
	}
	var text string
	if err := json.Unmarshal(msgs[0].Content, &text); err != nil || text != "first" {
		t.Errorf("first message wrong: %s (%v)", msgs[0].Content, err)
	}
	if msgs[0].Role != "user" {
		t.Errorf("role = %s, want user", msgs[0].Role)
	}
}

func TestApplyUpdateMissingJobLogs(t *testing.T) {
	c, _, _, _ := newTestConsumer(t)
	e := planetask.Event{Action: planetask.ActionUpdate, ItemID: "nope", Comments: []string{"x"}}
	if err := c.Apply(e); err != nil {
		t.Fatalf("update of a missing job must not fail: %v", err)
	}
}

func TestDecodeEnvelope(t *testing.T) {
	data, err := json.Marshal(planetask.Event{Action: planetask.ActionSchedule, ItemID: "i-1"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	body, err := json.Marshal(queue.Event{Kind: "plane", Subject: "i-1", State: "schedule", Data: m})
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	e, err := decode(body)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if e.Action != planetask.ActionSchedule || e.ItemID != "i-1" {
		t.Errorf("decoded = %+v", e)
	}
	if _, err := decode([]byte("not json")); err == nil {
		t.Error("decode of garbage must error")
	}
}

func TestUnknownActionAcks(t *testing.T) {
	c, _, _, _ := newTestConsumer(t)
	if err := c.Apply(planetask.Event{Action: planetask.Action("explode"), ItemID: "x"}); err != nil {
		t.Errorf("unknown action must ack (nil), got %v", err)
	}
}

// Compile-time: the run job's CreatedAt stamps a sane time.
var _ = time.Now

// TestApplyCreateExistingJobIDIsNoop (m9-2j, the consumer's dedupe layer —
// the third echo-guard layer): a create event for a job id that already
// exists is a no-op. Nothing is republished and the stored entry is not
// overwritten, so a re-published plan (catch-up, a repeat evaluation)
// cannot duplicate or rewrite the job.
func TestApplyCreateExistingJobIDIsNoop(t *testing.T) {
	c, store, pq, _ := newTestConsumer(t)
	id := "plane-plan_epic-item-5"
	if _, err := store.Ingest(agentjob.Spec{
		ID: id, Title: "original", Instructions: "original body",
		Class: agentjob.ClassBackground, Priority: 100,
	}); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	e := planetask.Event{Action: planetask.ActionCreate, ItemID: "item-5", Title: "republished", Description: "new body"}
	if err := c.Apply(e); err != nil {
		t.Fatalf("Apply create for an existing job id: %v", err)
	}
	if len(pq.msgs) != 0 {
		t.Errorf("plan publishes = %d, want 0 (a duplicate must not republish)", len(pq.msgs))
	}
	job, err := store.Get(id)
	if err != nil {
		t.Fatalf("get %s: %v", id, err)
	}
	if job.Title != "original" || job.Instructions != "original body" {
		t.Errorf("stored job = %+v, want the original entry untouched", job)
	}
}

// TestApplyScheduleRedeliveryIsNoop: the same schedule event delivered
// twice (a queue redelivery of the stable job id plane-run_task-<item>)
// publishes the lane exactly once; the in-flight entry stays as it is.
func TestApplyScheduleRedeliveryIsNoop(t *testing.T) {
	c, store, _, lq := newTestConsumer(t)
	e := planetask.Event{Action: planetask.ActionSchedule, ItemID: "task-14", Title: "Do the task", Model: "split-model"}
	if err := c.Apply(e); err != nil {
		t.Fatalf("first schedule: %v", err)
	}
	if err := c.Apply(e); err != nil {
		t.Fatalf("redelivered schedule: %v", err)
	}
	if len(lq.locs) != 1 {
		t.Errorf("lane publishes = %v, want exactly [cpu] (a redelivery must not republish)", lq.locs)
	}
	job, err := store.Get("plane-run_task-task-14")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if job.Status != agentjob.Ready {
		t.Errorf("status = %s, want ready", job.Status)
	}
}

type failFit struct{}

func (failFit) Readings(ctx context.Context) (fit.Readings, error) {
	return fit.Readings{}, io.ErrUnexpectedEOF
}

// TestShouldLogOncePerMinute (BOX-14): the limiter lets one line per key
// through per minute.
func TestShouldLogOncePerMinute(t *testing.T) {
	c := New(Config{Log: testLog()})
	if !c.shouldLog("a") || c.shouldLog("a") || !c.shouldLog("b") {
		t.Fatal("limiter: want first a, no second a, first b")
	}
	c.lastLogged["a"] = time.Now().Add(-2 * logEvery)
	if !c.shouldLog("a") {
		t.Fatal("limiter: a should log again after a minute")
	}
}

// TestPlaceUnreadableMemoryIsNotBlocked (BOX-14): a failed live reading is
// "unknown" — the card is placed, not blocked with the error.
func TestPlaceUnreadableMemoryIsNotBlocked(t *testing.T) {
	c := New(Config{Log: testLog(), Registry: testRegistry(), Fit: failFit{}})
	loc, reason := c.place(agentjob.Spec{WantModel: "split-model"})
	if reason != "" || loc == "" {
		t.Fatalf("place = %q, %q; want a location and no reason", loc, reason)
	}
}
