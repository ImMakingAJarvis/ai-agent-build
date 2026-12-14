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
	if !ok || id != "qwen4-35b-a3b" {
		t.Fatalf("default planner = %q %v, want qwen4-35b-a3b (local)", id, ok)
	}
	if _, ok := ModelForEmail("nathan219@gmail.com"); ok {
		t.Fatal("Nathan is not a model")
	}
}

func TestEmailForModel(t *testing.T) {
	for _, c := range []struct {
		modelID string
		want    string
	}{
		{"claude-sonnet-5-5", "sonnet-bot@nathan.homes"},
		{"claude-opus-5-5", "opus-bot@nathan.homes"},
		{"qwen4-35b-a3b", QwenEmail},
		{" qwen4-35b-a3b ", QwenEmail},
		{"CLAUDE-SONNET-5-5", "sonnet-bot@nathan.homes"},
	} {
		got, ok := EmailForModel(c.modelID)
		if !ok || got != c.want {
			t.Errorf("EmailForModel(%q) = %q %v, want %q true", c.modelID, got, ok, c.want)
		}
	}
	if got, ok := EmailForModel("gpt-5"); ok || got != "" {
		t.Errorf("EmailForModel(gpt-5) = %q %v, want empty false", got, ok)
	}
}
