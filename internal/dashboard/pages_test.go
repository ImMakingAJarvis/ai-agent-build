package dashboard

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

func TestWindow(t *testing.T) {
	all := []int{1, 2, 3, 4, 5}
	page, info := window(all, 0, 2)
	if len(page) != 2 || !info.HasMore || info.Total != 5 || info.Hidden != 3 {
		t.Fatalf("first %+v %+v", page, info)
	}
	page, info = window(all, 2, 2)
	if len(page) != 2 || info.Hidden != 1 {
		t.Fatalf("mid %+v %+v", page, info)
	}
	page, info = window(all, 4, 2)
	if len(page) != 1 || info.HasMore {
		t.Fatalf("last %+v %+v", page, info)
	}
}

func TestApprovalsArePaged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "jobs.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 80; i++ {
		rec := JobRecord{ID: fmt.Sprintf("deny-%d", i), Status: "denied", StartedAt: "2026-10-23T00:00:00Z", Type: "voice"}
		b, _ := json.Marshal(rec)
		f.Write(append(b, '\n'))
		if i < 10 {
			f.Write(append(b, '\n'))
		}
	}
	f.Close()

	tmpl, err := template.New("").Funcs(jobLogFuncs()).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{historyPath: path, tmpl: tmpl}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /html/approvals", s.handleApprovals)
	mux.HandleFunc("GET /api/approvals", s.handleApprovals)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/approvals", nil))
	if rec.Code != 200 {
		t.Fatalf("code %d", rec.Code)
	}
	body := rec.Body.String()
	if n := strings.Count(body, `class="approval-card"`); n != listPageSize {
		t.Fatalf("first paint cards=%d body=%s", n, body[:min(400, len(body))])
	}
	if !strings.Contains(body, "denied in history") || !strings.Contains(body, "older stay in jobs.jsonl") {
		t.Fatalf("missing archive copy: %s", body[:min(500, len(body))])
	}
	if !strings.Contains(body, `href="/jobs/deny-`) {
		t.Fatal("approval card lost Log link")
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/html/approvals?offset=25", nil))
	if n := strings.Count(rec.Body.String(), `class="approval-card"`); n != listPageSize {
		t.Fatalf("page 2 cards=%d", n)
	}
}

