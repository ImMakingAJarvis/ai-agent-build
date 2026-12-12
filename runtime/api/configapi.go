// configapi.go serves the config the web UI's Config page reads and
// writes (card m9-6i): GET /v1/config answers the file's yaml with a
// parse-and-validate verdict, POST /v1/config replaces the file — but
// only once the posted yaml parses into a config.Config and validates.
// A change applies on restart: the running daemon keeps the config it
// loaded, so the answer says so.
package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
)

// configRequest is the POST /v1/config body: the whole config file as
// yaml text.
type configRequest struct {
	YAML string `json:"yaml"`
}

// checkConfigFile parses the file at path the way the daemon does —
// config.Load, with its known-field strictness and default overlay —
// and validates the result. It returns the first error it hits, nil
// when the file parses and validates.
func checkConfigFile(path string) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	return cfg.Validate()
}

// handleGetConfig serves GET /v1/config: the file at Deps.ConfigPath as
// {"yaml": <file contents>, "valid": ..., "error": ...}. The yaml is the
// file's raw bytes; valid and error carry what config.Load and
// Config.Validate make of it, so a file that fails to parse or validate
// still answers 200 with valid false and the error — the editor shows
// what is wrong instead of an HTTP failure. A missing file answers the
// default config as valid: Load's contract is that no file means all
// defaults, which is what the daemon runs on. An empty ConfigPath (the
// route not wired) answers 503.
func (s *Server) handleGetConfig(w http.ResponseWriter, _ *http.Request) {
	path := s.deps.ConfigPath
	if path == "" {
		httpError(w, http.StatusServiceUnavailable, "config is not wired")
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.writeJSON(w, map[string]any{
				"yaml":  config.Default().YAML(),
				"valid": true,
				"error": "",
			})
			return
		}
		httpError(w, http.StatusInternalServerError, "read config: %v", err)
		return
	}
	valid := true
	errText := ""
	if verr := checkConfigFile(path); verr != nil {
		valid = false
		errText = verr.Error()
	}
	s.writeJSON(w, map[string]any{
		"yaml":  string(data),
		"valid": valid,
		"error": errText,
	})
}

// handlePostConfig serves POST /v1/config: it takes {"yaml": ...},
// parses the text into a config.Config and calls Validate. The parse
// goes through a temp file beside the config and config.Load, so the
// posted text is checked exactly as the written file would be on the
// daemon's next start. On success the file is replaced atomically — a
// temp file in the config's directory, the existing file's mode kept,
// then a rename — and the answer is {"ok": true, "applies_on":
// "restart"}. On a parse or validation failure the answer is 400 with
// the error and the file is untouched. An empty ConfigPath answers 503.
func (s *Server) handlePostConfig(w http.ResponseWriter, r *http.Request) {
	path := s.deps.ConfigPath
	if path == "" {
		httpError(w, http.StatusServiceUnavailable, "config is not wired")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		httpError(w, http.StatusBadRequest, "read body: %v", err)
		return
	}
	var in configRequest
	if err := json.Unmarshal(body, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request body: %v", err)
		return
	}
	// Parse and validate before anything is written.
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".loopd-config-*")
	if err != nil {
		httpError(w, http.StatusInternalServerError, "temp file: %v", err)
		return
	}
	tmpName := tmp.Name()
	defer func() {
		// Cleans the temp file up on every failure path; a no-op once the
		// rename below has moved it into place.
		_ = os.Remove(tmpName)
	}()
	if _, err := tmp.WriteString(in.YAML); err != nil {
		_ = tmp.Close()
		httpError(w, http.StatusInternalServerError, "write temp: %v", err)
		return
	}
	if err := tmp.Close(); err != nil {
		httpError(w, http.StatusInternalServerError, "close temp: %v", err)
		return
	}
	cfg, err := config.Load(tmpName)
	if err != nil {
		// Load wraps the yaml error with "config <path>: "; the temp path
		// is noise to the editor, so show the underlying error.
		if inner := errors.Unwrap(err); inner != nil {
			err = inner
		}
		httpError(w, http.StatusBadRequest, "%v", err)
		return
	}
	if err := cfg.Validate(); err != nil {
		httpError(w, http.StatusBadRequest, "%v", err)
		return
	}
	// Replace the file atomically: keep the existing file's mode (a fresh
	// file keeps the temp's 0600), then rename over the old one.
	if fi, err := os.Stat(path); err == nil {
		if err := os.Chmod(tmpName, fi.Mode().Perm()); err != nil {
			httpError(w, http.StatusInternalServerError, "chmod: %v", err)
			return
		}
	}
	if err := os.Rename(tmpName, path); err != nil {
		httpError(w, http.StatusInternalServerError, "rename: %v", err)
		return
	}
	s.writeJSON(w, map[string]any{"ok": true, "applies_on": "restart"})
}