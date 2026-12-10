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

// The stubs' SecretsList, SecretsAdd and SecretsRemove methods (card
// m9-6l): none of them touches a secret, so they answer the empty list
// and a nil error. fakeClient, overviewClient, waitingClient,
// queueClient and connsClient have value receivers; actionClient,
// taskClient, modelsClient and historyClient are always used through a
// pointer.
func (fakeClient) SecretsList(context.Context) ([]SecretInfo, error) { return nil, nil }
func (fakeClient) SecretsAdd(context.Context, string, string) error  { return nil }
func (fakeClient) SecretsRemove(context.Context, string) error       { return nil }
func (overviewClient) SecretsList(context.Context) ([]SecretInfo, error) {
	return nil, nil
}
func (overviewClient) SecretsAdd(context.Context, string, string) error { return nil }
func (overviewClient) SecretsRemove(context.Context, string) error      { return nil }
func (waitingClient) SecretsList(context.Context) ([]SecretInfo, error) {
	return nil, nil
}
func (waitingClient) SecretsAdd(context.Context, string, string) error { return nil }
func (waitingClient) SecretsRemove(context.Context, string) error      { return nil }
func (queueClient) SecretsList(context.Context) ([]SecretInfo, error) { return nil, nil }
func (queueClient) SecretsAdd(context.Context, string, string) error  { return nil }
func (queueClient) SecretsRemove(context.Context, string) error       { return nil }
func (connsClient) SecretsList(context.Context) ([]SecretInfo, error) { return nil, nil }
func (connsClient) SecretsAdd(context.Context, string, string) error  { return nil }
func (connsClient) SecretsRemove(context.Context, string) error       { return nil }
func (c *actionClient) SecretsList(context.Context) ([]SecretInfo, error) {
	return nil, nil
}
func (c *actionClient) SecretsAdd(context.Context, string, string) error { return nil }
func (c *actionClient) SecretsRemove(context.Context, string) error      { return nil }
func (c *taskClient) SecretsList(context.Context) ([]SecretInfo, error) {
	return nil, nil
}
func (c *taskClient) SecretsAdd(context.Context, string, string) error { return nil }
func (c *taskClient) SecretsRemove(context.Context, string) error      { return nil }
func (c *modelsClient) SecretsList(context.Context) ([]SecretInfo, error) {
	return nil, nil
}
func (c *modelsClient) SecretsAdd(context.Context, string, string) error { return nil }
func (c *modelsClient) SecretsRemove(context.Context, string) error      { return nil }
func (c *historyClient) SecretsList(context.Context) ([]SecretInfo, error) {
	return nil, nil
}
func (c *historyClient) SecretsAdd(context.Context, string, string) error { return nil }
func (c *historyClient) SecretsRemove(context.Context, string) error      { return nil }

// configClient's secrets methods (card m9-6l): it never touches a
// secret, so it answers the empty list and nil errors.
func (c *configClient) SecretsList(context.Context) ([]SecretInfo, error) { return nil, nil }
func (c *configClient) SecretsAdd(context.Context, string, string) error  { return nil }
func (c *configClient) SecretsRemove(context.Context, string) error       { return nil }

// secretsClient is a Client whose SecretsList answer the test controls
// and which records what each SecretsAdd / SecretsRemove call carried
// (card m9-6l).
type secretsClient struct {
	secrets    []SecretInfo
	listErr    error
	addErr     error
	removeErr  error
	addedNames []string
	addedVals  []string
	removed    []string
}

func (c *secretsClient) Overview(context.Context) (Overview, error) { return Overview{}, nil }
func (c *secretsClient) Waiting(context.Context) (Waiting, error)   { return Waiting{}, nil }
func (c *secretsClient) Events(context.Context) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
func (c *secretsClient) Queue(context.Context) (Queue, error)           { return Queue{}, nil }
func (c *secretsClient) Order(context.Context, []string) error          { return nil }
func (c *secretsClient) Hold(context.Context, string, string) error     { return nil }
func (c *secretsClient) Release(context.Context, string) error          { return nil }
func (c *secretsClient) SetClass(context.Context, string, string) error { return nil }
func (c *secretsClient) Connections(context.Context) (Conns, error)     { return Conns{}, nil }
func (c *secretsClient) Task(context.Context, string) (Task, error)     { return Task{}, nil }
func (c *secretsClient) TaskMessages(context.Context, string) ([]Message, error) {
	return nil, nil
}
func (c *secretsClient) TaskApprovals(context.Context, string) ([]Approval, error) {
	return nil, nil
}
func (c *secretsClient) Decide(context.Context, string, string, string, string) error {
	return nil
}
func (c *secretsClient) History(context.Context, int) (History, error) { return History{}, nil }
func (c *secretsClient) ConfigDoc(context.Context) (ConfigDoc, error)  { return ConfigDoc{}, nil }
func (c *secretsClient) SaveConfig(context.Context, string) error      { return nil }
func (c *secretsClient) SecretsList(context.Context) ([]SecretInfo, error) {
	return c.secrets, c.listErr
}
func (c *secretsClient) SecretsAdd(_ context.Context, name, value string) error {
	c.addedNames = append(c.addedNames, name)
	c.addedVals = append(c.addedVals, value)
	return c.addErr
}
func (c *secretsClient) SecretsRemove(_ context.Context, name string) error {
	c.removed = append(c.removed, name)
	return c.removeErr
}

// sampleSecrets is the live list the tests render: two stored secrets
// with metadata only — never a value.
var sampleSecrets = []SecretInfo{
	{Name: "loopd-token", Bytes: 43, Updated: "2026-12-08T22:14:03Z"},
	{Name: "HA_TOKEN", Bytes: 164, Updated: "2026-11-12T08:03:55Z"},
}

