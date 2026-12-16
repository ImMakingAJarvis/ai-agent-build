package dashboard

import (
	"strings"
	"testing"
)

// The lightweight header's engine dot must know about the brain-swap window
// (imp-20261214-744218): during a legitimate window the health probe fails,
// but the header must not claim "Engine unreachable" — it shows the paused
// state in warn tone, matching the machine panel's swap state.
func renderLightweight(t *testing.T, st LightweightState) string {
	t.Helper()
	tmpl, err := parseTemplates(t)
	if err != nil {
		t.Fatalf("parse templates: %v", err)
	}
	var sb strings.Builder
	if err := tmpl.ExecuteTemplate(&sb, "lightweight-content", st); err != nil {
		t.Fatalf("execute lightweight-content: %v", err)
	}
	return sb.String()
}

func TestLightweightEngineDotSwapAware(t *testing.T) {
	// Window open, engine probe failing -> paused, warn tone, not unreachable.
	out := renderLightweight(t, LightweightState{
		OllamaHealthy: false,
		SwapOpen:      true,
		SwapDetail:    "2026-12-14 21:03 UTC — for cap:img",
	})
	if !strings.Contains(out, "Engine paused — swap window open") {
		t.Errorf("window open + unhealthy: want paused wording, got:\n%s", head(out))
	}
	if !strings.Contains(out, `class="status-dot warn"`) {
		t.Error("window open + unhealthy: want warn dot")
	}
	if !strings.Contains(out, "2026-12-14 21:03 UTC") {
		t.Error("window open: want the swap detail rendered in parentheses")
	}
	if strings.Contains(out, "Engine unreachable") {
		t.Error("window open: must not claim the engine is unreachable")
	}

	// No window, probe failing -> unreachable (unchanged behavior).
	out = renderLightweight(t, LightweightState{OllamaHealthy: false})
	if !strings.Contains(out, "Engine unreachable") {
		t.Errorf("no window + unhealthy: want unreachable, got:\n%s", head(out))
	}
	if !strings.Contains(out, `class="status-dot unhealthy"`) {
		t.Error("no window + unhealthy: want unhealthy dot")
	}

	// Healthy engine wins regardless of window state.
	out = renderLightweight(t, LightweightState{OllamaHealthy: true, SwapOpen: true})
	if !strings.Contains(out, "Engine healthy") {
		t.Error("healthy engine: want healthy wording even with a window open")
	}
}

func head(s string) string {
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}