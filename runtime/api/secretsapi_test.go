package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/secrets"
)

// secretsServer builds a Server whose /v1/secrets routes use a fresh
// temp-dir store (card m9-6l).
func secretsServer(t *testing.T) (*Server, *secrets.Store) {
	t.Helper()
	dir := t.TempDir()
	store, err := secrets.New(filepath.Join(dir, "secrets"), filepath.Join(dir, "secrets.key"))
	if err != nil {
		t.Fatalf("secrets.New: %v", err)
	}
	s := New(Deps{
		Redactor: redact.New(nil),
		Token:    testToken,
		Version:  "test",
		Secrets:  store,
	})
	return s, store
}

// noSecretsServer builds a Server with no store wired: the routes answer
// 503 (card m9-6l).
func noSecretsServer(t *testing.T) *Server {
	t.Helper()
	return New(Deps{
		Redactor: redact.New(nil),
		Token:    testToken,
		Version:  "test",
	})
}

// postSecret adds a secret through the API with the bearer token.
func postSecret(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	return postWithToken(t, h, "/v1/secrets", body)
}

func TestSecretsAPIRequiresToken(t *testing.T) {
	s, _ := secretsServer(t)
	h := s.Handler()
	if rec := getNoToken(t, h, "/v1/secrets"); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET without token: got %d, want 401", rec.Code)
	}
	if rec := postNoToken(t, h, "/v1/secrets", `{"name":"x","value":"y"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("POST without token: got %d, want 401", rec.Code)
	}
	req := httptest.NewRequest(http.MethodDelete, "/v1/secrets/x", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("DELETE without token: got %d, want 401", rec.Code)
	}
}

func TestSecretsAPIListEmpty(t *testing.T) {
	s, _ := secretsServer(t)
	rec := getWithToken(t, s.Handler(), "/v1/secrets")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET: got %d (%s), want 200", rec.Code, rec.Body.String())
	}
	var ans struct {
		Secrets []secrets.Info `json:"secrets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ans); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(ans.Secrets) != 0 {
		t.Errorf("fresh store listed %d secrets, want 0", len(ans.Secrets))
	}
}

func TestSecretsAPIAddNeverEchoesValue(t *testing.T) {
	s, store := secretsServer(t)
	h := s.Handler()
	const value = "hunter2-super-secret"
	rec := postSecret(t, h, `{"name":"loopd-token","value":"`+value+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST: got %d (%s), want 200", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), value) {
		t.Errorf("POST echoed the value back: %s", rec.Body.String())
	}
	var ans map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &ans); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if ans["ok"] != true {
		t.Errorf("POST answer: got %v, want {\"ok\": true}", ans)
	}
	// The value is stored and readable only through the store itself.
	got, err := store.Get("loopd-token")
	if err != nil || got != value {
		t.Errorf("store.Get: %q, %v — want the stored value", got, err)
	}
	// The list carries metadata, never the value.
	rec = getWithToken(t, h, "/v1/secrets")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET: got %d, want 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), value) {
		t.Errorf("list echoed the value: %s", rec.Body.String())
	}
	var list struct {
		Secrets []secrets.Info `json:"secrets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Secrets) != 1 || list.Secrets[0].Name != "loopd-token" {
		t.Fatalf("list: got %+v, want one loopd-token row", list.Secrets)
	}
	if list.Secrets[0].Bytes != len(value) {
		t.Errorf("bytes: got %d, want %d", list.Secrets[0].Bytes, len(value))
	}
	if list.Secrets[0].Updated.IsZero() {
		t.Error("updated: zero time")
	}
}

func TestSecretsAPIAddBadName(t *testing.T) {
	s, _ := secretsServer(t)
	h := s.Handler()
	for _, name := range []string{"", "bad name", "no/dot", strings.Repeat("x", 129)} {
		rec := postSecret(t, h, `{"name":"`+name+`","value":"y"}`)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("POST name %q: got %d (%s), want 400", name, rec.Code, rec.Body.String())
		}
	}
}

func TestSecretsAPIRemove(t *testing.T) {
	s, store := secretsServer(t)
	h := s.Handler()
	rec := postSecret(t, h, `{"name":"ha-token","value":"abc"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST: got %d, want 200", rec.Code)
	}
	rec = deleteWithToken(t, h, "/v1/secrets/ha-token")
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE: got %d (%s), want 200", rec.Code, rec.Body.String())
	}
	var ans map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &ans); err != nil || ans["ok"] != true {
		t.Errorf("DELETE answer: %s (%v)", rec.Body.String(), err)
	}
	if _, err := store.Get("ha-token"); err == nil {
		t.Error("secret still in store after DELETE")
	}
	// Removing it again is a 404.
	rec = deleteWithToken(t, h, "/v1/secrets/ha-token")
	if rec.Code != http.StatusNotFound {
		t.Errorf("DELETE twice: got %d, want 404", rec.Code)
	}
}

func TestSecretsAPINilStore503(t *testing.T) {
	h := noSecretsServer(t).Handler()
	if rec := getWithToken(t, h, "/v1/secrets"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("GET: got %d, want 503", rec.Code)
	}
	if rec := postWithToken(t, h, "/v1/secrets", `{"name":"x","value":"y"}`); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("POST: got %d, want 503", rec.Code)
	}
	if rec := deleteWithToken(t, h, "/v1/secrets/x"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("DELETE: got %d, want 503", rec.Code)
	}
}