func secretsBody(t *testing.T, c Client, target string) string {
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

func TestSecretsPageRendersRowsAndNote(t *testing.T) {
	body := secretsBody(t, &secretsClient{secrets: sampleSecrets}, "/ui/secrets")
	for _, want := range []string{
		`<section id="secrets"`,
		`<section id="add"`,
		"loopd-token", "HA_TOKEN",
		">43<", ">164<",
		`<time datetime="2026-12-08T22:14:03Z">`,
		"Values are write-only.",
		"never returns a stored value",
		`action="/ui/secrets/add"`,
		`action="/ui/secrets/remove"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	// Every row carries its own remove form with the name.
	if n := strings.Count(body, `action="/ui/secrets/remove"`); n != 2 {
		t.Errorf("remove forms = %d, want one per row (2)", n)
	}
	if !strings.Contains(body, `name="value"`) || !strings.Contains(body, `type="password"`) {
		t.Error("the add form's value field is not a password input")
	}
}

func TestSecretsPageEmptyList(t *testing.T) {
	body := secretsBody(t, &secretsClient{}, "/ui/secrets")
	if !strings.Contains(body, "No secrets stored yet.") {
		t.Error("empty store did not render the empty-list row")
	}
	if strings.Contains(body, "loopd-token") {
		t.Error("empty store rendered sample rows")
	}
	if !strings.Contains(body, "Values are write-only.") {
		t.Error("the write-only note is missing from the page")
	}
}

func TestSecretsPageAddFormPostsNameAndValue(t *testing.T) {
	c := &secretsClient{secrets: sampleSecrets}
	form := url.Values{"name": []string{"new-key"}, "value": []string{"s3cret"}}
	req := httptest.NewRequest(http.MethodPost, "/ui/secrets/add", strings.NewReader(form.Encode()))
	req.RemoteAddr = "127.0.0.1:44444"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /ui/secrets/add: status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/ui/secrets" {
		t.Errorf("added redirect = %q, want /ui/secrets", loc)
	}
	if len(c.addedNames) != 1 || c.addedNames[0] != "new-key" || c.addedVals[0] != "s3cret" {
		t.Errorf("SecretsAdd calls = %q/%q, want one call with (new-key, s3cret)", c.addedNames, c.addedVals)
	}
}

func TestSecretsPageAddErrorRedirectsBack(t *testing.T) {
	c := &secretsClient{addErr: errors.New("POST /v1/secrets: bad name")}
	form := url.Values{"name": []string{"bad name"}, "value": []string{"x"}}
	req := httptest.NewRequest(http.MethodPost, "/ui/secrets/add", strings.NewReader(form.Encode()))
	req.RemoteAddr = "127.0.0.1:44444"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /ui/secrets/add: status = %d, want 303", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/ui/secrets?error=") {
		t.Fatalf("failed-add redirect = %q, want /ui/secrets?error=...", loc)
	}
	q, _ := url.ParseQuery(strings.TrimPrefix(loc, "/ui/secrets?"))
	if !strings.Contains(q.Get("error"), "bad name") {
		t.Errorf("redirect error = %q, missing the API's message", q.Get("error"))
	}
	// The woken GET renders that error as the action banner.
	body := secretsBody(t, &secretsClient{secrets: sampleSecrets}, loc)
	if !strings.Contains(body, `id="action-error"`) || !strings.Contains(body, "bad name") {
		t.Error("the ?error= did not render the action-error banner")
	}
}

func TestSecretsPageRemoveButtonPostsName(t *testing.T) {
	c := &secretsClient{secrets: sampleSecrets}
	form := url.Values{"name": []string{"HA_TOKEN"}}
	req := httptest.NewRequest(http.MethodPost, "/ui/secrets/remove", strings.NewReader(form.Encode()))
	req.RemoteAddr = "127.0.0.1:44444"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /ui/secrets/remove: status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/ui/secrets" {
		t.Errorf("removed redirect = %q, want /ui/secrets", loc)
	}
	if len(c.removed) != 1 || c.removed[0] != "HA_TOKEN" {
		t.Errorf("SecretsRemove calls = %q, want one call with HA_TOKEN", c.removed)
	}
}

func TestSecretsPageRemoveErrorRedirectsBack(t *testing.T) {
	c := &secretsClient{removeErr: errors.New("DELETE /v1/secrets/gone: not found")}
	form := url.Values{"name": []string{"gone"}}
	req := httptest.NewRequest(http.MethodPost, "/ui/secrets/remove", strings.NewReader(form.Encode()))
	req.RemoteAddr = "127.0.0.1:44444"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /ui/secrets/remove: status = %d, want 303", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/ui/secrets?error=") {
		t.Fatalf("failed-remove redirect = %q, want /ui/secrets?error=...", loc)
	}
}

func TestSecretsPageAPIErrorShowsBanner(t *testing.T) {
	body := secretsBody(t, &secretsClient{listErr: errors.New("GET /v1/secrets: down")}, "/ui/secrets")
	if !strings.Contains(body, "Secrets data unavailable") {
		t.Error("API error did not show the banner")
	}
	if !strings.Contains(body, "down") {
		t.Error("banner missing the error text")
	}
}

func TestSecretsPageFragmentHasNoShell(t *testing.T) {
	body := secretsBody(t, &secretsClient{secrets: sampleSecrets}, "/ui/secrets?fragment=1")
	if strings.Contains(body, "<!doctype") || strings.Contains(body, "<html") ||
		strings.Contains(body, "<header") || strings.Contains(body, "<nav") ||
		strings.Contains(body, "moment.min.js") {
		t.Error("fragment rendered the shell")
	}
	if !strings.Contains(body, "<main>") || !strings.Contains(body, "loopd-token") {
		t.Error("fragment missing the page content")
	}
}