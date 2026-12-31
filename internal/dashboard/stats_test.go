package dashboard

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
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

// TestFileStorePanels: the file-store cross-check counts the jobs that
// finished inside the window, buckets them by terminal state, and groups by
// model and driver. Jobs older than the window are not counted at all —
// that is the whole point of the panel.
func TestFileStorePanels(t *testing.T) {
	now := time.Now()
	day := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	job := func(id, status, model, driver, finished string) agentjob.Job {
		return agentjob.Job{
			Spec:  agentjob.Spec{ID: id},
			State: agentjob.State{Status: status, Model: model, RanWith: driver, FinishedAt: finished},
		}
	}
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	yesterday := dayStart.Add(-time.Hour).Format(time.RFC3339)
	jobs := []agentjob.Job{
		job("a", agentjob.Done, "jarvis-brain", "local", yesterday),
		job("b", "failed", "jarvis-brain", "local", yesterday),
		job("c", "skipped", "", "", yesterday),
		job("d", agentjob.Done, "sonnet", "sonnet", now.Format(time.RFC3339)),
		job("old", agentjob.Done, "jarvis-brain", "local", day(45*24*time.Hour)),
		job("unfin", agentjob.Parked, "", "", ""),
	}

	since := now.Add(-30 * 24 * time.Hour)
	panels := fileStorePanels(jobs, since)
	if len(panels) != 3 {
		t.Fatalf("got %d panels, want 3", len(panels))
	}

	days := panels[0]
	if len(days.Rows) != 2 {
		t.Fatalf("day rows = %v, want the two in-window days", days.Rows)
	}
	// d finished now (today); a, b finished 24h ago and c 25h ago (both
	// yesterday). Newest day first. Using now keeps the fixture valid just
	// after UTC midnight, when 2h ago would already be yesterday.
	if days.Rows[0][0] != now.Format("2006-01-02") {
		t.Errorf("newest day first: got %q", days.Rows[0][0])
	}
	if got := days.Rows[0][1:]; !reflect.DeepEqual(got, []string{"1", "1", "0", "0", "0"}) {
		t.Errorf("today counts = %v, want just d: 1 run, 1 done", got)
	}
	if got := days.Rows[1][1:]; !reflect.DeepEqual(got, []string{"3", "1", "1", "1", "0"}) {
		t.Errorf("yesterday counts = %v, want a,b,c: 3 runs, 1 done 1 failed 1 skipped", got)
	}

	models := panels[1]
	if models.Rows[0][0] != "jarvis-brain" || models.Rows[0][1] != "2" {
		t.Errorf("model grouping, most first = %v", models.Rows)
	}
	if !statsRowHas(models.Rows, "(unknown)", "1") {
		t.Errorf("a job with no model counts as (unknown): %v", models.Rows)
	}
	drivers := panels[2]
	if drivers.Rows[0][0] != "local" || drivers.Rows[0][1] != "2" {
		t.Errorf("driver grouping, most first = %v", drivers.Rows)
	}
}

// TestFileStorePanelsEmptyStore: a store with nothing in the window yields
// panels with no rows, which the template renders as its own empty line —
// never a panic and never a zero-row table that looks like data.
func TestFileStorePanelsEmptyStore(t *testing.T) {
	for _, p := range fileStorePanels(nil, time.Now().Add(-30*24*time.Hour)) {
		if len(p.Rows) != 0 {
			t.Errorf("%s: got rows %v, want none", p.Title, p.Rows)
		}
	}
}

// TestParseJobTime pins the timestamp forms the store writes and the two it
// must refuse rather than guess at.
func TestParseJobTime(t *testing.T) {
	for _, s := range []string{"2026-12-22T09:00:00Z", "2026-12-22T09:00:00.123Z", "2026-12-22T09:00:00"} {
		if _, ok := parseJobTime(s); !ok {
			t.Errorf("parseJobTime(%q) refused", s)
		}
	}
	for _, s := range []string{"", "yesterday", "12/22/2026"} {
		if _, ok := parseJobTime(s); ok {
			t.Errorf("parseJobTime(%q) accepted an unparseable time", s)
		}
	}
}

// TestStatsBannerDarkStoreRender: the page must say out loud that the
// database is dark and how many jobs the file store holds — four empty
// tables alone read as "nothing has run".
func TestStatsBannerDarkStoreRender(t *testing.T) {
	s := newTestServer(t)
	page := statsPage{
		Banner:    statsBanner{Class: "warn", Text: "The jobs database is reachable but dark (job_runs 0 rows, jobs 0 rows). The queue runs in backend mode \"files\" — the file store holds 2642 jobs."},
		DBLabel:   "Jobs database",
		Panels:    []statsPanel{{Title: "Runs per model, per day", Sub: "x"}},
		FileLabel: "File-backed store",
		FilePanels: []statsPanel{{
			Title: "Runs per day", Sub: "244 finished",
			Headers: []statsHeader{{Name: "day"}, {Name: "runs", Num: true}},
			Rows:    [][]string{{"2026-12-21", "244"}},
		}},
	}
	var buf strings.Builder
	if err := s.tmpl.ExecuteTemplate(&buf, "stats", page); err != nil {
		t.Fatalf("render stats: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		`class="banner warn"`,
		"reachable but dark",
		"2642 jobs",
		"File-backed store",
		"<td class=\"num\">244</td>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered page missing %q", want)
		}
	}
}

// statsRowHas reports whether a [name, count] row exists.
func statsRowHas(rows [][]string, name, count string) bool {
	for _, r := range rows {
		if r[0] == name && r[1] == count {
			return true
		}
	}
	return false
}

// TestStatsPageSeededFileStore walks the real handler path — GET /stats →
// the cached job data → the file store on disk → the panels → the template —
// with jobs in the store and no Postgres. This is the case the page got
// wrong: four empty database tables and no word about the 3 jobs that did
// run.
func TestStatsPageSeededFileStore(t *testing.T) {
	s := newTestServer(t)
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	today := time.Now().Format("2006-01-02")
	for i, job := range []struct {
		id, status, model string
	}{
		{"stats-seed-a", agentjob.Done, "jarvis-brain"},
		{"stats-seed-b", "failed", "jarvis-brain"},
		{"stats-seed-c", agentjob.Done, "sonnet"},
	} {
		if _, err := st.Ingest(agentjob.Spec{ID: job.id, Title: "seed " + job.id}); err != nil {
			t.Fatalf("ingest %s: %v", job.id, err)
		}
		if err := st.SetStatus(job.id, agentjob.State{
			Status: job.status, Model: job.model, RanWith: "local",
			FinishedAt: time.Now().Add(time.Duration(i) * time.Second).Format(time.RFC3339),
		}); err != nil {
			t.Fatalf("set status %s: %v", job.id, err)
		}
	}

	body := moeGet(t, s, "/stats")
	for _, want := range []string{
		`class="banner warn"`,    // no reader credentials here: say so
		"could not be read",      // ...and that the empty tables prove nothing
		"File-backed store",      // the cross-check section appears
		"3 jobs",                 // the store's real size
		"<td>" + today + "</td>", // the day the jobs finished on
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /stats missing %q", want)
		}
	}
	if !strings.Contains(body, `<td class="num">3</td>`) {
		t.Errorf("GET /stats missing the day's run count of 3")
	}
}
