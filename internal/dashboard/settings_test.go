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
		ErrorFixer:        "mistral-5-nano",
		ErrorWaitMinutes:  120,
		ErrorQueueEnabled: true,
		GPUPriority:       settings.Default().GPUPriority,
		Infra:             settings.Default().Infra,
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

// TestSettingsPageRendersErrorsSection checks the eq-2 "Errors" section:
// a fixer dropdown (enabled executor models plus the cloud drivers), a
// wait-minutes box preselected to the saved value, and the enabled
// checkbox checked for the default. The dropdown must offer the executor
// models and the cloud models even when a cloud model (claude-opus-5-5,
// the default fixer) is planner-only, and must not offer a disabled one.
func TestSettingsPageRendersErrorsSection(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)

	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/settings", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	body := w.Body.String()

	// The fixer select is present, preselected to the default fixer, and
	// lists the enabled executor model and the cloud models.
	if !strings.Contains(body, `name="error_fixer"`) {
		t.Fatalf("no error_fixer select in page")
	}
	if !strings.Contains(body, `value="exec-only"`) {
		t.Errorf("fixer dropdown missing the executor model exec-only")
	}
	// mistral-5-nano (the local brain, the ladder's bottom rung) is the
	// default fixer; withCurrent appends it (it is not in the tiny test
	// registry) so the selected value round-trips.
	if !strings.Contains(body, `mistral-5-nano`) {
		t.Errorf("fixer dropdown missing the current default mistral-5-nano")
	}
	// off-model is disabled and must not be offered as a fixer.
	if strings.Contains(body, `value="off-model"`) {
		t.Errorf("fixer dropdown offers the disabled off-model")
	}

	// The wait-minutes box is present, typed number, bounded, and shows the
	// default (120) since no settings file exists yet.
	if !strings.Contains(body, `name="error_wait_minutes"`) {
		t.Fatalf("no error_wait_minutes box in page")
	}
	if !strings.Contains(body, `value="120"`) {
		t.Errorf("wait-minutes box not preselected to the default 120")
	}
	if !strings.Contains(body, `min="5"`) || !strings.Contains(body, `max="1440"`) {
		t.Errorf("wait-minutes box missing the 5..1440 bounds")
	}

	// The enabled checkbox is present and checked for the default (true).
	if !strings.Contains(body, `name="error_queue_enabled"`) {
		t.Fatalf("no error_queue_enabled checkbox in page")
	}
	if !strings.Contains(body, `checked`) {
		t.Errorf("error_queue_enabled checkbox not checked for the default true")
	}
}

// TestSettingsPagePreselectsSavedErrors checks that a saved error-queue
// document is reflected on the page: a non-default fixer selected, the
// saved wait minutes, and an unchecked box when the queue is disabled.
func TestSettingsPagePreselectsSavedErrors(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)
	st := settings.Default()
	st.ErrorFixer = "exec-only"
	st.ErrorWaitMinutes = 45
	st.ErrorQueueEnabled = false
	if err := settings.Save(s.settingsPath, st); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/settings", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	body := w.Body.String()

	if !strings.Contains(body, `<option value="exec-only" selected>`) {
		t.Errorf("saved fixer exec-only not selected:\n%s", snippet(body, "error_fixer"))
	}
	if !strings.Contains(body, `value="45"`) {
		t.Errorf("saved wait minutes 45 not shown")
	}
	// The enabled box must NOT be checked when the queue is disabled.
	if strings.Contains(snippet(body, "error_queue_enabled"), "checked") {
		t.Errorf("error_queue_enabled checkbox checked despite saved false")
	}
}

// snippet returns a window of s around the first occurrence of needle, for
// readable test failures.
func snippet(s, needle string) string {
	i := strings.Index(s, needle)
	if i < 0 {
		return "(needle not found)"
	}
	lo := i - 80
	if lo < 0 {
		lo = 0
	}
	hi := i + 200
	if hi > len(s) {
		hi = len(s)
	}
	return s[lo:hi]
}

