package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func httpRequest(mux http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func writeHTTPState(t *testing.T, slug, data string) {
	t.Helper()
	dir := filepath.Join(ElementsDir(), slug)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func installHTTPTestStages(t *testing.T) (<-chan struct{}, chan struct{}) {
	t.Helper()
	oldOrder := stageOrder
	oldRegistry := stageRegistry
	oldNotify := notifyFailure
	t.Cleanup(func() {
		stageOrder = oldOrder
		stageRegistry = oldRegistry
		notifyFailure = oldNotify
	})
	stageOrder = []string{
		"research", "script", "storyboard", "references", "voice",
		"images", "animate", "assemble", "publish",
	}
	stageRegistry = make(map[string]stage)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	for _, name := range stageOrder {
		name := name
		run := func(ctx context.Context, e *Episode) error {
			if name == "research" {
				once.Do(func() { close(started) })
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return os.WriteFile(e.Path(name+".out"), []byte(name), 0o644)
		}
		registerStage(name, run, func(e *Episode) bool {
			_, err := os.Stat(e.Path(name + ".out"))
			return err == nil
		}, func(e *Episode) {
			_ = os.Remove(e.Path(name + ".out"))
		})
	}
	return started, release
}

func waitForHTTPRun(t *testing.T, slug string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		e, err := OpenEpisode(slug)
		if err == nil && e.State.Stages["publish"] != nil && e.State.Stages["publish"].State == StageDone {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("episode run did not finish")
}

func TestHTTP(t *testing.T) {
	t.Setenv("ELEMENTS_DIR", t.TempDir())
	started, release := installHTTPTestStages(t)
	mux := newMux()

	t.Run("health and empty episode list", func(t *testing.T) {
		rec := httpRequest(mux, http.MethodGet, "/healthz")
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"ok":true}` {
			t.Fatalf("health = %d %s", rec.Code, rec.Body.String())
		}
		rec = httpRequest(mux, http.MethodGet, "/episodes")
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `[]` {
			t.Fatalf("empty episodes = %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("list sorted episodes with metadata and nine stages", func(t *testing.T) {
		writeHTTPState(t, "zeta", `{"slug":"zeta","title":"Zeta episode","stages":{"research":{"state":"done","error":""},"voice":{"state":"failed","error":"boom"}}}`)
		if err := os.WriteFile(filepath.Join(ElementsDir(), "zeta", "published.json"), []byte(`{"slug":"zeta","ready":true,"duration_s":12.5}`), 0o644); err != nil {
			t.Fatal(err)
		}
		writeHTTPState(t, "alpha", `{"slug":"alpha","title":"Alpha episode","stages":{}}`)
		if err := os.WriteFile(filepath.Join(ElementsDir(), "not-an-episode"), []byte("ignored"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(ElementsDir(), "no-state"), 0o755); err != nil {
			t.Fatal(err)
		}
		rec := httpRequest(mux, http.MethodGet, "/episodes")
		if rec.Code != http.StatusOK {
			t.Fatalf("list status = %d: %s", rec.Code, rec.Body.String())
		}
		var episodes []struct {
			Slug      string  `json:"slug"`
			Title     string  `json:"title"`
			DurationS float64 `json:"duration_s"`
			Published bool    `json:"published"`
			Stages    []struct {
				Name  string `json:"name"`
				State string `json:"state"`
				Error string `json:"error"`
			} `json:"stages"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &episodes); err != nil {
			t.Fatal(err)
		}
		if len(episodes) != 2 || episodes[0].Slug != "alpha" || episodes[1].Slug != "zeta" {
			t.Fatalf("episodes = %+v", episodes)
		}
		zeta := episodes[1]
		if zeta.Title != "Zeta episode" || zeta.DurationS != 12.5 || !zeta.Published {
			t.Fatalf("zeta metadata = %+v", zeta)
		}
		if len(zeta.Stages) != 9 {
			t.Fatalf("stage count = %d", len(zeta.Stages))
		}
		if zeta.Stages[0].Name != "research" || zeta.Stages[0].State != "done" || zeta.Stages[0].Error != "" {
			t.Fatalf("research stage = %+v", zeta.Stages[0])
		}
		if zeta.Stages[4].Name != "voice" || zeta.Stages[4].State != "failed" || zeta.Stages[4].Error != "boom" {
			t.Fatalf("voice stage = %+v", zeta.Stages[4])
		}
		if zeta.Stages[1].State != "pending" || zeta.Stages[1].Error != "" {
			t.Fatalf("missing stage = %+v", zeta.Stages[1])
		}
	})

	t.Run("run is asynchronous and concurrent run conflicts", func(t *testing.T) {
		if _, err := OpenEpisode("hydrogen"); err != nil {
			t.Fatal(err)
		}
		rec := httpRequest(mux, http.MethodPost, "/episodes/hydrogen/run")
		if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), "hydrogen") {
			t.Fatalf("run = %d %s", rec.Code, rec.Body.String())
		}
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("first stage did not start")
		}
		rec = httpRequest(mux, http.MethodPost, "/episodes/hydrogen/run")
		if rec.Code != http.StatusConflict {
			t.Fatalf("second run = %d %s", rec.Code, rec.Body.String())
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] == "" {
			t.Fatalf("conflict body = %s (%v)", rec.Body.String(), err)
		}
		close(release)
		waitForHTTPRun(t, "hydrogen")
	})

	t.Run("redo resets the selected stage and successors", func(t *testing.T) {
		e, err := OpenEpisode("redo")
		if err != nil {
			t.Fatal(err)
		}
		if err := e.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		rec := httpRequest(mux, http.MethodPost, "/episodes/redo/stages/voice/redo")
		if rec.Code != http.StatusOK {
			t.Fatalf("redo = %d %s", rec.Code, rec.Body.String())
		}
		var body struct {
			Stages []struct {
				Name  string `json:"name"`
				State string `json:"state"`
			} `json:"stages"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Stages) != 9 {
			t.Fatalf("redo stage count = %d", len(body.Stages))
		}
		for i, stage := range body.Stages {
			if i < 4 && stage.State != "done" {
				t.Fatalf("stage %s before voice = %s", stage.Name, stage.State)
			}
			if i >= 4 && stage.State != "pending" {
				t.Fatalf("stage %s after redo = %s", stage.Name, stage.State)
			}
		}
	})

	t.Run("invalid stage and slug are JSON errors", func(t *testing.T) {
		rec := httpRequest(mux, http.MethodPost, "/episodes/redo/stages/unknown/redo")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("unknown stage = %d %s", rec.Code, rec.Body.String())
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] == "" {
			t.Fatalf("unknown stage body = %s (%v)", rec.Body.String(), err)
		}
		rec = httpRequest(mux, http.MethodPost, "/episodes/bad..slug/run")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid slug = %d %s", rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] == "" {
			t.Fatalf("invalid slug body = %s (%v)", rec.Body.String(), err)
		}
	})
}
