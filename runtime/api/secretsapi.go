// secretsapi.go — the secrets routes (card m9-6l): GET /v1/secrets
// lists the stored secret names with their size and update time, POST
// /v1/secrets adds one ({"name", "value"}, answered {"ok": true} and
// never echoing the value), DELETE /v1/secrets/{name} removes one. All
// three sit behind the bearer-token Guard like every other /v1 route.
// Values are write-only on this path: the list carries name, bytes and
// updated only, and the add request is the single moment a value is
// seen. The owner's jarvis-secrets store is a different store; this one
// is loopd's own (card m9-6k, runtime/secrets).
package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/secrets"
)

// handleListSecrets answers GET /v1/secrets with
// {"secrets": [{name, bytes, updated}, ...]}, sorted by name — the
// metadata Names() gives, and never any value.
func (s *Server) handleListSecrets(w http.ResponseWriter, r *http.Request) {
	if s.deps.Secrets == nil {
		httpError(w, http.StatusServiceUnavailable, "secrets are not wired")
		return
	}
	names, err := s.deps.Secrets.Names()
	if err != nil {
		httpError(w, http.StatusInternalServerError, "secrets: list: %v", err)
		return
	}
	s.writeJSON(w, map[string]any{"secrets": names})
}

// secretsAddBody is the POST /v1/secrets request: a name and the value
// to store under it.
type secretsAddBody struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// handleAddSecret answers POST /v1/secrets with {"name", "value"}: the
// value is validated, stored (encrypted, 0600) and forgotten — the
// answer is {"ok": true}, never the value itself.
func (s *Server) handleAddSecret(w http.ResponseWriter, r *http.Request) {
	if s.deps.Secrets == nil {
		httpError(w, http.StatusServiceUnavailable, "secrets are not wired")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		httpError(w, http.StatusBadRequest, "read body: %v", err)
		return
	}
	var in secretsAddBody
	if err := json.Unmarshal(body, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad json: %v", err)
		return
	}
	if err := secrets.ValidateName(in.Name); err != nil {
		httpError(w, http.StatusBadRequest, "%v", err)
		return
	}
	if len(in.Value) > secrets.MaxValueLen {
		httpError(w, http.StatusBadRequest, "value over %d bytes", secrets.MaxValueLen)
		return
	}
	if err := s.deps.Secrets.Add(in.Name, in.Value); err != nil {
		httpError(w, http.StatusInternalServerError, "secrets: add: %v", err)
		return
	}
	s.writeJSON(w, map[string]any{"ok": true})
}

// handleRemoveSecret answers DELETE /v1/secrets/{name}: the secret goes,
// the answer is {"ok": true}. An unknown name is a 404.
func (s *Server) handleRemoveSecret(w http.ResponseWriter, r *http.Request) {
	if s.deps.Secrets == nil {
		httpError(w, http.StatusServiceUnavailable, "secrets are not wired")
		return
	}
	name := r.PathValue("name")
	if err := secrets.ValidateName(name); err != nil {
		httpError(w, http.StatusBadRequest, "%v", err)
		return
	}
	if err := s.deps.Secrets.Remove(name); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			notFound(w)
			return
		}
		httpError(w, http.StatusInternalServerError, "secrets: remove: %v", err)
		return
	}
	s.writeJSON(w, map[string]any{"ok": true})
}