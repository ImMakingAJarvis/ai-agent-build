package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// settingsRegistry writes a small model registry to a temp file and
// returns its path: an enabled planner+executor model, an enabled
// executor-only model and a disabled model. The Server's modelsPath is
// pointed at it so the settings PUT validates against known content.
func settingsRegistry(t *testing.T, s *Server) {
	t.Helper()
	doc := `models:
  - id: plan-full
    display_name: Plan Full
    location: cloud
    engine: anthropic
    endpoint: https://example.test/v1
    roles: [planner, executor]
    context_tokens: 1024
    vram_gb: 0
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 0
    enabled: true
    home_location: cloud
    fallback_location: none
  - id: exec-only
    display_name: Exec Only
    location: local
    engine: ollama
    endpoint: http://localhost:11434/v1
    roles: [executor]
    context_tokens: 1024
    vram_gb: 4
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 0
    enabled: true
    home_location: gpu
    fallback_location: cpu
  - id: off-model
    display_name: Off Model
    location: local
    engine: ollama
    endpoint: http://localhost:11434/v1
    roles: [planner, executor]
    context_tokens: 1024
    vram_gb: 4
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 0
    enabled: false
    home_location: gpu
    fallback_location: cpu
`
	path := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	s.modelsPath = path
}

func settingsRequest(method, body string) *http.Request {
	req := httptest.NewRequest(method, "/api/settings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestSettingsGetMissingFileReturnsDefault(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)

	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, settingsRequest("GET", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var got settings.Settings
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, settings.Default()) {
		t.Fatalf("GET = %+v, want Default %+v", got, settings.Default())
	}
	// Nothing was written: a GET must not create the file.
	if _, err := os.Stat(s.settingsPath); !os.IsNotExist(err) {
		t.Fatalf("GET created %s (err %v)", s.settingsPath, err)
	}
}

func TestSettingsPutSavesAndReturns(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)

	body := `{"default_planner":"plan-full","default_executor":"exec-only",` +
		`"cloud_executor":"plan-full","cloud_tags":["benchmark"],"planner_effort":"low"}`
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, settingsRequest("PUT", body))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var got settings.Settings
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := settings.Settings{
		DefaultPlanner:  "plan-full",
		DefaultExecutor: "exec-only",
		CloudExecutor:   "plan-full",
		CloudTags:       []string{"benchmark"},
		PlannerEffort:   "low",
		// Omitted from the body: the error-queue keys keep their defaults.
		ErrorFixer:        "claude-opus-5-5",
		ErrorWaitMinutes:  120,
		ErrorQueueEnabled: true,
		GPUPriority:       settings.Default().GPUPriority,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PUT response = %+v, want %+v", got, want)
	}

	// The file is on disk and a subsequent GET returns the same document.
	st, err := settings.Load(s.settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(st, want) {
		t.Fatalf("stored = %+v, want %+v", st, want)
	}
	w2 := httptest.NewRecorder()
	s.routes().ServeHTTP(w2, settingsRequest("GET", ""))
	var got2 settings.Settings
	if err := json.Unmarshal(w2.Body.Bytes(), &got2); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got2, want) {
		t.Fatalf("GET after PUT = %+v, want %+v", got2, want)
	}
}

// TestSettingsPutUsersRoundTrip: the /settings per-user form posts a
// "users" map (mu-8); the PUT stores it verbatim and a later GET returns
// it. Override ids need not exist in users.json — the two stores are
// independent.
func TestSettingsPutUsersRoundTrip(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)

	body := `{"default_planner":"plan-full","default_executor":"exec-only",` +
		`"cloud_executor":"plan-full","planner_effort":"high",` +
		`"users":{"partner":{"priority":200,"can_preempt_gpu":true},` +
		`"ghost":{"can_preempt_gpu":false}}}`
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, settingsRequest("PUT", body))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	st, err := settings.Load(s.settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	ov, ok := st.Users["partner"]
	if !ok || ov.Priority == nil || *ov.Priority != 200 || ov.CanPreemptGPU == nil || !*ov.CanPreemptGPU {
		t.Fatalf("stored users[partner] = %+v, want priority 200 + can_preempt_gpu", ov)
	}
	ov, ok = st.Users["ghost"]
	if !ok || ov.Priority != nil || ov.CanPreemptGPU == nil || *ov.CanPreemptGPU {
		t.Fatalf("stored users[ghost] = %+v, want only can_preempt_gpu=false", ov)
	}
	if len(st.Users) != 2 {
		t.Fatalf("stored users = %+v, want exactly the two posted ids", st.Users)
	}

	w2 := httptest.NewRecorder()
	s.routes().ServeHTTP(w2, settingsRequest("GET", ""))
	var got settings.Settings
	if err := json.Unmarshal(w2.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Users, st.Users) {
		t.Fatalf("GET after PUT = %+v, want %+v", got.Users, st.Users)
	}
}

func TestSettingsPutValidationRejections(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string // substring the 400 must carry
	}{
		{
			name: "unknown executor id",
			body: `{"default_planner":"plan-full","default_executor":"no-such-model",` +
				`"cloud_executor":"plan-full","planner_effort":"high"}`,
			want: `default_executor "no-such-model" is not a registry model id`,
		},
		{
			name: "planner id without the planner role",
			body: `{"default_planner":"exec-only","default_executor":"exec-only",` +
				`"cloud_executor":"plan-full","planner_effort":"high"}`,
			want: `default_planner "exec-only" does not have the planner role`,
		},
		{
			name: "disabled model",
			body: `{"default_planner":"off-model","default_executor":"exec-only",` +
				`"cloud_executor":"plan-full","planner_effort":"high"}`,
			want: `default_planner "off-model" is disabled`,
		},
		{
			name: "bad effort",
			body: `{"default_planner":"plan-full","default_executor":"exec-only",` +
				`"cloud_executor":"plan-full","planner_effort":"ultra"}`,
			want: `planner_effort "ultra"`,
		},
		{
			name: "invalid JSON",
			body: `not json`,
			want: `invalid JSON body`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t)
			settingsRegistry(t, s)
			w := httptest.NewRecorder()
			s.routes().ServeHTTP(w, settingsRequest("PUT", tc.body))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), tc.want) {
				t.Fatalf("body = %q, want it to contain %q", w.Body.String(), tc.want)
			}
			// A rejected PUT leaves no file behind.
			if _, err := os.Stat(s.settingsPath); !os.IsNotExist(err) {
				t.Fatalf("rejected PUT created %s", s.settingsPath)
			}
		})
	}
}

func TestSettingsPutUnreadableRegistryIs500(t *testing.T) {
	s := newTestServer(t)
	s.modelsPath = filepath.Join(t.TempDir(), "missing", "models.yaml")
	body := `{"default_planner":"plan-full","default_executor":"exec-only",` +
		`"cloud_executor":"plan-full","planner_effort":"high"}`
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, settingsRequest("PUT", body))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "model registry unavailable") {
		t.Fatalf("body = %q", w.Body.String())
	}
}