// TestSettingsPutErrorQueueRoundTrip checks the error-queue keys survive a
// PUT→GET cycle and are validated: an out-of-range wait is a 400, and an
// omitted key keeps its default.
func TestSettingsPutErrorQueueRoundTrip(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)

	body := `{"default_planner":"plan-full","default_executor":"exec-only",` +
		`"cloud_executor":"plan-full","planner_effort":"high",` +
		`"error_fixer":"exec-only","error_wait_minutes":30,"error_queue_enabled":false}`
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, settingsRequest("PUT", body))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var got settings.Settings
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ErrorFixer != "exec-only" || got.ErrorWaitMinutes != 30 || got.ErrorQueueEnabled {
		t.Fatalf("PUT response error keys = %+v", got)
	}

	// An out-of-range wait minutes is rejected with a 400.
	bad := `{"default_planner":"plan-full","default_executor":"exec-only",` +
		`"cloud_executor":"plan-full","planner_effort":"high","error_wait_minutes":4}`
	w2 := httptest.NewRecorder()
	s.routes().ServeHTTP(w2, settingsRequest("PUT", bad))
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("out-of-range wait status = %d, body %s", w2.Code, w2.Body.String())
	}
	if !strings.Contains(w2.Body.String(), "error_wait_minutes") {
		t.Errorf("400 body = %q, want it to name error_wait_minutes", w2.Body.String())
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

// TestSettingsPutPreservesStoredPlugins: the main settings form never
// sends "plugins" (the per-plugin switches live on their own page), so a
// PUT of that form must not wipe the stored plugin config — the handler
// carries the stored Plugins map into the decoded document before Save.
// Everything else in the body still updates as before.
func TestSettingsPutPreservesStoredPlugins(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)

	st := settings.Default()
	st.DefaultPlanner = "plan-full"
	st.DefaultExecutor = "exec-only"
	off := false
	st.SetPlugin("echo", &off, map[string]any{"limit": 3.0})
	on := true
	st.SetPlugin("photo", &on, nil)
	if err := settings.Save(s.settingsPath, st); err != nil {
		t.Fatal(err)
	}

	// A main-form PUT: no "plugins" key in the body at all.
	body := `{"default_planner":"plan-full","default_executor":"exec-only",` +
		`"cloud_executor":"plan-full","planner_effort":"high"}`
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, settingsRequest("PUT", body))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}

	saved, err := settings.Load(s.settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if saved.PlannerEffort != "high" {
		t.Errorf("planner_effort = %q, want the PUT value %q", saved.PlannerEffort, "high")
	}
	if len(saved.Plugins) != 2 {
		t.Fatalf("stored plugins = %+v, want the two stored entries preserved", saved.Plugins)
	}
	if got := saved.Plugins["echo"]; got.Enabled == nil || *got.Enabled || got.Values["limit"] != 3.0 {
		t.Errorf("plugins[echo] = %+v, want enabled=false limit=3 preserved", got)
	}
	if got := saved.Plugins["photo"]; got.Enabled == nil || !*got.Enabled {
		t.Errorf("plugins[photo] = %+v, want enabled=true preserved", got)
	}

	// A later GET returns the preserved plugins too.
	w2 := httptest.NewRecorder()
	s.routes().ServeHTTP(w2, settingsRequest("GET", ""))
	var got settings.Settings
	if err := json.Unmarshal(w2.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Plugins, saved.Plugins) {
		t.Fatalf("GET after PUT plugins = %+v, want %+v", got.Plugins, saved.Plugins)
	}
}

// TestSettingsPutKeepsOmittedKeys checks a partial PUT does not reset the
// keys the body omits: the PUT decodes onto the stored settings, so a form
// that only edits one field leaves the rest as they were saved.
func TestSettingsPutKeepsOmittedKeys(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)

	stored := settings.Default()
	stored.DefaultPlanner = "plan-full"
	stored.DefaultExecutor = "exec-only"
	stored.CloudExecutor = "plan-full"
	stored.ErrorFixer = "exec-only"
	stored.ErrorWaitMinutes = 30
	if err := settings.Save(s.settingsPath, stored); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, settingsRequest("PUT", `{"planner_effort":"low"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var got settings.Settings
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.PlannerEffort != "low" {
		t.Errorf("PlannerEffort = %q, want low", got.PlannerEffort)
	}
	if got.ErrorWaitMinutes != 30 {
		t.Errorf("ErrorWaitMinutes = %d, want 30 (kept from the stored settings)", got.ErrorWaitMinutes)
	}

	// And the GET agrees.
	w2 := httptest.NewRecorder()
	s.routes().ServeHTTP(w2, settingsRequest("GET", ""))
	if w2.Code != http.StatusOK {
		t.Fatalf("GET status = %d, body %s", w2.Code, w2.Body.String())
	}
	var got2 settings.Settings
	if err := json.Unmarshal(w2.Body.Bytes(), &got2); err != nil {
		t.Fatal(err)
	}
	if got2.ErrorWaitMinutes != 30 || got2.PlannerEffort != "low" {
		t.Fatalf("GET = %+v, want effort low, wait 30", got2)
	}
}