// TestWaitStatusText: a waiting row shows what it waits on plus its age;
// other statuses pass through unchanged.
func TestWaitStatusText(t *testing.T) {
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	mk := func(status string, since string, waitOn ...string) agentjob.Job {
		j := agentjob.Job{}
		j.Status = status
		j.WaitingSince = since
		j.WaitOn = waitOn
		return j
	}
	cases := []struct {
		name string
		job  agentjob.Job
		want string
	}{
		{"two corrs", mk(agentjob.Waiting, "2026-11-08T11:48:00Z", "J-img-1", "J-img-2"), "waiting on J-img-1, J-img-2 (12m)"},
		{"no corrs", mk(agentjob.Waiting, "2026-11-08T11:59:15Z"), "waiting (45s)"},
		{"hours", mk(agentjob.Waiting, "2026-11-08T09:57:00Z", "J-img-1"), "waiting on J-img-1 (2h3m)"},
		{"days", mk(agentjob.Waiting, "2026-11-06T10:00:00Z", "J-img-1"), "waiting on J-img-1 (2d2h)"},
		{"missing since", mk(agentjob.Waiting, "", "J-img-1"), "waiting on J-img-1 (?)"},
		{"running passes through", mk("running", "", "J-img-1"), "running"},
		{"ready passes through", mk("ready", ""), "ready"},
	}
	for _, c := range cases {
		if got := WaitStatusText(c.job, now); got != c.want {
			t.Errorf("%s: WaitStatusText = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestSettingsPage renders GET /settings (pf-2, the plan-flow upgrades):
// 200, one dropdown option per enabled planner model, no option for a
// disabled one, and the save form posting to the pf-1 API.
// An old model name saved in the settings shows as the model it stands for,
// and a finished download is listed without any other change.
func TestSettingsPageFollowsModels(t *testing.T) {
	s := newTestServer(t)
	entry := func(id, extra string) string {
		return "  - {id: " + id + ", display_name: " + id + ", location: local, engine: ollama, endpoint: http://x/v1, roles: [planner, executor], context_tokens: 1, vram_gb: 0, ram_gb: 0, thinking: \"\", cost_per_mtok: 0, enabled: true, home_location: gpu, fallback_location: cpu" + extra + "}\n"
	}
	dir := t.TempDir()
	t.Setenv("MODELFETCH_DATA", dir)
	s.modelsPath = filepath.Join(dir, "models.yaml")
	s.settingsPath = filepath.Join(dir, "settings.json")
	for path, doc := range map[string]string{
		s.modelsPath:   "models:\n" + entry("new-brain", "") + entry("old-brain", ", alias_of: new-brain"),
		s.settingsPath: `{"default_planner":"old-brain","default_executor":"old-brain","error_fixer":"local"}`,
		filepath.Join(dir, "library.json"): `{"models":[
			{"name":"tiny-Q8_0.gguf","size":5,"repo":"a/b","modified":3},
			{"name":"Big-Q4_K_M.gguf","size":4000000000,"modified":2},
			{"name":"Big-Q4_K_M.gguf","size":4000000000,"modified":1},
			{"name":"mmproj-Big.gguf","size":2000000000},
			{"name":"ggml-vocab-x.gguf","size":5},
			{"name":"unet.safetensors","size":9000000000}]}`,
	} {
		if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/settings", nil))
	body := w.Body.String()
	if n := strings.Count(body, `<option value="new-brain" selected>`); n != 2 {
		t.Errorf("new-brain is selected %d times, want 2 (planner, executor)", n)
	}
	if strings.Contains(body, "old-brain") {
		t.Error("the page still shows the old name")
	}
	if !strings.Contains(body, `<option value="local" selected>Local brain`) {
		t.Error("the local fixer is not selected")
	}
	if !strings.Contains(body, "2 on this computer") || strings.Index(body, "tiny-Q8_0.gguf") > strings.Index(body, "Big-Q4_K_M.gguf") {
		t.Error("want exactly the two language models, newest first")
	}

	w = httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/api/settings/sections", nil))
	if b := w.Body.String(); w.Code != 200 || strings.Contains(b, "old-brain") || !strings.Contains(b, "new-brain") {
		t.Errorf("sections: status %d, old name or no new name: %.300s", w.Code, b)
	}
}

func TestSettingsPage(t *testing.T) {
	s := newTestServer(t)
	doc := `models:
  - id: planner-one
    display_name: Planner One
    location: cloud
    engine: anthropic
    endpoint: https://example.test/v1
    roles: [planner]
    context_tokens: 1024
    vram_gb: 0
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 0
    enabled: true
    home_location: cloud
    fallback_location: none
  - id: planner-two
    display_name: Planner Two
    location: cloud
    engine: openai-compatible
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
  - id: planner-off
    display_name: Planner Off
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

	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/settings", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %.300s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, id := range []string{"planner-one", "planner-two"} {
		if !strings.Contains(body, `value="`+id+`"`) {
			t.Errorf("page has no option for enabled planner %q", id)
		}
	}
	if strings.Contains(body, "planner-off") {
		t.Error("page offers the disabled planner planner-off")
	}
	// The form and its save target, plus the shared nav like every page.
	for _, want := range []string{
		`id="settings-form"`, `id="f-planner"`, `id="f-executor"`,
		`id="f-cloud"`, `id="f-tags"`, `id="f-effort"`,
		`fetch("/api/settings"`, `method: "PUT"`, `class="sitenav"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

// TestSettingsPageUnreadableRegistry: a registry that cannot be read
// does not take the page down — it answers 200 with a banner saying so.
func TestSettingsPageUnreadableRegistry(t *testing.T) {
	s := newTestServer(t)
	s.modelsPath = filepath.Join(t.TempDir(), "missing", "models.yaml")
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/settings", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %.300s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "Model registry unavailable") {
		t.Errorf("page lacks the registry banner: %.300s", w.Body.String())
	}
}

// TestSettingsPagePerUsers renders the mu-8 per-user section: one row per
// users.json record with its effective priority (the override input is
// prefilled when set, the effective value is the placeholder), and the
// GPU-preempt checkbox reflecting users.Effective. A corrupt users.json
// is a banner, not a page failure.
func TestSettingsPagePerUsers(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)

	dir := t.TempDir()
	usersPath := filepath.Join(dir, "users.json")
	if err := users.Save(usersPath, []users.User{
		{ID: users.DefaultOwner, DisplayName: "Nathan", Kind: users.KindHuman, Role: users.RoleOwner},
		{ID: "partner", DisplayName: "Partner", Kind: users.KindHuman, Role: users.RoleMember},
	}); err != nil {
		t.Fatal(err)
	}
	// partner carries a saved priority override; the owner has none.
	pri := 75
	st := settings.Default()
	st.Users = map[string]users.UserOverride{"partner": {Priority: &pri}}
	settingsPath := filepath.Join(dir, "settings.json")
	if err := settings.Save(settingsPath, st); err != nil {
		t.Fatal(err)
	}
	s.usersPath = usersPath
	s.settingsPath = settingsPath

	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/settings", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %.300s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{
		`data-uid="` + users.DefaultOwner + `"`, `data-uid="partner"`,
		`placeholder="100"`,         // the owner: no override, the role default hints
		`value="75"`,                // partner: the saved override is prefilled
		`class="upreempt" checked>`, // owner: preempt right on
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if !strings.Contains(body, `class="upreempt">`) {
		t.Error("page lacks the unchecked (member) preempt checkbox")
	}
	if strings.Contains(body, "Users store could not be read") {
		t.Error("page shows the users banner over a readable users.json")
	}

	// A corrupt users.json degrades to a banner, the page still renders.
	bad := filepath.Join(dir, "bad-users.json")
	if err := os.WriteFile(bad, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.usersPath = bad
	w2 := httptest.NewRecorder()
	s.routes().ServeHTTP(w2, httptest.NewRequest("GET", "/settings", nil))
	if w2.Code != http.StatusOK {
		t.Fatalf("status = %d, body %.300s", w2.Code, w2.Body.String())
	}
	if !strings.Contains(w2.Body.String(), "Users store could not be read") {
		t.Error("page lacks the corrupt-users banner")
	}
}

// TestResourcesPage: the resources page (uix-7) answers 200 with the
// client-side mount point in the HTML — the server sends no data; the
// page fetches /api/resources (uix-6) and draws the cards itself.
func TestResourcesPage(t *testing.T) {
	s := newTestServer(t)
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/resources", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %.300s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, `id="resources-root"`) {
		t.Error("page lacks the resources-root mount point")
	}
	if !strings.Contains(body, `class="sitenav"`) {
		t.Error("page lacks the shared nav")
	}
	if !strings.Contains(body, "/api/resources") {
		t.Error("page never fetches /api/resources")
	}
	// uix-8: the clickable owners legend and its hash-persisted filter.
	if !strings.Contains(body, `id="res-owners"`) {
		t.Error("page lacks the owners legend container")
	}
	if !strings.Contains(body, "owner=") {
		t.Error("page lacks the #owner= hash filter")
	}
}
