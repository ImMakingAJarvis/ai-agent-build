package dashboard

import (
	"bytes"
	"strings"
	"testing"
)

// The full pages of the dashboard. Section fragments (sections.html,
// jobs-section.html, job-log-content.html, approvals.html) are htmx
// partials swapped into a page and do not carry navigation.
var fullPages = []string{
	"index.html",
	"resources.html",
	"kanban.html",
	"logs.html",
	"moebench.html",
	"planning.html",
	"planningplan.html",
	"map.html",
	"secrets.html",
	"mcptokens.html",
	"users.html",
	"improvements.html",
	"notes.html",
	"notesfile.html",
	"errors.html",
	"failed.html",
	"job-log.html",
}

// TestTopNavOnEveryPage: every full page includes the shared navigation
// strip (improve job dashboard-shell, 2026-12-12 — before it each page
// had its own header and back-link set, so navigation was inconsistent).
func TestTopNavOnEveryPage(t *testing.T) {
	for _, name := range fullPages {
		src, err := templatesFS.ReadFile("templates/" + name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(string(src), `{{template "topnav"}}`) {
			t.Errorf("%s does not include the shared topnav", name)
		}
	}
}

// TestTopNavRendersAllLinks checks the partial itself: one link per main
// page (every page one click from every other), plus the external Grafana
// link. Relative hrefs everywhere else — no localhost or loopback URLs in
// anything user-visible.
func TestTopNavRendersAllLinks(t *testing.T) {
	tmpl, err := parseTemplates(t)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "topnav", nil); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, `class="sitenav"`) {
		t.Errorf("nav markup missing sitenav class:\n%s", out)
	}
	for _, want := range []string{
		`href="/">Queue</a>`,
		`href="/resources">Resources</a>`,
		`href="/kanban">Kanban</a>`,
		`href="/logs">Logs</a>`,
		`href="/channels">Channels</a>`,
		`href="/benchmarks">Benchmarks</a>`,
		`href="/planning">Planning</a>`,
		`href="/map">Map</a>`,
		// External link to the Grafana dashboard (improve job
		// grafana-dashboard-data-check, 2026-12-14): LAN address, new
		// tab, never a loopback URL.
		`href="http://111.1.2.27:3000/d/home-ai-dashboard"`,
		`>Metrics</a>`,
		`href="/secrets">Secrets</a>`,
		`href="/mcp-tokens">MCP tokens</a>`,
		`href="/users">Users</a>`,
		`href="/improvements">Improvements</a>`,
		`href="/notes">Notes</a>`,
		`href="/errors">Errors</a>`,
		`href="/failed">Failed</a>`,
		`href="/settings">Settings</a>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("nav missing link %q", want)
		}
	}
	if strings.Contains(out, "localhost") || strings.Contains(out, "127.0.0.1") {
		t.Errorf("nav contains a loopback URL:\n%s", out)
	}
}

// TestIndexAndLogsRenderWithTopNav executes two full pages end to end and
// checks the strip actually renders inside them.
func TestIndexAndLogsRenderWithTopNav(t *testing.T) {
	tmpl, err := parseTemplates(t)
	if err != nil {
		t.Fatal(err)
	}
	pages := []struct {
		name string
		data any
	}{
		{"index.html", map[string]any{"GalleryURL": "http://111.1.2.27:8120"}},
		{"logs.html", nil},
	}
	for _, p := range pages {
		var buf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&buf, p.name, p.data); err != nil {
			t.Fatalf("%s: %v", p.name, err)
		}
		if !strings.Contains(buf.String(), `class="sitenav"`) {
			t.Errorf("%s rendered without the shared nav", p.name)
		}
	}
}

// TestMetricsURL: the nav's Metrics link defaults to the LAN Grafana
// address (never loopback, standing rule) and honours JARVIS_GRAFANA_URL.
func TestMetricsURL(t *testing.T) {
	t.Setenv("JARVIS_GRAFANA_URL", "")
	if got := metricsURL(); got != "http://111.1.2.27:3000/d/home-ai-dashboard" {
		t.Errorf("default metricsURL = %q", got)
	}
	t.Setenv("JARVIS_GRAFANA_URL", "http://grafana.internal:3000/d/home-ai-dashboard")
	if got := metricsURL(); got != "http://grafana.internal:3000/d/home-ai-dashboard" {
		t.Errorf("override metricsURL = %q", got)
	}
}
