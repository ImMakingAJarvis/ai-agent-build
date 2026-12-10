// configapi_test.go covers the config editor's API (card m9-6i): GET
// /v1/config answers the file's yaml with a parse-and-validate verdict,
// POST /v1/config replaces the file only when the posted yaml parses and
// validates, and both routes sit behind the token guard.
package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
)

// A file that overlays the defaults with one valid value.
const validYAML = "engine:\n  url: \"http://127.0.0.1:9999\"\n"

// configServer builds a Server whose config routes read and write path.
func configServer(t *testing.T, path string) *Server {
	t.Helper()
	return New(Deps{
		Redactor:   redact.New(nil),
		Token:      testToken,
		Version:    "test",
		ConfigPath: path,
	})
}

// writeTempConfig writes content to a fresh config file with mode 0600
// and returns its path.
func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

// configAnswer is the GET /v1/config response body.
type configAnswer struct {
	YAML  string `json:"yaml"`
	Valid bool   `json:"valid"`
	Error string `json:"error"`
}

// decodeConfigAnswer reads a GET /v1/config response body.
func decodeConfigAnswer(t *testing.T, body string) configAnswer {
	t.Helper()
	var a configAnswer
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		t.Fatalf("decode body %q: %v", body, err)
	}
	return a
}

func TestConfigAPIRequiresToken(t *testing.T) {
	path := writeTempConfig(t, validYAML)
	s := configServer(t, path)
	if rec := getNoToken(t, s.Handler(), "/v1/config"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET no token: code = %d, want 401", rec.Code)
	}
	if rec := postNoToken(t, s.Handler(), "/v1/config", `{"yaml":""}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST no token: code = %d, want 401", rec.Code)
	}
}

func TestConfigAPIGetValidFile(t *testing.T) {
	path := writeTempConfig(t, validYAML)
	s := configServer(t, path)
	rec := getWithToken(t, s.Handler(), "/v1/config")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	a := decodeConfigAnswer(t, rec.Body.String())
	if a.YAML != validYAML {
		t.Errorf("yaml = %q, want the file contents %q", a.YAML, validYAML)
	}
	if !a.Valid {
		t.Errorf("valid = false, want true")
	}
	if a.Error != "" {
		t.Errorf("error = %q, want empty", a.Error)
	}
}

func TestConfigAPIGetBrokenFile(t *testing.T) {
	// A file that does not parse (an unknown key, which Load's
	// KnownFields rejects) and a file that parses but does not validate
	// both answer 200 with valid false and a non-empty error.
	cases := []struct {
		name    string
		content string
		wantIn  string
	}{
		{"parse", "bogus_key: 1\n", "bogus_key"},
		{"validate", "chat_max_tokens: 0\n", "chat_max_tokens"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTempConfig(t, tc.content)
			s := configServer(t, path)
			rec := getWithToken(t, s.Handler(), "/v1/config")
			if rec.Code != http.StatusOK {
				t.Fatalf("code = %d, want 200", rec.Code)
			}
			a := decodeConfigAnswer(t, rec.Body.String())
			if a.Valid {
				t.Errorf("valid = true, want false")
			}
			if a.Error == "" {
				t.Errorf("error empty, want the parse/validate error")
			}
			if !strings.Contains(a.Error, tc.wantIn) {
				t.Errorf("error = %q, want it to mention %q", a.Error, tc.wantIn)
			}
			if a.YAML != tc.content {
				t.Errorf("yaml = %q, want the file contents unchanged", a.YAML)
			}
		})
	}
}

func TestConfigAPIGetMissingFile(t *testing.T) {
	// No file at ConfigPath: Load's contract is that no file means all
	// defaults, so GET answers the default yaml as valid.
	path := filepath.Join(t.TempDir(), "loopd.yaml") // never written
	s := configServer(t, path)
	rec := getWithToken(t, s.Handler(), "/v1/config")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	a := decodeConfigAnswer(t, rec.Body.String())
	if !a.Valid || a.Error != "" {
		t.Errorf("valid = %v, error = %q, want true and empty", a.Valid, a.Error)
	}
	if a.YAML == "" {
		t.Errorf("yaml empty, want the default config yaml")
	}
}

func TestConfigAPIPostValid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "loopd.yaml")
	if err := os.WriteFile(path, []byte(validYAML), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatalf("chmod config: %v", err)
	}
	s := configServer(t, path)
	posted := "engine:\n  url: \"http://127.0.0.1:7777\"\n"
	rec := postWithToken(t, s.Handler(), "/v1/config",
		`{"yaml":"engine:\n  url: \"http://127.0.0.1:7777\"\n"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var wa struct {
		OK        bool   `json:"ok"`
		AppliesOn string `json:"applies_on"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &wa); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	if !wa.OK || wa.AppliesOn != "restart" {
		t.Errorf("answer = %+v, want ok true and applies_on restart", wa)
	}
	// The file holds the posted yaml, and a fresh Load sees the new value.
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if string(got) != posted {
		t.Errorf("file = %q, want %q", got, posted)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if cfg.Engine.URL != "http://127.0.0.1:7777" {
		t.Errorf("engine.url = %q, want the posted value", cfg.Engine.URL)
	}
	// The original file's mode is kept.
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if fi.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want 0640", fi.Mode().Perm())
	}
}

func TestConfigAPIPostInvalid(t *testing.T) {
	path := writeTempConfig(t, validYAML)
	s := configServer(t, path)
	cases := []struct {
		name string
		body string
	}{
		{"parse", `{"yaml":"bogus_key: 1\n"}`},
		{"validate", `{"yaml":"chat_max_tokens: 0\n"}`},
		{"bad json", `{"yaml":`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := postWithToken(t, s.Handler(), "/v1/config", tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("code = %d, want 400 (body %s)", rec.Code, rec.Body.String())
			}
			var errBody struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
				t.Fatalf("decode body %q: %v", rec.Body.String(), err)
			}
			if errBody.Error == "" {
				t.Errorf("error empty, want the validation error")
			}
			// The file is untouched.
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read config: %v", err)
			}
			if string(got) != validYAML {
				t.Errorf("file = %q, want it unchanged %q", got, validYAML)
			}
		})
	}
}

func TestConfigAPINotWired(t *testing.T) {
	// An empty ConfigPath: both routes answer 503.
	s := configServer(t, "")
	if rec := getWithToken(t, s.Handler(), "/v1/config"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("GET code = %d, want 503", rec.Code)
	}
	if rec := postWithToken(t, s.Handler(), "/v1/config", `{"yaml":""}`); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("POST code = %d, want 503", rec.Code)
	}
}