package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// The stubs' ConfigDoc and SaveConfig methods (card m9-6j): none of
// them edits the config file, so they answer the empty doc and a nil
// error. fakeClient, overviewClient, waitingClient, queueClient and
// connsClient have value receivers; actionClient, taskClient,
// modelsClient and historyClient are always used through a pointer.
func (fakeClient) ConfigDoc(context.Context) (ConfigDoc, error) { return ConfigDoc{}, nil }
func (fakeClient) SaveConfig(context.Context, string) error      { return nil }
func (overviewClient) ConfigDoc(context.Context) (ConfigDoc, error) {
	return ConfigDoc{}, nil
}
func (overviewClient) SaveConfig(context.Context, string) error { return nil }
func (waitingClient) ConfigDoc(context.Context) (ConfigDoc, error) {
	return ConfigDoc{}, nil
}
func (waitingClient) SaveConfig(context.Context, string) error { return nil }
func (queueClient) ConfigDoc(context.Context) (ConfigDoc, error) { return ConfigDoc{}, nil }
func (queueClient) SaveConfig(context.Context, string) error      { return nil }
func (connsClient) ConfigDoc(context.Context) (ConfigDoc, error) { return ConfigDoc{}, nil }
func (connsClient) SaveConfig(context.Context, string) error      { return nil }
func (c *actionClient) ConfigDoc(context.Context) (ConfigDoc, error) {
	return ConfigDoc{}, nil
}
func (c *actionClient) SaveConfig(context.Context, string) error { return nil }
func (c *taskClient) ConfigDoc(context.Context) (ConfigDoc, error) {
	return ConfigDoc{}, nil
}
func (c *taskClient) SaveConfig(context.Context, string) error { return nil }
func (c *modelsClient) ConfigDoc(context.Context) (ConfigDoc, error) {
	return ConfigDoc{}, nil
}
func (c *modelsClient) SaveConfig(context.Context, string) error { return nil }
func (c *historyClient) ConfigDoc(context.Context) (ConfigDoc, error) {
	return ConfigDoc{}, nil
}
func (c *historyClient) SaveConfig(context.Context, string) error { return nil }

// configClient is a Client whose ConfigDoc answer the test controls and
// which records the yaml each SaveConfig call carried (card m9-6j).
type configClient struct {
	cd        ConfigDoc
	err       error
	saveErr   error
	savedYaml []string
}

func (c *configClient) Overview(context.Context) (Overview, error) { return Overview{}, nil }
func (c *configClient) Waiting(context.Context) (Waiting, error)   { return Waiting{}, nil }
func (c *configClient) Events(context.Context) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
func (c *configClient) Queue(context.Context) (Queue, error)           { return Queue{}, nil }
func (c *configClient) Order(context.Context, []string) error          { return nil }
func (c *configClient) Hold(context.Context, string, string) error     { return nil }
func (c *configClient) Release(context.Context, string) error          { return nil }
func (c *configClient) SetClass(context.Context, string, string) error { return nil }
func (c *configClient) Connections(context.Context) (Conns, error)     { return Conns{}, nil }
func (c *configClient) Task(context.Context, string) (Task, error)     { return Task{}, nil }
func (c *configClient) TaskMessages(context.Context, string) ([]Message, error) {
	return nil, nil
}
func (c *configClient) TaskApprovals(context.Context, string) ([]Approval, error) {
	return nil, nil
}
func (c *configClient) Decide(context.Context, string, string, string, string) error {
	return nil
}
func (c *configClient) History(context.Context, int) (History, error) { return History{}, nil }
func (c *configClient) ConfigDoc(context.Context) (ConfigDoc, error) { return c.cd, c.err }
func (c *configClient) SaveConfig(_ context.Context, yaml string) error {
	c.savedYaml = append(c.savedYaml, yaml)
	return c.saveErr
}

// sampleConfigDoc is the live config the tests render: the mock-up's
// yaml, valid.
var sampleConfigDoc = ConfigDoc{
	Yaml: `listen: 127.0.0.1:9110
token_file: ~/.config/loopd/token
engine:
  url: 127.0.0.1:11434
  slot: chat
workspace:
  dir: ~/ai-agent-build
  branch: epics/ELR-1
`,
	Valid: true,
}

// configBody GETs target through the loopback guard and returns the
// page body, failing the test on a non-200 (the overviewBody idiom).
func configBody(t *testing.T, c Client, target string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.RemoteAddr = "127.0.0.1:44444"
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status = %d, want 200", target, rec.Code)
	}
	return rec.Body.String()
}

