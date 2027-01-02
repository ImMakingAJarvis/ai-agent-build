package elements

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

type animateCallRecord struct {
	capability string
	input      map[string]any
	refs       []string
	outDir     string
	wait       time.Duration
}

type fakeAnimateCaps struct {
	calls  []animateCallRecord
	handle func(context.Context, string, map[string]any, []string, string, time.Duration) (*queue.Result, error)
}

func (f *fakeAnimateCaps) Call(
	ctx context.Context,
	capability string,
	input map[string]any,
	refs []string,
	outDir string,
	wait time.Duration,
) (*queue.Result, error) {
	f.calls = append(f.calls, animateCallRecord{
		capability: capability,
		input:      input,
		refs:       refs,
		outDir:     outDir,
		wait:       wait,
	})
	if f.handle != nil {
		return f.handle(ctx, capability, input, refs, outDir, wait)
	}
	return nil, errors.New("unexpected capability call")
}

func animateTestEpisode(t *testing.T, slug string, scenes map[string]any) *Episode {
	t.Helper()
	t.Setenv("ELEMENTS_DIR", t.TempDir())
	e, err := OpenEpisode(slug)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(scenes)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.Path("storyboard.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return e
}

func installAnimateFake(t *testing.T, fake *fakeAnimateCaps) {
	t.Helper()
	old := newAnimateCaps
	t.Cleanup(func() { newAnimateCaps = old })
	newAnimateCaps = func(context.Context) (animateCapabilityCaller, error) { return fake, nil }
}

func TestAnimate(t *testing.T) {
	t.Run("one batch skips existing clips and copies results", func(t *testing.T) {
		e := animateTestEpisode(t, "animate", map[string]any{
			"01": map[string]any{"motion_prompt": "bubbles rise"},
			"02": map[string]any{"motion_prompt": "camera turns"},
			"03": map[string]any{"motion_prompt": "flask glows"},
		})
		for _, id := range []string{"01", "02", "03"} {
			if err := os.MkdirAll(e.Path("images"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(e.Path("images", id+".png"), []byte("image"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(e.Path("clips"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.Path("clips", "02.mp4"), []byte("existing"), 0o644); err != nil {
			t.Fatal(err)
		}

		fake := &fakeAnimateCaps{}
		fake.handle = func(_ context.Context, _ string, _ map[string]any, _ []string, outDir string, _ time.Duration) (*queue.Result, error) {
			artifacts := make([]string, 0, 2)
			for _, id := range []string{"01", "03"} {
				path := filepath.Join(outDir, id+".mp4")
				if err := os.WriteFile(path, []byte("video-"+id), 0o644); err != nil {
					return nil, err
				}
				artifacts = append(artifacts, path)
			}
			return &queue.Result{
				Status:    queue.ResultOK,
				Artifacts: artifacts,
				Data: map[string]any{
					"count":   2,
					"seconds": map[string]float64{"01": 12.4, "03": 8.6},
				},
			}, nil
		}
		installAnimateFake(t, fake)
		var logs bytes.Buffer
		oldLogOutput := log.Writer()
		log.SetOutput(&logs)
		t.Cleanup(func() { log.SetOutput(oldLogOutput) })

		if err := runAnimate(context.Background(), e); err != nil {
			t.Fatalf("runAnimate: %v", err)
		}
		if len(fake.calls) != 1 {
			t.Fatalf("capability calls = %d, want 1", len(fake.calls))
		}
		call := fake.calls[0]
		if call.capability != "video.animate" || call.wait != 100*time.Minute || call.outDir != e.Path("clips") || call.refs != nil {
			t.Errorf("call = %+v", call)
		}
		clips, ok := call.input["clips"].([]map[string]any)
		if !ok || len(clips) != 2 {
			t.Fatalf("clips = %#v, want two pending clips", call.input["clips"])
		}
		for i, id := range []string{"01", "03"} {
			clip := clips[i]
			if clip["id"] != id || clip["image"] != e.Path("images", id+".png") || clip["prompt"] == "" {
				t.Errorf("clip %d = %#v", i, clip)
			}
			wantSeed := int64(1000 + 100*(map[string]int{"01": 1, "03": 3}[id]))
			if clip["seed"] != wantSeed {
				t.Errorf("clip %s seed = %#v, want %d", id, clip["seed"], wantSeed)
			}
		}
		if clips[0]["prompt"] != "bubbles rise" || clips[1]["prompt"] != "flask glows" {
			t.Errorf("clip prompts = %#v", clips)
		}
		for _, id := range []string{"01", "02", "03"} {
			if _, err := os.Stat(e.Path("clips", id+".mp4")); err != nil {
				t.Errorf("clip %s: %v", id, err)
			}
		}
		for _, want := range []string{"animate: 01 finished (12s)", "animate: 03 finished (9s)"} {
			if !strings.Contains(logs.String(), want) {
				t.Errorf("log output %q does not contain %q", logs.String(), want)
			}
		}
	})

	t.Run("missing image names the file", func(t *testing.T) {
		e := animateTestEpisode(t, "missing-image", map[string]any{
			"01": map[string]any{"motion_prompt": "bubbles rise"},
		})
		fake := &fakeAnimateCaps{}
		installAnimateFake(t, fake)
		err := runAnimate(context.Background(), e)
		want := "animate: missing image " + e.Path("images", "01.png") + " — run the images stage"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		if len(fake.calls) != 0 {
			t.Fatalf("capability calls = %d, want 0", len(fake.calls))
		}
	})

	t.Run("non-OK result includes summary and error", func(t *testing.T) {
		e := animateTestEpisode(t, "failed-animate", map[string]any{
			"01": map[string]any{"motion_prompt": "bubbles rise"},
		})
		if err := os.MkdirAll(e.Path("images"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.Path("images", "01.png"), []byte("image"), 0o644); err != nil {
			t.Fatal(err)
		}
		fake := &fakeAnimateCaps{handle: func(context.Context, string, map[string]any, []string, string, time.Duration) (*queue.Result, error) {
			return &queue.Result{Status: queue.ResultError, Summary: "GPU unavailable", Error: "window closed"}, nil
		}}
		installAnimateFake(t, fake)
		err := runAnimate(context.Background(), e)
		if err == nil || !strings.Contains(err.Error(), "GPU unavailable") || !strings.Contains(err.Error(), "window closed") {
			t.Fatalf("error = %v, want Summary and Error", err)
		}
	})

	t.Run("written clips survive an error and skip the next run", func(t *testing.T) {
		e := animateTestEpisode(t, "resume-animate", map[string]any{
			"01": map[string]any{"motion_prompt": "bubbles rise"},
		})
		if err := os.MkdirAll(e.Path("images"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.Path("images", "01.png"), []byte("image"), 0o644); err != nil {
			t.Fatal(err)
		}
		fake := &fakeAnimateCaps{handle: func(_ context.Context, _ string, _ map[string]any, _ []string, outDir string, _ time.Duration) (*queue.Result, error) {
			if err := os.WriteFile(filepath.Join(outDir, "01.mp4"), []byte("partial"), 0o644); err != nil {
				return nil, err
			}
			return &queue.Result{Status: queue.ResultError, Summary: "interrupted", Error: "worker stopped"}, nil
		}}
		installAnimateFake(t, fake)
		if err := runAnimate(context.Background(), e); err == nil {
			t.Fatal("runAnimate accepted a non-OK Result")
		}
		if _, err := os.Stat(e.Path("clips", "01.mp4")); err != nil {
			t.Fatalf("written clip did not survive: %v", err)
		}
		if err := runAnimate(context.Background(), e); err != nil {
			t.Fatalf("resume run: %v", err)
		}
		if len(fake.calls) != 1 {
			t.Fatalf("resume submitted another request; calls = %d", len(fake.calls))
		}
	})

	t.Run("output detection and cleaning", func(t *testing.T) {
		e := animateTestEpisode(t, "animate-output", map[string]any{
			"01": map[string]any{"motion_prompt": "bubbles rise"},
			"02": map[string]any{"motion_prompt": "camera turns"},
		})
		if hasClips(e) {
			t.Fatal("hasClips accepted a missing clip")
		}
		if err := os.MkdirAll(e.Path("clips"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"01", "02"} {
			if err := os.WriteFile(e.Path("clips", id+".mp4"), []byte("video"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if !hasClips(e) {
			t.Fatal("hasClips rejected a complete episode")
		}
		cleanClips(e)
		if _, err := os.Stat(e.Path("clips")); !os.IsNotExist(err) {
			t.Fatalf("cleanClips left clips directory: %v", err)
		}
	})
}
