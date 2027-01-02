package elements

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

type fakeStoryboardBrain struct {
	scenes  map[string]StoryboardScene
	calls   int
	systems []string
	users   []string
}

func (f *fakeStoryboardBrain) AskJSON(_ context.Context, system, user string, out any) error {
	f.calls++
	f.systems = append(f.systems, system)
	f.users = append(f.users, user)
	scenes, ok := out.(*map[string]StoryboardScene)
	if !ok {
		return fmt.Errorf("unexpected storyboard output type %T", out)
	}
	*scenes = f.scenes
	return nil
}

func storyboardTestScenes() map[string]StoryboardScene {
	scenes := make(map[string]StoryboardScene, 8)
	for i := 1; i <= 8; i++ {
		id := fmt.Sprintf("%02d", i)
		scenes[id] = StoryboardScene{
			ImagePrompt:  "a glass flask on a wooden bench",
			MotionPrompt: "the bubbles rise slowly; the camera pushes in gently",
			People:       []string{"Ada"},
			Objects:      []string{"glass flask", "wooden bench"},
		}
	}
	return scenes
}

func storyboardTestEpisode(t *testing.T) *Episode {
	t.Helper()
	t.Setenv("ELEMENTS_DIR", t.TempDir())
	e, err := OpenEpisode("hydrogen")
	if err != nil {
		t.Fatal(err)
	}
	script := make([]storyboardScriptScene, 8)
	for i := range script {
		script[i] = storyboardScriptScene{
			ID:        fmt.Sprintf("%02d", i+1),
			Narration: "A short narration line.",
			FactIDs:   []string{"f1"},
		}
	}
	scriptData, err := json.Marshal(script)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.Path("script.json"), scriptData, 0o644); err != nil {
		t.Fatal(err)
	}
	factsData, err := json.Marshal([]storyboardFact{{ID: "f1", Claim: "Hydrogen was discovered.", Year: 1766}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.Path("facts.json"), factsData, 0o644); err != nil {
		t.Fatal(err)
	}
	return e
}

func installStoryboardFake(t *testing.T, brain *fakeStoryboardBrain) {
	t.Helper()
	old := newStoryboardBrain
	t.Cleanup(func() { newStoryboardBrain = old })
	newStoryboardBrain = func() storyboardBrain { return brain }
}

func TestStoryboard(t *testing.T) {
	t.Run("validation rejects forbidden scene prompts", func(t *testing.T) {
		scenes := storyboardTestScenes()
		scene := scenes["01"]
		scene.ImagePrompt = "a sign with text on the bench"
		scenes["01"] = scene
		if err := validateStoryboard(scenes); err == nil || !strings.Contains(err.Error(), "storyboard: scene 01") {
			t.Fatalf("text prompt error = %v", err)
		}

		scenes = storyboardTestScenes()
		scene = scenes["01"]
		scene.ImagePrompt = "a man with a beard"
		scenes["01"] = scene
		if err := validateStoryboard(scenes); err == nil || !strings.Contains(err.Error(), "storyboard: scene 01") {
			t.Fatalf("style-check error = %v", err)
		}

		scenes = storyboardTestScenes()
		scene = scenes["01"]
		scene.MotionPrompt = "the bubbles rise and then the camera pushes in"
		scenes["01"] = scene
		if err := validateStoryboard(scenes); err == nil || !strings.Contains(err.Error(), "storyboard: scene 01") {
			t.Fatalf("motion error = %v", err)
		}
	})

	t.Run("validation rejects missing arrays and quoted strings", func(t *testing.T) {
		scenes := storyboardTestScenes()
		scene := scenes["01"]
		scene.People = nil
		scenes["01"] = scene
		if err := validateStoryboard(scenes); err == nil || !strings.Contains(err.Error(), "people") {
			t.Fatalf("missing people error = %v", err)
		}

		scenes = storyboardTestScenes()
		scene = scenes["01"]
		scene.Objects = nil
		scenes["01"] = scene
		if err := validateStoryboard(scenes); err == nil || !strings.Contains(err.Error(), "objects") {
			t.Fatalf("missing objects error = %v", err)
		}

		scenes = storyboardTestScenes()
		scene = scenes["01"]
		scene.ImagePrompt = "a sign saying \"hello\""
		scenes["01"] = scene
		if err := validateStoryboard(scenes); err == nil {
			t.Fatal("quoted string was accepted")
		}
	})

	t.Run("style prefix is not checked as scene content", func(t *testing.T) {
		scenes := storyboardTestScenes()
		scene := scenes["01"]
		scene.ImagePrompt = StylePrompt("a glass flask on a wooden bench")
		scenes["01"] = scene
		if err := validateStoryboard(scenes); err != nil {
			t.Fatalf("valid style-prefixed storyboard rejected: %v", err)
		}
	})

	t.Run("validation accepts eight well-formed scenes", func(t *testing.T) {
		if err := validateStoryboard(storyboardTestScenes()); err != nil {
			t.Fatalf("valid storyboard rejected: %v", err)
		}
	})

	t.Run("run loads inputs and writes the map", func(t *testing.T) {
		e := storyboardTestEpisode(t)
		brain := &fakeStoryboardBrain{scenes: storyboardTestScenes()}
		installStoryboardFake(t, brain)
		if err := runStoryboard(context.Background(), e); err != nil {
			t.Fatalf("runStoryboard: %v", err)
		}
		if brain.calls != 1 {
			t.Fatalf("brain calls = %d, want 1", brain.calls)
		}
		if brain.systems[0] != storyboardSystemPrompt {
			t.Fatalf("system prompt = %q", brain.systems[0])
		}
		if !strings.Contains(brain.users[0], "hydrogen") || !strings.Contains(brain.users[0], "f1") {
			t.Fatalf("user prompt does not contain the episode and facts: %q", brain.users[0])
		}
		data, err := os.ReadFile(e.Path("storyboard.json"))
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]StoryboardScene
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if len(got) != 8 || got["01"].ImagePrompt == "" {
			t.Fatalf("storyboard.json = %+v", got)
		}
		if !hasStoryboard(e) {
			t.Fatal("hasStoryboard did not recognize storyboard.json")
		}
		cleanStoryboard(e)
		if _, err := os.Stat(e.Path("storyboard.json")); !os.IsNotExist(err) {
			t.Fatalf("cleanStoryboard left storyboard.json: %v", err)
		}
	})
}
