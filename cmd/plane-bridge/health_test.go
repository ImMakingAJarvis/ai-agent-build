package main

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/boardoutbox"
)

// /healthz keeps "ok" first (what probes check) and reports the board
// outbox depth; /metrics has the same numbers for Prometheus.
func TestHealthAndMetricsReportOutboxDepth(t *testing.T) {
	ob, err := boardoutbox.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := ob.Enqueue(boardoutbox.Write{Op: boardoutbox.OpComment, Item: "ELR-69", HTML: "<p>x</p>"}); err != nil {
			t.Fatal(err)
		}
	}
	s := &boardoutbox.Syncer{Outbox: ob}

	rec := httptest.NewRecorder()
	writeHealth(rec, s)
	body := rec.Body.String()
	if !strings.HasPrefix(body, "ok\n") || !strings.Contains(body, "outbox_pending=3\n") || !strings.Contains(body, "outbox_dead=0\n") {
		t.Fatalf("healthz body = %q", body)
	}

	rec = httptest.NewRecorder()
	writeMetrics(rec, s)
	if m := rec.Body.String(); !strings.Contains(m, "jarvis_board_outbox_pending 3\n") || !strings.Contains(m, "# TYPE jarvis_board_outbox_sent_total counter") {
		t.Fatalf("metrics = %q", m)
	}

	rec = httptest.NewRecorder()
	writeHealth(rec, nil)
	if got := rec.Body.String(); got != "ok\noutbox_sync=off\n" {
		t.Fatalf("healthz with syncer off = %q", got)
	}
}
