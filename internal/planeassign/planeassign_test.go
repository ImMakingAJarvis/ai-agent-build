package planeassign

import (
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/facts"
)

// want reads the shared facts the map is built from, so the test follows
// config/facts.yaml instead of repeating a value that has already gone stale
// once (specs/facts.md).
func want(t *testing.T, keys ...string) []string {
	t.Helper()
	f := facts.Default()
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		v, ok := f.Get(k)
		if !ok {
			t.Fatalf("fact %s is missing from config/facts.yaml", k)
		}
		out = append(out, v)
	}
	return out
}

func TestModelForEmail(t *testing.T) {
	local := want(t, "executor.local_email", "executor.local")
	localEmail, localModel := local[0], local[1]
	planner := want(t, "planner.default_email", "planner.default")
	plannerEmail, plannerModel := planner[0], planner[1]

	id, ok := ModelForEmail(localEmail)
	if !ok || id != localModel {
		t.Fatalf("local = %q %v, want %q", id, ok, localModel)
	}
	// The lookup is case- and space-insensitive on the address.
	if id, ok := ModelForEmail(" " + localEmail); !ok || id != localModel {
		t.Errorf("ModelForEmail(%q) = %q %v", localEmail, id, ok)
	}
	id, ok = ModelForEmail("jarvis-big-brain@nathan.homes")
	if !ok || id != "qwen3.8-flash-next" {
		t.Fatalf("big brain = %q %v", id, ok)
	}
	id, ok = ModelForEmail(plannerEmail)
	if !ok || id != plannerModel {
		t.Fatalf("default planner = %q %v, want %q", id, ok, plannerModel)
	}
	if _, ok := ModelForEmail("nathan219@gmail.com"); ok {
		t.Fatal("Nathan is not a model")
	}
}

func TestEmailForModel(t *testing.T) {
	local := want(t, "executor.local_email", "executor.local")
	localEmail, localModel := local[0], local[1]
	plannerEmail := want(t, "planner.default_email")[0]
	plannerModel := want(t, "planner.default")[0]
	for _, c := range []struct {
		modelID string
		want    string
	}{
		{"claude-sonnet-5-5", "sonnet-bot@nathan.homes"},
		{plannerModel, plannerEmail},
		{localModel, localEmail},
		{" qwen3.8-flash-next ", "jarvis-big-brain@nathan.homes"},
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

// An unreadable FACTS_FILE must not empty the map: facts.Default falls back
// to the copy embedded in the binary (specs/facts.md, Failure modes).
func TestUnreadableFactsFileFallsBack(t *testing.T) {
	t.Setenv(facts.EnvFile, "/nonexistent/facts.yaml")
	if got := LocalEmail(); got == "" {
		t.Error("LocalEmail() is empty; the embedded facts should have been used")
	}
	if got := PlannerEmail(); got == "" {
		t.Error("PlannerEmail() is empty; the embedded facts should have been used")
	}
}
