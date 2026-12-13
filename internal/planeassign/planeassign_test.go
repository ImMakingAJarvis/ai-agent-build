package planeassign

import "testing"

func TestModelForEmail(t *testing.T) {
	id, ok := ModelForEmail("Jarvis-Bot2@nathan.homes")
	if !ok || id != "qwen4-35b-a3b" {
		t.Fatalf("qwen = %q %v", id, ok)
	}
	id, ok = ModelForEmail("jarvis-big-brain@nathan.homes")
	if !ok || id != "qwen3.8-flash-next" {
		t.Fatalf("big brain = %q %v", id, ok)
	}
	id, ok = ModelForEmail(DefaultPlannerEmail)
	if !ok || id != "claude-opus-5-5" {
		t.Fatalf("default planner = %q %v, want claude-opus-5-5", id, ok)
	}
	if _, ok := ModelForEmail("nathan219@gmail.com"); ok {
		t.Fatal("Nathan is not a model")
	}
}
