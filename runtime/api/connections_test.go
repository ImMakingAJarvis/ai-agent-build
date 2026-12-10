// connections_test.go covers the topology feed (card m9-6d): the token
// guard, the hook snapshot with redacted names, and the nil-hook answer
// of the loopd node alone.
package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
)

// connServer builds a Server with Deps.Conns wired to the given snapshot,
// redacting the given values.
func connServer(t *testing.T, c Conns, values ...string) *Server {
	t.Helper()
	return New(Deps{
		Redactor: redact.New(values),
		Token:    testToken,
		Version:  "test",
		Conns:    func() Conns { return c },
	})
}

// decodeConns reads the GET /v1/connections answer.
func decodeConns(t *testing.T, body string) Conns {
	t.Helper()
	var c Conns
	if err := json.Unmarshal([]byte(body), &c); err != nil {
		t.Fatalf("decode body %q: %v", body, err)
	}
	return c
}

func TestConnectionsRequiresToken(t *testing.T) {
	s := connServer(t, Conns{})
	rec := getNoToken(t, s.Handler(), "/v1/connections")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: code = %d, want 401", rec.Code)
	}
}

func TestConnectionsHookSnapshot(t *testing.T) {
	// The hook answers the loopd node, an engine and two plugins, with
	// loopd->node edges; one name holds a secret the Redactor must eat.
	s := connServer(t, Conns{
		Nodes: []ConnNode{
			{ID: "loopd", Type: "loopd", Name: "test", Since: "2026-12-09T10:00:00Z"},
			{ID: "engine", Type: "engine", Name: "brain", Detail: "qwen 128K ctx"},
			{ID: "plugin-alpha", Type: "plugin", Name: "token=secret-alpha", Since: "2026-12-09T10:01:00Z"},
			{ID: "plugin-beta", Type: "plugin", Name: "beta", LastEvent: "engine/42"},
		},
		Edges: []Edge{
			{From: "loopd", To: "engine"},
			{From: "loopd", To: "plugin-alpha"},
			{From: "loopd", To: "plugin-beta"},
		},
	}, "secret-alpha")
	rec := getWithToken(t, s.Handler(), "/v1/connections")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	c := decodeConns(t, rec.Body.String())
	if len(c.Nodes) != 4 || len(c.Edges) != 3 {
		t.Fatalf("nodes = %d, edges = %d, want 4 and 3", len(c.Nodes), len(c.Edges))
	}
	// The engine and plugin nodes are the hook's, loopd->node edges intact.
	if c.Nodes[1].Type != "engine" || c.Nodes[1].Detail != "qwen 128K ctx" {
		t.Errorf("engine node = %+v, want detail preserved", c.Nodes[1])
	}
	if c.Nodes[3].LastEvent != "engine/42" {
		t.Errorf("plugin-beta last_event = %q, want engine/42", c.Nodes[3].LastEvent)
	}
	for _, e := range c.Edges {
		if e.From != "loopd" {
			t.Errorf("edge %+v does not start at loopd", e)
		}
	}
	// Name redaction: the secret never appears in the body.
	if got := rec.Body.String(); strings.Contains(got, "secret-alpha") {
		t.Errorf("body leaks the secret: %s", got)
	}
	if c.Nodes[2].Name == "token=secret-alpha" {
		t.Errorf("plugin-alpha name not redacted: %q", c.Nodes[2].Name)
	}
}

func TestConnectionsNilHook(t *testing.T) {
	s := New(Deps{
		Redactor: redact.New(nil),
		Token:    testToken,
		Version:  "1.2.3",
	})
	rec := getWithToken(t, s.Handler(), "/v1/connections")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	c := decodeConns(t, rec.Body.String())
	if len(c.Nodes) != 1 || len(c.Edges) != 0 {
		t.Fatalf("nodes = %d, edges = %d, want 1 and 0", len(c.Nodes), len(c.Edges))
	}
	n := c.Nodes[0]
	if n.ID != "loopd" || n.Type != "loopd" {
		t.Errorf("node = %+v, want id and type loopd", n)
	}
	if n.Name != "1.2.3" {
		t.Errorf("name = %q, want the loopd version", n.Name)
	}
}

// contains reports whether s contains sub.
func contains(s, sub string) bool {
	return len(s) >= len(sub) && indexOf(s, sub) >= 0
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}