package dashboard

import (
	"strings"
	"testing"
)

// TestStatsPageWithoutPostgres: on a box (or in a test) with no reader
// credentials the page must still render — 200, the four panel titles,
// each panel's SQL and an error line — never a 500 and never a hang.
func TestStatsPageWithoutPostgres(t *testing.T) {
	s := newTestServer(t)
	body := moeGet(t, s, "/stats")
	for _, want := range []string{
		"Job stats",
		"Runs per model, per day",
		"Runs per driver, per day",
		"Failures per day",
		"Top error first lines",
		"SELECT", // the embedded SQL is on the page even when the query fails
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /stats body missing %q", want)
		}
	}
	if strings.Contains(body, "render error") {
		t.Errorf("GET /stats hit a render error")
	}
}

// TestStatsPageRender feeds the template fixture panels — a row, a NULL,
// an interval, an error panel — and checks the pieces the page promises:
// aligned numeric headers, formatted cells, the SQL toggle.
func TestStatsPageRender(t *testing.T) {
	s := newTestServer(t)
	page := statsPage{Panels: []statsPanel{
		{
			Title: "Runs per model, per day",
			Sub:   "fixture",
			SQL:   "SELECT 1;",
			Headers: []statsHeader{
				{Name: "day"}, {Name: "model"}, {Name: "runs", Num: true},
				{Name: "wall_total"}, {Name: "cost_usd", Num: true},
			},
			Rows: [][]string{
				{"2026-12-14", "qwen4", "2", "0h40m0s", "0.300000"},
				{"2026-12-13", "sonnet", "1", "—", "1.500000"},
			},
		},
		{
			Title: "Failures per day",
			Sub:   "fixture",
			SQL:   "SELECT count(*) FROM job_events;",
			Err:   "jobs database unreachable: connection refused",
		},
	}}
	var buf strings.Builder
	if err := s.tmpl.ExecuteTemplate(&buf, "stats", page); err != nil {
		t.Fatalf("render stats: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		`<th class="num">runs</th>`,
		"<td class=\"num\">2</td>",
		"<td>0h40m0s</td>",
		"<td>—</td>",
		"SELECT count(*) FROM job_events;",
		"jobs database unreachable",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered page missing %q", want)
		}
	}
}

func TestFormatIntervalMicros(t *testing.T) {
	for _, tc := range []struct {
		micros int64
		want   string
	}{
		{0, "0s"},
		{45 * 1000000, "45s"},
		{(20*60 + 40) * 1000000, "20m40s"},
		{(3600*1000000)*2 + 90*1000000, "2h1m30s"},
		{(24 * 3600) * 1000000, "1d0h0m0s"},
	} {
		if got := formatIntervalMicros(tc.micros); got != tc.want {
			t.Errorf("formatIntervalMicros(%d) = %q, want %q", tc.micros, got, tc.want)
		}
	}
}

func TestFormatStatValue(t *testing.T) {
	if got := formatStatValue(nil); got != "—" {
		t.Errorf("nil = %q", got)
	}
	if got := formatStatValue([]byte{}); got != "—" {
		t.Errorf("empty []byte = %q", got)
	}
	if got := formatStatValue(int64(42)); got != "42" {
		t.Errorf("int64 = %q", got)
	}
	if got := formatStatValue([]byte("0.300000")); got != "0.300000" {
		t.Errorf("[]byte = %q", got)
	}
}