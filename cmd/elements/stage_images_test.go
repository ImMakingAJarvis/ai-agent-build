package elements

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

type imageCallRecord struct {
	capability string
	input      map[string]any
	refs       []string
	outDir     string
	wait       time.Duration
}

type fakeImagesCapability struct {
	calls  []imageCallRecord
	handle func(context.Context, string, map[string]any, []string, string, time.Duration) (*queue.Result, error)
}

func (f *fakeImagesCapability) Call(ctx context.Context, capability string, input map[string]any, refs []string, outDir string, wait time.Duration) (*queue.Result, error) {
	f.calls = append(f.calls, imageCallRecord{capability: capability, input: input, refs: refs, outDir: outDir, wait: wait})
	if f.handle != nil {
		return f.handle(ctx, capability, input, refs, outDir, wait)
	}
	return &queue.Result{Status: queue.ResultOK}, nil
}

type fakeImagesBrain struct {
	reports []ImageReport
	calls   int
}

func (f *fakeImagesBrain) AskJSON(_ context.Context, _, _ string, out any) error {
	if f.calls >= len(f.reports) {
		return fmt.Errorf("no fake image report for call %d", f.calls+1)
	}
	report := f.reports[f.calls]
	f.calls++
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func imagesTestEpisode(t *testing.T, slug string) *Episode {
	t.Helper()
	t.Setenv("ELEMENTS_DIR", t.TempDir())
	t.Setenv("ART_REFS_DIR", t.TempDir())
	e, err := OpenEpisode(slug)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func writeImagesJSON(t *testing.T, e *Episode, name string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.Path(name), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func imageGenerationRefs(input map[string]any) []string {
	refs, _ := input["refs"].([]string)
	return refs
}

func TestImages(t *testing.T) {
	t.Run("sheets scenes checks and retries", func(t *testing.T) {
		e := imagesTestEpisode(t, "demo")
		scenes := map[string]StoryboardScene{
			"01": {ImagePrompt: "Alice with a glass flask", People: []string{"Alice"}, Objects: []string{"glass flask"}},
			"02": {ImagePrompt: "Alice with a book", People: []string{"Alice"}, Objects: []string{"book"}},
		}
		credits := []Credit{{Key: "alice", Title: "File:Alice portrait", File: "refs/alice.jpg", Licence: "CC0"}}
		writeImagesJSON(t, e, "storyboard.json", scenes)
		writeImagesJSON(t, e, "credits.json", credits)
		if err := os.MkdirAll(e.Path("refs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.Path("refs", "alice.jpg"), []byte("portrait"), 0o644); err != nil {
			t.Fatal(err)
		}

		fake := &fakeImagesCapability{}
		generated := 0
		fake.handle = func(_ context.Context, capability string, input map[string]any, refs []string, outDir string, _ time.Duration) (*queue.Result, error) {
			switch capability {
			case "image.generate":
				generated++
				path := filepath.Join(outDir, fmt.Sprintf("generated-%d.png", generated))
				if err := os.MkdirAll(outDir, 0o755); err != nil {
					return nil, err
				}
				if err := os.WriteFile(path, []byte("png"), 0o644); err != nil {
					return nil, err
				}
				return &queue.Result{Status: queue.ResultOK, Artifacts: []string{path}}, nil
			case "image.describe":
				index := filepath.Join(outDir, "index.json")
				if err := os.MkdirAll(outDir, 0o755); err != nil {
					return nil, err
				}
				data, err := json.Marshal(map[string]any{"images": []any{map[string]any{"file": refs[0], "caption": "a lavender figure"}}})
				if err != nil {
					return nil, err
				}
				if err := os.WriteFile(index, data, 0o644); err != nil {
					return nil, err
				}
				return &queue.Result{Status: queue.ResultOK, Artifacts: []string{index}, Data: map[string]any{"index_file": index}}, nil
			default:
				return nil, fmt.Errorf("unexpected capability %s", capability)
			}
		}
		brain := &fakeImagesBrain{reports: []ImageReport{
			{SkinLavender: true, FacesSimple: true},
			{SkinLavender: true, FacesSimple: true, TextPresent: true},
			{SkinLavender: true, FacesSimple: true, TextPresent: true},
			{SkinLavender: true, FacesSimple: true, TextPresent: true},
		}}
		oldCaps, oldBrain := newImagesCaps, newImagesBrain
		t.Cleanup(func() { newImagesCaps, newImagesBrain = oldCaps, oldBrain })
		newImagesCaps = func(context.Context) (imageCapabilityCaller, error) { return fake, nil }
		newImagesBrain = func() imageBrain { return brain }

		if err := runImages(context.Background(), e); err != nil {
			t.Fatal(err)
		}

		var sheetCalls, scene01Calls, scene02Calls []imageCallRecord
		for _, call := range fake.calls {
			if call.capability != "image.generate" {
				continue
			}
			prompt := call.input["prompt"].(string)
			switch {
			case strings.Contains(prompt, "full-body character sheet"):
				sheetCalls = append(sheetCalls, call)
			case strings.Contains(prompt, "Alice with a glass flask"):
				scene01Calls = append(scene01Calls, call)
			case strings.Contains(prompt, "Alice with a book"):
				scene02Calls = append(scene02Calls, call)
			}
		}
		if len(sheetCalls) != 1 || len(scene01Calls) != 1 || len(scene02Calls) != 3 {
			t.Fatalf("generation calls: sheets=%d scene01=%d scene02=%d, want 1, 1, 3", len(sheetCalls), len(scene01Calls), len(scene02Calls))
		}
		sheet := sheetCalls[0].input
		if sheet["model"] != "klein" || sheet["size"] != "16x9" || sheet["seed"] != int64(700) {
			t.Errorf("sheet input = %+v", sheet)
		}
		if got := imageGenerationRefs(sheet); len(got) != 1 || got[0] != "el-demo-sheet-alice.jpg" {
			t.Errorf("sheet refs = %v, want staged portrait only", got)
		}
		if got := sheetCalls[0].input["prompt"]; got != StylePrompt("a full-body character sheet of Alice, standing, front view, wearing the clothes and holding the tools this person is known for: File:Alice portrait") {
			t.Errorf("sheet prompt = %q", got)
		}
		if got := scene01Calls[0].input["prompt"]; got != StylePrompt(scenes["01"].ImagePrompt) {
			t.Errorf("scene prompt = %q", got)
		}
		if scene01Calls[0].input["model"] != "klein" || scene01Calls[0].input["size"] != "16x9" || scene01Calls[0].input["seed"] != int64(1001) {
			t.Errorf("first scene input = %+v, want Klein 16x9 seed 1001", scene01Calls[0].input)
		}
		if got := imageGenerationRefs(scene01Calls[0].input); len(got) != 1 || got[0] != "el-demo-sheet-alice.png" {
			t.Errorf("scene refs = %v, want staged sheet only", got)
		}
		for _, ref := range imageGenerationRefs(scene01Calls[0].input) {
			if strings.HasSuffix(ref, ".jpg") {
				t.Errorf("scene used portrait ref %q", ref)
			}
		}
		wantSeeds := []int64{1002, 1201, 1202}
		for i, call := range scene02Calls {
			if call.input["seed"] != wantSeeds[i] {
				t.Errorf("scene02 attempt %d seed = %v, want %d", i, call.input["seed"], wantSeeds[i])
			}
		}

		for _, name := range []string{"01.png", "02.png", "sheet-alice.png"} {
			if !imageFileExists(e.Path("images", name)) {
				t.Errorf("missing generated image %s", name)
			}
		}
		if !imageFileExists(filepath.Join(os.Getenv("ART_REFS_DIR"), "el-demo-sheet-alice.png")) {
			t.Error("staged character-sheet PNG is missing")
		}
		flags, err := loadFlags(e)
		if err != nil {
			t.Fatal(err)
		}
		if len(flags) != 1 || flags[0].Scene != "02" || flags[0].Stage != "images" || !strings.Contains(flags[0].Message, "text") {
			t.Errorf("flags = %+v, want one text flag for scene 02", flags)
		}
		if brain.calls != 4 {
			t.Errorf("image checks = %d, want initial checks plus two retries", brain.calls)
		}
	})

	t.Run("non-OK generation includes worker error", func(t *testing.T) {
		e := imagesTestEpisode(t, "failed")
		writeImagesJSON(t, e, "storyboard.json", map[string]StoryboardScene{"01": {ImagePrompt: "a flask"}})
		writeImagesJSON(t, e, "credits.json", []Credit{})
		fake := &fakeImagesCapability{handle: func(context.Context, string, map[string]any, []string, string, time.Duration) (*queue.Result, error) {
			return &queue.Result{Status: queue.ResultError, Summary: "art unavailable", Error: "GPU window closed"}, nil
		}}
		oldCaps := newImagesCaps
		t.Cleanup(func() { newImagesCaps = oldCaps })
		newImagesCaps = func(context.Context) (imageCapabilityCaller, error) { return fake, nil }
		err := runImages(context.Background(), e)
		if err == nil || !strings.Contains(err.Error(), "art unavailable") || !strings.Contains(err.Error(), "GPU window closed") {
			t.Errorf("runImages error = %v, want Summary and Error", err)
		}
	})

	t.Run("missing object is named", func(t *testing.T) {
		report := ImageReport{SkinLavender: true, FacesSimple: true, MissingObjects: []string{"glass flask"}}
		if err := CheckImageReport(report); err == nil || !strings.Contains(err.Error(), "glass flask") {
			t.Errorf("CheckImageReport error = %v, want missing object name", err)
		}
	})

	t.Run("scene without a credit has no reference", func(t *testing.T) {
		e := imagesTestEpisode(t, "noref")
		scenes := map[string]StoryboardScene{"01": {ImagePrompt: "a flask", People: []string{"Nobody"}, Objects: []string{"flask"}}}
		writeImagesJSON(t, e, "storyboard.json", scenes)
		writeImagesJSON(t, e, "credits.json", []Credit{})
		fake := &fakeImagesCapability{}
		fake.handle = func(_ context.Context, capability string, _ map[string]any, _ []string, outDir string, _ time.Duration) (*queue.Result, error) {
			if capability == "image.generate" {
				path := filepath.Join(outDir, "generated.png")
				if err := os.MkdirAll(outDir, 0o755); err != nil {
					return nil, err
				}
				if err := os.WriteFile(path, []byte("png"), 0o644); err != nil {
					return nil, err
				}
				return &queue.Result{Status: queue.ResultOK, Artifacts: []string{path}}, nil
			}
			index := filepath.Join(outDir, "index.json")
			data := []byte(`{"images":[{"caption":"a flask"}]}`)
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(index, data, 0o644); err != nil {
				return nil, err
			}
			return &queue.Result{Status: queue.ResultOK, Artifacts: []string{index}, Data: map[string]any{"index_file": index}}, nil
		}
		brain := &fakeImagesBrain{reports: []ImageReport{{SkinLavender: true, FacesSimple: true}}}
		oldCaps, oldBrain := newImagesCaps, newImagesBrain
		t.Cleanup(func() { newImagesCaps, newImagesBrain = oldCaps, oldBrain })
		newImagesCaps = func(context.Context) (imageCapabilityCaller, error) { return fake, nil }
		newImagesBrain = func() imageBrain { return brain }
		if err := runImages(context.Background(), e); err != nil {
			t.Fatal(err)
		}
		if len(fake.calls) != 2 {
			t.Fatalf("calls = %d, want one generation and one description", len(fake.calls))
		}
		if got := imageGenerationRefs(fake.calls[0].input); len(got) != 0 {
			t.Errorf("scene refs = %v, want no reference", got)
		}
	})

	t.Run("output detection and cleaning", func(t *testing.T) {
		e := imagesTestEpisode(t, "output")
		writeImagesJSON(t, e, "storyboard.json", map[string]StoryboardScene{"01": {ImagePrompt: "a flask"}})
		if hasImages(e) {
			t.Fatal("hasImages accepted a missing scene image")
		}
		if err := os.MkdirAll(e.Path("images"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.Path("images", "01.png"), []byte("png"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !hasImages(e) {
			t.Fatal("hasImages rejected a complete scene")
		}
		cleanImages(e)
		if _, err := os.Stat(e.Path("images")); !os.IsNotExist(err) {
			t.Fatalf("cleanImages left images directory: %v", err)
		}
	})
}