func TestConfigPageRendersPrefilledTextarea(t *testing.T) {
	body := configBody(t, &configClient{cd: sampleConfigDoc}, "/ui/config")
	if !strings.Contains(body, `<section id="config">`) {
		t.Error("page missing the config section")
	}
	if !strings.Contains(body, `<textarea name="yaml"`) {
		t.Error("page missing the yaml textarea")
	}
	for _, want := range []string{
		"listen: 127.0.0.1:9110", "token_file: ~/.config/loopd/token",
		"engine:", "url: 127.0.0.1:11434", "slot: chat",
		"workspace:", "dir: ~/ai-agent-build", "branch: epics/ELR-1",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("textarea missing %q", want)
		}
	}
	if !strings.Contains(body, `action="/ui/config/save"`) {
		t.Error("the Save form does not post to /ui/config/save")
	}
	if !strings.Contains(body, "Changes apply on restart") {
		t.Error("page missing the restart note")
	}
}

func TestConfigPageRendersValidLine(t *testing.T) {
	body := configBody(t, &configClient{cd: sampleConfigDoc}, "/ui/config")
	if !strings.Contains(body, `id="config-valid"`) {
		t.Error("the valid doc did not render the valid line")
	}
	if strings.Contains(body, `id="config-invalid"`) {
		t.Error("a valid doc rendered the invalid line")
	}
}

func TestConfigPageRendersErrorLine(t *testing.T) {
	cd := sampleConfigDoc
	cd.Valid = false
	cd.Err = "yaml: line 3: mapping values are not allowed in this context"
	body := configBody(t, &configClient{cd: cd}, "/ui/config")
	if !strings.Contains(body, `id="config-invalid"`) {
		t.Error("the invalid doc did not render the error line")
	}
	if !strings.Contains(body, "yaml: line 3: mapping values are not allowed in this context") {
		t.Error("error line missing the API's error text")
	}
	if strings.Contains(body, `id="config-valid"`) {
		t.Error("an invalid doc rendered the valid line")
	}
}

func TestConfigPageEscapesErrorText(t *testing.T) {
	cd := sampleConfigDoc
	cd.Valid = false
	cd.Err = `bad <script>alert(1)</script> value`
	body := configBody(t, &configClient{cd: cd}, "/ui/config")
	if strings.Contains(body, "<script>alert(1)</script>") {
		t.Error("raw <script> in the page: the error was not escaped")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("escaped error text missing from the page")
	}
}

func TestConfigPageAPIErrorShowsBanner(t *testing.T) {
	body := configBody(t, &configClient{err: errors.New("GET /v1/config: down")}, "/ui/config")
	if !strings.Contains(body, "Config data unavailable") {
		t.Error("API error did not show the banner")
	}
	if !strings.Contains(body, "down") {
		t.Error("banner missing the error text")
	}
}

func TestConfigPageSavePostsTextareaThroughSaveConfig(t *testing.T) {
	c := &configClient{cd: sampleConfigDoc}
	edited := "listen: 0.0.0.0:9110\n"
	form := url.Values{"yaml": []string{edited}}
	req := httptest.NewRequest(http.MethodPost, "/ui/config/save", strings.NewReader(form.Encode()))
	req.RemoteAddr = "127.0.0.1:44444"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /ui/config/save: status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/ui/config" {
		t.Errorf("saved redirect = %q, want /ui/config", loc)
	}
	if len(c.savedYaml) != 1 || c.savedYaml[0] != edited {
		t.Errorf("SaveConfig calls = %q, want one call with the textarea content %q", c.savedYaml, edited)
	}
}

func TestConfigPageSaveErrorRedirectsBack(t *testing.T) {
	c := &configClient{saveErr: errors.New("POST /v1/config: yaml: line 2: bad indent")}
	form := url.Values{"yaml": []string{"listen: [oops"}}
	req := httptest.NewRequest(http.MethodPost, "/ui/config/save", strings.NewReader(form.Encode()))
	req.RemoteAddr = "127.0.0.1:44444"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /ui/config/save: status = %d, want 303", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/ui/config?error=") {
		t.Fatalf("failed-save redirect = %q, want /ui/config?error=...", loc)
	}
	q, _ := url.ParseQuery(strings.TrimPrefix(loc, "/ui/config?"))
	if !strings.Contains(q.Get("error"), "bad indent") {
		t.Errorf("redirect error = %q, missing the API's message", q.Get("error"))
	}
	// The woken GET renders that error as the save-failed banner.
	body := configBody(t, &configClient{cd: sampleConfigDoc}, loc)
	if !strings.Contains(body, "Save failed") || !strings.Contains(body, "bad indent") {
		t.Error("the redirected page does not show the save failure")
	}
}

func TestConfigPageFragmentHasNoLayout(t *testing.T) {
	body := configBody(t, &configClient{cd: sampleConfigDoc}, "/ui/config?fragment=1")
	if !strings.Contains(body, "<main>") {
		t.Error("fragment missing <main>")
	}
	for _, bad := range []string{"<!doctype", "<html", "<header", "<nav", "moment.min.js"} {
		if strings.Contains(body, bad) {
			t.Errorf("fragment carries layout marker %q", bad)
		}
	}
}