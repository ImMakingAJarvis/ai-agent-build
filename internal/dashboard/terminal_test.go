package dashboard

import (
	"net/http/httptest"
	"testing"
)

func TestTerminalRedirect(t *testing.T) {
	for host, want := range map[string]string{
		"111.1.2.27:8080": "https://111.1.2.27:7444/",
		"HomeAI.local":    "https://HomeAI.local:7444/",
		"[fd58::1]:8080":  "https://[fd58::1]:7444/",
	} {
		r := httptest.NewRequest("GET", "/terminal", nil)
		r.Host = host
		w := httptest.NewRecorder()
		handleTerminal(w, r)
		if got := w.Header().Get("Location"); got != want {
			t.Errorf("%s -> %q, want %q", host, got, want)
		}
	}
}
