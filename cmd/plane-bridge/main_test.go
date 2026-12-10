package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/planetask"
)

// fakePT records the events published through it and optionally fails.
type fakePT struct {
	err error
	got planetask.Event
}

func (f *fakePT) PublishPlaneTask(ctx context.Context, e planetask.Event) error {
	f.got = e
	return f.err
}

func TestQueueRelayNilFailsWithPublisherError(t *testing.T) {
	r := &queueRelay{}
	if err := r.PublishPlaneTask(context.Background(), planetask.Event{Action: planetask.ActionCreate}); err == nil {
		t.Fatal("expected error from empty relay")
	} else if !strings.Contains(err.Error(), "no planetask publisher") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestQueueRelaySwapsInPublisher(t *testing.T) {
	f := &fakePT{}
	r := &queueRelay{}
	r.set(f)

	e := planetask.Event{Action: planetask.ActionSchedule, ItemID: "wi-1"}
	if err := r.PublishPlaneTask(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if f.got.ItemID != "wi-1" || f.got.Action != planetask.ActionSchedule {
		t.Fatalf("fake got %+v", f.got)
	}

	// A swap replaces what publishes see next.
	r.set(&fakePT{err: errors.New("gone")})
	if err := r.PublishPlaneTask(context.Background(), e); err == nil || err.Error() != "gone" {
		t.Fatalf("expected the swapped-in error, got %v", err)
	}
}

func TestQueueRelayImplementsPlanetaskPublisher(t *testing.T) {
	var _ planetask.Publisher = (*queueRelay)(nil)
}