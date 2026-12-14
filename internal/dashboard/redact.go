// Log-path redaction (card ELR-91's contract, applied here): the
// dashboard serves job transcripts over HTTP — the formatted event view,
// the raw log stream and the live SSE feed. A transcript is the agent's
// raw stdout, and a round that ran `jarvis-secrets get` (the documented
// local read path) leaves the value in it. loopd, loopctl and chat
// already pass served logs through runtime/redact; the dashboard now
// does the same, so a secret value that lands in a transcript never
// crosses the wire. The store on disk stays raw — the agent's own
// resume reads it — only the HTTP serve path is scrubbed.
package dashboard

import (
	"os"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/secrets"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
)

// minStreamHold is the floor for the raw stream's sliding window: a
// token pattern (a PEM private-key block runs to a few KiB) can match
// longer than any known value, so the held-back edge covers the
// longest pattern too, not just the longest secret.
const minStreamHold = 8192

// logRedactor is the dashboard's serve-time redactor: the known secret
// values plus the window hold the raw log stream keeps back so a match
// straddling two chunks is still caught.
type logRedactor struct {
	r    *redact.Redactor
	hold int
}

// apply returns s with every known value and token pattern replaced.
// A nil *logRedactor (or a nil inner Redactor) is the identity.
func (lr *logRedactor) apply(s string) string {
	if lr == nil {
		return s
	}
	return lr.r.Apply(s)
}

// holdBytes is how many trailing bytes of a chunk the raw stream must
// keep for the next one before it is safe to write.
func (lr *logRedactor) holdBytes() int {
	if lr == nil {
		return 0
	}
	return lr.hold
}

// buildLogRedactor collects the known secret values the same way
// loopd does — the process env plus every store file small enough for
// the redactor — and returns the redactor with the hold sized to the
// longest match it can make (a known value or minStreamHold, whichever
// is larger).
func buildLogRedactor(store *secrets.Store) *logRedactor {
	var values []string
	values = append(values, redact.FromEnv(os.Environ())...)
	if store != nil {
		values = append(values, redact.FromDir(store.Root())...)
	}
	hold := minStreamHold
	for _, v := range values {
		if len(v)+1 > hold {
			hold = len(v) + 1
		}
	}
	return &logRedactor{r: redact.New(values), hold: hold}
}

// refreshRedactor rebuilds the redactor from the current store and
// environment. Called once at startup and after every secret add or
// remove, so a value stored after boot is redacted from the next
// response on (an open SSE stream keeps the redactor it seeded with).
func (s *Server) refreshRedactor() {
	s.logRedact.Store(buildLogRedactor(s.secrets.store))
}

// scrub returns the current redactor, never nil: a Server built as a
// bare struct literal (tests) gets the identity.
func (s *Server) scrub() *logRedactor {
	if lr := s.logRedact.Load(); lr != nil {
		return lr
	}
	return &logRedactor{}
}