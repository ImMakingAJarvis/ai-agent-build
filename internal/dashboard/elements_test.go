package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// elementsAPIRequest drives the real dashboard route table. A nil viewer is
// the auth-off owner; a member is injected just as requireLogin would do it.
func elementsAPIRequest(t *testing.T, s *Server, method, path, body string, viewer *users.User) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if viewer != nil {
		req = req.WithContext(context.WithValue(req.Context(), ctxUserKey{}, *viewer))
	}
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	return rec
}

func writeElementsTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestElementsAPI(t *testing.T) {
	s := testAuthServer(t)
	root := t.TempDir()
	t.Setenv("ELEMENTS_DIR", root)

	episode := filepath.Join(root, "hydrogen")
	stageNames := []string{"research", "script", "storyboard", "references", "voice", "images", "animate", "assemble", "publish"}
	stages := make(map[string]any, len(stageNames))
	for _, name := range stageNames {
		stages[name] = map[string]any{"state": "pending", "error": ""}
	}
	stages["research"] = map[string]any{"state": "done", "error": ""}
	state, err := json.Marshal(map[string]any{
		"slug": "hydrogen", "title": "Hydrogen", "stages": stages,
	})
	if err != nil {
		t.Fatal(err)
	}
	writeElementsTestFile(t, filepath.Join(episode, "state.json"), string(state))
	writeElementsTestFile(t, filepath.Join(episode, "published.json"), `{"ready":true,"duration_s":64.2}`)
	writeElementsTestFile(t, filepath.Join(episode, "flags.json"), `[{"scene":"01","stage":"voice","message":"too slow"}]`)
	writeElementsTestFile(t, filepath.Join(episode, "script.json"), `[{"id":"01","narration":"Hydrogen"}]`)
	writeElementsTestFile(t, filepath.Join(episode, "facts.json"), `[{"id":"f1","claim":"Hydrogen is an element"}]`)
	writeElementsTestFile(t, filepath.Join(episode, "credits.json"), `[]`)
	writeElementsTestFile(t, filepath.Join(episode, "poster.jpg"), "0123456789abcdef")

	voices := filepath.Join(root, "voices", "claudia")
	writeElementsTestFile(t, filepath.Join(voices, "voice-1.wav"), "voice-one")
	writeElementsTestFile(t, filepath.Join(voices, "voice-2.wav"), "voice-two")
	writeElementsTestFile(t, filepath.Join(voices, "voice-3.wav"), "voice-three")
	writeElementsTestFile(t, filepath.Join(voices, "claudia.wav"), "voice-one")

	rec := elementsAPIRequest(t, s, http.MethodGet, "/api/elements", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list code = %d, body = %s", rec.Code, rec.Body.String())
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
		Flags   []json.RawMessage `json:"flags"`
		Script  []json.RawMessage `json:"script"`
		Facts   []json.RawMessage `json:"facts"`
		Credits []json.RawMessage `json:"credits"`
		Voices  []struct {
			Candidate int    `json:"candidate"`
			File      string `json:"file"`
			InUse     bool   `json:"in_use"`
		} `json:"voices"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &episodes); err != nil {
		t.Fatalf("list is not a JSON array: %v; body = %s", err, rec.Body.String())
	}
	if len(episodes) != 1 {
		t.Fatalf("episodes = %d, want 1", len(episodes))
	}
	ep := episodes[0]
	if ep.Slug != "hydrogen" || ep.Title != "Hydrogen" || ep.DurationS != 64.2 || !ep.Published {
		t.Errorf("episode metadata = %+v", ep)
	}
	if len(ep.Stages) != 9 || ep.Stages[0].Name != "research" || ep.Stages[0].State != "done" || ep.Stages[0].Error != "" {
		t.Errorf("stages = %+v", ep.Stages)
	}
	if ep.Flags == nil || ep.Script == nil || ep.Facts == nil || ep.Credits == nil {
		t.Errorf("optional arrays must not be null: flags=%v script=%v facts=%v credits=%v", ep.Flags, ep.Script, ep.Facts, ep.Credits)
	}
	if len(ep.Voices) != 3 || ep.Voices[0].Candidate != 1 || ep.Voices[0].File != "voice-1.wav" || !ep.Voices[0].InUse {
		t.Errorf("voices = %+v", ep.Voices)
	}

	member := users.User{ID: "partner", Role: users.RoleMember}
	rec = elementsAPIRequest(t, s, http.MethodGet, "/api/elements", "", &member)
	if rec.Code != http.StatusForbidden {
		t.Errorf("member list code = %d, want 403", rec.Code)
	}
	s.authOn = true
	rec = httptest.NewRecorder()
	s.requireLogin(s.routes()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/elements", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous list code = %d, want 401", rec.Code)
	}
	s.authOn = false

	rec = elementsAPIRequest(t, s, http.MethodGet, "/api/elements/hydrogen/file/poster.jpg", "", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Accept-Ranges") != "bytes" || rec.Body.String() != "0123456789abcdef" {
		t.Errorf("file response code=%d ranges=%q body=%q", rec.Code, rec.Header().Get("Accept-Ranges"), rec.Body.String())
	}
	req := httptest.NewRequest(http.MethodGet, "/api/elements/hydrogen/file/poster.jpg", nil)
	req.Header.Set("Range", "bytes=0-9")
	rec = httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.Len() != 10 || rec.Body.String() != "0123456789" {
		t.Errorf("range response code=%d body=%q", rec.Code, rec.Body.String())
	}

	for _, path := range []string{
		"/api/elements/hydrogen/file/../state.json",
		"/api/elements/hydrogen/file/%2e%2e%2fstate.json",
	} {
		rec = elementsAPIRequest(t, s, http.MethodGet, path, "", nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("traversal %s code = %d, want 400 (body %s)", path, rec.Code, rec.Body.String())
		}
	}
	rec = elementsAPIRequest(t, s, http.MethodGet, "/api/elements/bad/name/file/poster.jpg", "", nil)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("slug containing slash code = %d, want 400", rec.Code)
	}

	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/episodes/hydrogen/run":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"status":"accepted"}`))
		case "/episodes/hydrogen/stages/script/redo":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"slug":"hydrogen"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		}
	}))
	t.Cleanup(fake.Close)
	t.Setenv("ELEMENTS_URL", fake.URL)
	rec = elementsAPIRequest(t, s, http.MethodPost, "/api/elements/hydrogen/run", "", nil)
	if rec.Code != http.StatusAccepted || rec.Body.String() != `{"status":"accepted"}` {
		t.Errorf("run proxy code=%d body=%q", rec.Code, rec.Body.String())
	}
	rec = elementsAPIRequest(t, s, http.MethodPost, "/api/elements/hydrogen/stages/script/redo", "", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"slug":"hydrogen"}` {
		t.Errorf("redo proxy code=%d body=%q", rec.Code, rec.Body.String())
	}

	rec = elementsAPIRequest(t, s, http.MethodPost, "/api/elements/hydrogen/voices/choose", `{"candidate":2}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("voice choose code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var choice struct {
		InUse int `json:"in_use"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &choice); err != nil || choice.InUse != 2 {
		t.Errorf("voice choice = %+v, err=%v", choice, err)
	}
	selected, err := os.ReadFile(filepath.Join(voices, "claudia.wav"))
	if err != nil || string(selected) != "voice-two" {
		t.Errorf("selected voice = %q, err=%v", selected, err)
	}
}
