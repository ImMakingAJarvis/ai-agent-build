package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

func TestEngineDownParks(t *testing.T) {
	cases := []struct {
		payload map[string]string
		want    int
	}{
		{nil, 0},
		{map[string]string{}, 0},
		{map[string]string{"engine_down_parks": "2"}, 2},
		{map[string]string{"engine_down_parks": "x"}, 0},
		{map[string]string{"engine_down_parks": "-1"}, 0},
	}
	for _, c := range cases {
		if got := engineDownParks(queue.Message{Payload: c.payload}); got != c.want {
			t.Errorf("engineDownParks(%v) = %d, want %d", c.payload, got, c.want)
		}
	}
}

func TestShouldParkEngineDown(t *testing.T) {
	connErr := errors.New(`GET /api/ps: Get "http://jarvis-engine:8080/api/ps": dial tcp 172.18.0.27:8080: connect: connection refused`)
	realErr := errors.New("model not in registry")
	cases := []struct {
		name    string
		err     error
		local   bool
		probeOK bool
		parks   int
		want    bool
	}{
		{"engine down after wait", connErr, true, false, 0, true},
		{"still under the cap", connErr, true, false, maxEngineDownParks - 1, true},
		{"cap reached", connErr, true, false, maxEngineDownParks, false},
		{"engine answered", connErr, true, true, 0, false},
		{"cloud planner", connErr, false, false, 0, false},
		{"not transient", realErr, true, false, 0, false},
		{"nil error", nil, true, false, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := shouldParkEngineDown(c.err, c.local, c.probeOK, c.parks); got != c.want {
				t.Errorf("shouldParkEngineDown() = %v, want %v", got, c.want)
			}
		})
	}
}

func TestReparkPlanJobValidation(t *testing.T) {
	// A nil broker or an unknown queue is refused before anything is
	// published, so the caller falls through to the failure path.
	msg := queue.Message{ID: "j1", Type: "background"}
	err := reparkPlanJob(nil, msg, 1)
	if err == nil || !strings.Contains(err.Error(), "no broker") {
		t.Errorf("reparkPlanJob(nil, ...) = %v, want a no-broker error", err)
	}
	bad := queue.Message{ID: "j2", Type: "nonsense"}
	err = reparkPlanJob(nil, bad, 1)
	if err == nil || !strings.Contains(err.Error(), "unknown queue") {
		t.Errorf("reparkPlanJob(bad type) = %v, want an unknown-queue error", err)
	}
}