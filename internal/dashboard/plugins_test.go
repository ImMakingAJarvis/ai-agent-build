package dashboard

// plg-7 tests: the /api/plugins proxy and the per-plugin settings PUT
// against an httptest fake plugind (docs/work-board/plugins-plan.md,
// "Check"). The publish hook is stubbed in every PUT test so the happy
// path runs without a broker.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// echoStatus is the fake plugind's /plugins entry for an "echo" plugin:
// one string field (prefix) and one bounded int field (rate).
func echoStatus() pluginStatus {
	return pluginStatus{
		ID:      "echo",
		Name:    "Echo",
		Summary: "answers pings with pongs",
		Listens: []string{"plugin.echo.ping"},
		Settings: []plugin.Field{
			{Key: "prefix", Label: "Prefix", Type: plugin.TypeString, Default: "pong"},
			{Key: "rate", Label: "Rate", Type: plugin.TypeInt, Default: 5, Min: 1, Max: 10},
		},
		Enabled: true,
		State:   "running",
	}
}

// fakePlugind serves a fixed /plugins body. Tests point s.plugindURL at
// the returned server's URL.
func fakePlugind(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/plugins" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func pluginRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

// stubPluginEvents installs a recording publisher and returns the log.
func stubPluginEvents(s *Server) *[]string {
	var log []string
	s.pluginEvents = func(id string, enabled *bool) error {
		state := "unset"
		if enabled != nil {
			state = fmt.Sprintf("%v", *enabled)
		}
		log = append(log, "plugin."+id+".configured enabled="+state)
		return nil
	}
	return &log
}

func TestPluginsProxyPassesThrough(t *testing.T) {
	s := newTestServer(t)
	srv := fakePlugind(t, `[`+mustJSON(t, echoStatus())+`]`)
	s.plugindURL = srv.URL

	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, pluginRequest("GET", "/api/plugins", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var got []pluginStatus
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "echo" || got[0].State != "running" {
		t.Fatalf("proxy body = %s", w.Body.String())
	}
}

func TestPluginsProxyDownIs502(t *testing.T) {
	s := newTestServer(t)

	// PLUGIND_URL unset: 502, no guess at a host.
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, pluginRequest("GET", "/api/plugins", ""))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("unset PLUGIND_URL: status = %d, want 502", w.Code)
	}
	if !strings.Contains(w.Body.String(), "plugin host down") {
		t.Fatalf("unset PLUGIND_URL: body = %s", w.Body.String())
	}

	// Set but unreachable (server already closed): 502.
	srv := fakePlugind(t, `[]`)
	s.plugindURL = srv.URL
	srv.Close()
	w = httptest.NewRecorder()
	s.routes().ServeHTTP(w, pluginRequest("GET", "/api/plugins", ""))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("unreachable plugind: status = %d, want 502", w.Code)
	}
}

func TestPluginConfigPutUnknownKeyIs400(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)
	srv := fakePlugind(t, `[`+mustJSON(t, echoStatus())+`]`)
	s.plugindURL = srv.URL
	stubPluginEvents(s)

	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, pluginRequest("PUT", "/api/settings/plugins/echo",
		`{"enabled":true,"values":{"prefix":"plg7","bogus":1}}`))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "bogus") {
		t.Fatalf("body should name the unknown key: %s", w.Body.String())
	}
	// Nothing was stored.
	if _, err := os.Stat(s.settingsPath); !os.IsNotExist(err) {
		t.Fatalf("rejected PUT created %s", s.settingsPath)
	}
}

func TestPluginConfigPutGoodSavesAndPublishes(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)

	// A settings document with distinctive non-plugin content: the PUT
	// must leave every other key alone.
	before := settings.Default()
	before.DefaultPlanner = "plan-full"
	before.ErrorFixer = "exec-only"
	before.PlannerEffort = "low"
	before.CloudTags = []string{"benchmark"}
	if err := settings.Save(s.settingsPath, before); err != nil {
		t.Fatal(err)
	}

	srv := fakePlugind(t, `[`+mustJSON(t, echoStatus())+`]`)
	s.plugindURL = srv.URL
	log := stubPluginEvents(s)

	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, pluginRequest("PUT", "/api/settings/plugins/echo",
		`{"enabled":true,"values":{"prefix":"plg7","rate":3}}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}

	// The plugin's config is stored…
	st, err := settings.Load(s.settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg, ok := st.Plugins["echo"]
	if !ok {
		t.Fatalf("plugins.echo missing: %+v", st.Plugins)
	}
	if cfg.Enabled == nil || !*cfg.Enabled {
		t.Fatalf("enabled = %v, want true", cfg.Enabled)
	}
	if cfg.Values["prefix"] != "plg7" || cfg.Values["rate"] != float64(3) {
		t.Fatalf("values = %v", cfg.Values)
	}

	// …and the rest of the document is unchanged.
	after := st
	after.Plugins = nil
	want := before
	want.Plugins = nil
	if fmt.Sprintf("%+v", after) != fmt.Sprintf("%+v", want) {
		t.Fatalf("rest of settings changed:\n got %+v\nwant %+v", after, want)
	}
	if len(*log) != 1 || (*log)[0] != "plugin.echo.configured enabled=true" {
		t.Fatalf("published = %v", *log)
	}
}

func TestPluginConfigPutPublishFailureIsNotFatal(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)
	srv := fakePlugind(t, `[`+mustJSON(t, echoStatus())+`]`)
	s.plugindURL = srv.URL
	s.pluginEvents = func(id string, enabled *bool) error {
		return fmt.Errorf("broker down")
	}

	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, pluginRequest("PUT", "/api/settings/plugins/echo",
		`{"enabled":false}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	st, err := settings.Load(s.settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Plugins["echo"].Enabled == nil || *st.Plugins["echo"].Enabled {
		t.Fatalf("stored = %+v", st.Plugins["echo"])
	}
}

func TestPluginConfigPutUnknownIDIs404(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)
	srv := fakePlugind(t, `[`+mustJSON(t, echoStatus())+`]`)
	s.plugindURL = srv.URL
	stubPluginEvents(s)

	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, pluginRequest("PUT", "/api/settings/plugins/nosuch",
		`{"enabled":true}`))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
}

func TestPluginConfigPutHostDownIs502(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)
	// PLUGIND_URL unset: the manifest has no source, so the save cannot
	// be validated — 502, not a blind write.
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, pluginRequest("PUT", "/api/settings/plugins/echo",
		`{"enabled":true}`))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
}

func TestSettingsPageHasPluginsSection(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)
	srv := fakePlugind(t, `[`+mustJSON(t, echoStatus())+`]`)
	s.plugindURL = srv.URL

	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, pluginRequest("GET", "/settings", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, `id="plugins-card"`) || !strings.Contains(body, "Plugins") {
		t.Fatal("settings page has no Plugins section")
	}
	// The manifest rides in the data-plugins attribute; html/template
	// escapes the quotes inside it, so match the bare key.
	if !strings.Contains(body, `prefix`) || !strings.Contains(body, `data-plugins=`) {
		t.Fatal("Plugins section carries no manifest")
	}

	// Host down: one banner, no cards.
	s.plugindURL = ""
	w = httptest.NewRecorder()
	s.routes().ServeHTTP(w, pluginRequest("GET", "/settings", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "Plugin host unavailable") {
		t.Fatal("host-down banner missing")
	}
}

// --- helpers -------------------------------------------------------------

func mustJSON(t *testing.T, v pluginStatus) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
