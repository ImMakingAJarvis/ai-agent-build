package planetask

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// stubPublisher records the queue.Events PublishPlaneTask would publish
// instead of sending them to a broker, so the routing-key shape is
// checked without one.
type stubPublisher struct{ got []queue.Event }

func (s *stubPublisher) Publish(ctx context.Context, e queue.Event) error {
	s.got = append(s.got, e)
	return nil
}

func TestPublishPlaneTaskRoutingKey(t *testing.T) {
	stub := &stubPublisher{}
	p := &QueuePublisher{events: stub}
	ctx := context.Background()

	item := "123e4567-e89b-12d3-a456-426614174000"
	if err := p.PublishPlaneTask(ctx, Event{Action: ActionSchedule, ItemID: item, At: time.Now().UTC()}); err != nil {
		t.Fatalf("PublishPlaneTask (item): %v", err)
	}
	if err := p.PublishPlaneTask(ctx, Event{Action: ActionCreate, PlanID: "plan-1", At: time.Now().UTC()}); err != nil {
		t.Fatalf("PublishPlaneTask (plan): %v", err)
	}
	if len(stub.got) != 2 {
		t.Fatalf("published %d events, want 2", len(stub.got))
	}

	want := "plane." + item + ".schedule"
	if got := stub.got[0].RoutingKey(); got != want {
		t.Errorf("item event routing key: %q, want %q", got, want)
	}
	if got := stub.got[1].RoutingKey(); got != "plane.plan.create" {
		t.Errorf("plan event routing key: %q, want %q", got, "plane.plan.create")
	}

	// The segments the key is built from.
	if stub.got[0].Kind != "plane" || stub.got[0].Subject != item || stub.got[0].State != "schedule" {
		t.Errorf("item event kind/subject/state: %q/%q/%q", stub.got[0].Kind, stub.got[0].Subject, stub.got[0].State)
	}
	if stub.got[1].Kind != "plane" || stub.got[1].Subject != "plan" || stub.got[1].State != "create" {
		t.Errorf("plan event kind/subject/state: %q/%q/%q", stub.got[1].Kind, stub.got[1].Subject, stub.got[1].State)
	}
}

func TestEventJSONRoundTripsIntoData(t *testing.T) {
	orig := Event{
		Action:      ActionUpdate,
		ItemID:      "item-1",
		PlanID:      "plan-1",
		EpicID:      "epic-1",
		Title:       "title",
		Description: "description",
		Model:       "jarvis-brain",
		Comments:    []string{"one", "two"},
		At:          time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC),
	}
	stub := &stubPublisher{}
	p := &QueuePublisher{events: stub}
	if err := p.PublishPlaneTask(context.Background(), orig); err != nil {
		t.Fatalf("PublishPlaneTask: %v", err)
	}

	// The full queue event body round-trips through JSON.
	b, err := json.Marshal(stub.got[0])
	if err != nil {
		t.Fatalf("marshal queue.Event: %v", err)
	}
	var back queue.Event
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatalf("unmarshal queue.Event: %v", err)
	}
	// Data is the event's JSON: re-encoding it yields the original
	// planetask.Event.
	db, err := json.Marshal(back.Data)
	if err != nil {
		t.Fatalf("marshal Data: %v", err)
	}
	var got Event
	if err := json.Unmarshal(db, &got); err != nil {
		t.Fatalf("unmarshal Event from Data: %v", err)
	}
	if got.Action != orig.Action || got.ItemID != orig.ItemID || got.PlanID != orig.PlanID ||
		got.EpicID != orig.EpicID || got.Title != orig.Title || got.Description != orig.Description ||
		got.Model != orig.Model {
		t.Errorf("round trip mismatch: %+v, want %+v", got, orig)
	}
	if !reflect.DeepEqual(got.Comments, orig.Comments) {
		t.Errorf("comments: %v, want %v", got.Comments, orig.Comments)
	}
	if !got.At.Equal(orig.At) {
		t.Errorf("at: %v, want %v", got.At, orig.At)
	}
}

func TestPublishPlaneTaskStampsZeroAt(t *testing.T) {
	stub := &stubPublisher{}
	p := &QueuePublisher{events: stub}
	before := time.Now().UTC()
	if err := p.PublishPlaneTask(context.Background(), Event{Action: ActionCancel, ItemID: "item-2"}); err != nil {
		t.Fatalf("PublishPlaneTask: %v", err)
	}
	b, err := json.Marshal(stub.got[0].Data)
	if err != nil {
		t.Fatalf("marshal Data: %v", err)
	}
	var got Event
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal Event: %v", err)
	}
	if got.At.IsZero() || got.At.Before(before) || got.At.After(time.Now().UTC()) {
		t.Errorf("zero At not stamped with now: %v (before %v)", got.At, before)
	}
}
