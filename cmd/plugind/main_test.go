package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin/host"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// echoPlugin stands in for the first real plugin (plg-6): a manifest with
// one enum field, so the stored-values validation has something to reject.
type echoPlugin struct{}

func (echoPlugin) Manifest() plugin.Manifest {
	return plugin.Manifest{
		ID:      "echo",
		Name:    "Echo",
		Summary: "logs what it hears",
		Listens: []string{"plugin.echo.#"},
		Settings: []plugin.Field{
			{Key: "level", Label: "Level", Type: plugin.TypeEnum, Options: []string{"info", "debug"}},
		},
	}
}

func (echoPlugin) Handle(context.Context, plugin.Delivery, plugin.Env) error { return nil }

// nullSource is the broker seam: nothing to reconcile, no deliveries.
type nullSource struct{}

func (nullSource) Ensure(string, []string, []string) error { return nil }
func (nullSource) Consume(context.Context, string, int) (<-chan host.Msg, error) {
	return make(chan host.Msg), nil
}

func newTestHost(t *testing.T) *host.Host {
	t.Helper()
	h, err := host.New(host.Config{Plugins: []plugin.Plugin{echoPlugin{}}, Source: nullSource{}})
	if err != nil {
		t.Fatalf("host: %v", err)
	}
	return h
}

func TestValidateStoredRejectsUnusableValues(t *testing.T) {
	plugs := []plugin.Plugin{echoPlugin{}}
	cases := []struct {
		name   string
		values map[string]any
		want   []string
	}{
		{"no entry", nil, nil},
		{"good value", map[string]any{"level": "debug"}, nil},
		{"not an option", map[string]any{"level": "loud"}, []string{"echo"}},
		{"undeclared key", map[string]any{"loudness": 3}, []string{"echo"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := settings.Settings{}
			if c.values != nil {
				s.Plugins = map[string]settings.PluginConfig{"echo": {Values: c.values}}
			}
			got := validateStored(plugs, s, nil)
			if len(got) != len(c.want) {
				t.Fatalf("validateStored = %v, want %v", got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("validateStored = %v, want %v", got, c.want)
				}
			}
		})
	}
}

func TestMuxSurface(t *testing.T) {
	mux := newMux(newTestHost(t))

	health := httptest.NewRecorder()
	mux.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if health.Code != http.StatusOK || strings.TrimSpace(health.Body.String()) != "ok" {
		t.Errorf("/healthz = %d %q", health.Code, health.Body.String())
	}

	list := httptest.NewRecorder()
	mux.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/plugins", nil))
	if list.Code != http.StatusOK {
		t.Fatalf("/plugins = %d", list.Code)
	}
	var rows []host.Status
	if err := json.Unmarshal(list.Body.Bytes(), &rows); err != nil {
		t.Fatalf("/plugins body: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != "echo" {
		t.Fatalf("/plugins = %s", list.Body.String())
	}
	// The manifest default is off, so the row reports it as disabled and
	// the health endpoint answers 200 for it.
	if rows[0].State != host.StateDisabled {
		t.Errorf("state = %q, want %q", rows[0].State, host.StateDisabled)
	}
	one := httptest.NewRecorder()
	mux.ServeHTTP(one, httptest.NewRequest(http.MethodGet, "/plugins/echo/health", nil))
	if one.Code != http.StatusOK {
		t.Errorf("/plugins/echo/health = %d", one.Code)
	}
	unknown := httptest.NewRecorder()
	mux.ServeHTTP(unknown, httptest.NewRequest(http.MethodGet, "/plugins/nope/health", nil))
	if unknown.Code != http.StatusNotFound {
		t.Errorf("/plugins/nope/health = %d, want 404", unknown.Code)
	}
}

func TestMetricsCarryThePlannedSeries(t *testing.T) {
	fam, err := pluginRegistry(newTestHost(t)).Gather()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, f := range fam {
		for _, m := range f.GetMetric() {
			var labels []string
			for _, lp := range m.GetLabel() {
				labels = append(labels, lp.GetName()+"="+lp.GetValue())
			}
			seen[f.GetName() + "{" + strings.Join(labels, ",") + "}"] = true
		}
	}
	// An empty registry publishes nothing (no series for a plugin that is
	// not registered); the names and labels are what the plan fixes.
	for _, want := range []string{
		"jarvis_plugin_deliveries_total{plugin=echo,result=ok}",
		"jarvis_plugin_deliveries_total{plugin=echo,result=failed}",
		"jarvis_plugin_deliveries_total{plugin=echo,result=skipped}",
		"jarvis_plugin_tripped{plugin=echo}",
	} {
		if !seen[want] {
			t.Errorf("missing series %s (got %v)", want, seen)
		}
	}
}

// The registry plugind serves is its own: a scrape never disturbs another
// service's series in the shared default registry.
func TestMetricsRegistryIsPrivate(t *testing.T) {
	reg := pluginRegistry(newTestHost(t))
	if _, err := prometheus.DefaultGatherer.Gather(); err != nil {
		t.Fatalf("default registry: %v", err)
	}
	if reg == prometheus.DefaultRegisterer {
		t.Fatal("plugind registered into the default registry")
	}
}