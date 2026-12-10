// connections_test.go covers the Connections and Plugins pages (card
// m9-6e). It also carries the Connections methods of the five test
// stubs defined in the other test files of this package: the Client
// interface grew with card m9-6e, and those files are not on this
// card's list, so the compatibility methods live here — a method on a
// package-local type may be defined in any file of the package.
package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The stubs' Connections methods: none of them reads the topology feed,
// so they answer the empty graph. fakeClient, overviewClient,
// waitingClient and queueClient have value receivers; actionClient is
// always used through a pointer.
func (fakeClient) Connections(context.Context) (Conns, error) { return Conns{}, nil }
func (overviewClient) Connections(context.Context) (Conns, error) {
	return Conns{}, nil
}
func (waitingClient) Connections(context.Context) (Conns, error) { return Conns{}, nil }
func (queueClient) Connections(context.Context) (Conns, error) { return Conns{}, nil }
func (c *actionClient) Connections(context.Context) (Conns, error) { return Conns{}, nil }

// connsClient is a Client whose Connections answer the test controls.
type connsClient struct {
	c   Conns
	err error
}

func (c connsClient) Overview(context.Context) (Overview, error) { return Overview{}, nil }
func (c connsClient) Waiting(context.Context) (Waiting, error) { return Waiting{}, nil }
func (c connsClient) Events(context.Context) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
func (c connsClient) Queue(context.Context) (Queue, error) { return Queue{}, nil }
func (c connsClient) Order(context.Context, []string) error { return nil }
func (c connsClient) Hold(context.Context, string, string) error { return nil }
func (c connsClient) Release(context.Context, string) error { return nil }
func (c connsClient) SetClass(context.Context, string, string) error { return nil }
func (c connsClient) Connections(context.Context) (Conns, error) { return c.c, c.err }

// sampleConns is the graph the pages render: loopd, the engine, and two
// plugin subscribers, each linked back to loopd.
func sampleConns() Conns {
	return Conns{
		Nodes: []ConnNode{
			{ID: "loopd", Type: "loopd", Name: "dev"},
			{ID: "engine", Type: "engine", Name: "http://127.0.0.1:11434",
				Detail: "2 models", Since: "2026-12-08T22:14:03Z"},
			{ID: "plugin-s1", Type: "plugin", Name: "s1",
				Detail: "18442 events, 0 dropped", Since: "2026-12-08T22:14:05Z",
				LastEvent: "engine/42"},
			{ID: "plugin-s2", Type: "plugin", Name: "s2",
				Detail: "311 events, 12 dropped", Since: "2026-12-08T22:14:06Z"},
		},
		Edges: []Edge{
			{From: "loopd", To: "engine"},
			{From: "loopd", To: "plugin-s1"},
			{From: "loopd", To: "plugin-s2"},
		},
	}
}

// connsBody renders target through the shell with client c and returns
// the body (the LoopbackOnly guard needs a loopback RemoteAddr).
func connsBody(t *testing.T, c Client, target string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.RemoteAddr = "127.0.0.1:44444"
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d: %s", target, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestConnectionsPageGraph(t *testing.T) {
	body := connsBody(t, connsClient{c: sampleConns()}, "/ui/connections")
	for _, want := range []string{
		"<svg",
		"dev",
		"http://127.0.0.1:11434",
		"2 models",
		">s1<",
		">s2<",
		"<time datetime=",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("connections page missing %q", want)
		}
	}
	if n := strings.Count(body, "<line "); n != 3 {
		t.Errorf("connections page: %d edge lines, want 3", n)
	}
}

func TestPluginsPageRows(t *testing.T) {
	body := connsBody(t, connsClient{c: sampleConns()}, "/ui/plugins")
	for _, want := range []string{
		">s1<",
		">s2<",
		"18442",
		"311",
		"engine/42",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("plugins page missing %q", want)
		}
	}
	// The counters parse back out of the Detail: 18442 events, 0
	// dropped for s1 and 311 events, 12 dropped for s2.
	if !strings.Contains(body, `<td class="num">0</td>`) {
		t.Errorf("plugins page missing the 0-dropped cell")
	}
	if !strings.Contains(body, `<td class="num">12</td>`) {
		t.Errorf("plugins page missing the 12-dropped cell")
	}
}

func TestPluginsPageEmpty(t *testing.T) {
	c := Conns{
		Nodes: []ConnNode{
			{ID: "loopd", Type: "loopd", Name: "dev"},
			{ID: "engine", Type: "engine", Name: "http://127.0.0.1:11434"},
		},
	}
	body := connsBody(t, connsClient{c: c}, "/ui/plugins")
	if !strings.Contains(body, "no-plugins") || !strings.Contains(body, "No plugins") {
		t.Errorf("plugins page with no subscribers missing the empty state: %s", body)
	}
	if strings.Contains(body, "<table") {
		t.Errorf("plugins page with no subscribers rendered a table")
	}
}