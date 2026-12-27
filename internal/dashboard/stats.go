package dashboard

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/infra"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// /stats is the jobs-database statistics page (pgq-24): what the runs cost
// and how long they took, per model and per driver per day, plus the
// failure picture. Every panel carries the SQL that produced it — the same
// queries live in internal/jobdb/queries/stats_*.sql, are tested against a
// real Postgres (scripts/test-pg) and are documented in
// docs/jobs-database.md.
//
// The page reads through the read-only role (jarvis_reader), never the
// application role: a stats bug must not be able to write to the job
// store. When Postgres is not configured or is down the page still
// renders — each panel shows its error and its SQL — because the SQL is
// the answer a reader wants even when the data cannot be fetched.

// statsHeader is one column of a panel table.
type statsHeader struct {
	Name string
	Num  bool // right-align: counts, money, energy
}

// statsPanel is one table on the page plus its query.
type statsPanel struct {
	Title   string
	Sub     string
	SQL     string
	Headers []statsHeader
	Rows    [][]string
	Err     string
}

// statsBanner says, above the panels, which source they read and whether
// that source holds anything. Without it a dark job database renders four
// honest-but-empty tables that read as "the queue has done nothing", while
// the file-backed store the queue actually runs on holds thousands of jobs
// (2026-12-22 audit: postgres jobs 0 rows / job_runs 0 rows, files 2642
// jobs). The page must not be able to say less than that.
type statsBanner struct {
	Class string // "warn" (dark or unreadable) or "ok"
	Text  string
}

// statsPage is the template's input.
type statsPage struct {
	Banner statsBanner
	// DBLabel heads the database panels; FileLabel heads the file-store
	// panels, which are rendered only when the database section cannot
	// answer (dark or unreadable) — see gatherStats.
	DBLabel    string
	FileLabel  string
	Panels     []statsPanel
	FilePanels []statsPanel
}

// statsPanelDefs are the four panels in display order. The query names
// index internal/jobdb/queries/stats_<name>.sql.
var statsPanelDefs = []struct {
	name, title, sub string
}{
	{"model_daily", "Runs per model, per day",
		"Last 30 days of job_runs: runs, wall time (total and median), tokens in and out, cost, kWh and power cost, grouped by model and day."},
	{"driver_daily", "Runs per driver, per day",
		"The same day-of totals grouped by driver instead of model."},
	{"failures_daily", "Failures per day",
		"Jobs that reached failed, from the job_events ledger, last 30 days."},
	{"top_errors", "Top error first lines",
		"The 10 most common first lines of failed jobs' recorded errors over the last 7 days."},
}

// readerPool opens (once) the read-only pool the stats pages use. The DSN
// comes from infra.PostgresReaderDSN — $JARVIS_PG_DSN still wins — so a
// node pointed at another server follows it. A failed open is not cached:
// the page retries on the next request and shows the error meanwhile.
var (
	readerPoolMu sync.Mutex
	readerPool   *pgxpool.Pool
)

func statsReader(ctx context.Context) (*pgxpool.Pool, error) {
	readerPoolMu.Lock()
	defer readerPoolMu.Unlock()
	if readerPool != nil {
		return readerPool, nil
	}
	dsn, err := infra.PostgresReaderDSN()
	if err != nil {
		return nil, fmt.Errorf("jobs database not configured: %w", err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("jobs database: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("jobs database unreachable: %w", err)
	}
	readerPool = pool
	return pool, nil
}

// handleStatsPage serves GET /stats.
func (s *Server) handleStatsPage(w http.ResponseWriter, r *http.Request) {
	data := s.gatherStats(r.Context())
	var buf strings.Builder
	if err := s.tmpl.ExecuteTemplate(&buf, "stats", data); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(buf.String()))
}

// gatherStats runs the four database panel queries and, when that section
// cannot answer, builds the same picture from the file-backed store. Each
// database panel is independent: a query error (or no pool at all) lands in
// that panel's Err and the rest still render.
func (s *Server) gatherStats(ctx context.Context) statsPage {
	out := make([]statsPanel, 0, len(statsPanelDefs))
	dbErr := ""
	for _, d := range statsPanelDefs {
		p := statsPanel{Title: d.title, Sub: d.sub}
		sqlText, err := jobdb.Query("stats_" + d.name)
		if err != nil {
			p.Err = err.Error()
			dbErr = err.Error()
			out = append(out, p)
			continue
		}
		p.SQL = sqlText
		pool, err := statsReader(ctx)
		if err != nil {
			p.Err = err.Error()
			dbErr = err.Error()
			out = append(out, p)
			continue
		}
		p.Headers, p.Rows, err = runStatsQuery(ctx, pool, sqlText)
		if err != nil {
			p.Err = err.Error()
			dbErr = err.Error()
		}
		out = append(out, p)
	}

	page := statsPage{Panels: out, DBLabel: "Jobs database (PostgreSQL, read-only role)"}

	// The file store is the cross-check: the numbers the queue actually
	// produced, read the same way the queue page reads them.
	jobs := s.getCachedJobData().agentJobs
	filePanels := fileStorePanels(jobs, statsWindowStart())
	fileTotal := len(jobs)

	// Is the database section answering? Unreadable, or readable but empty
	// (the dark store: the backend is in files mode, so nothing ever wrote
	// job rows). Either way the four panels above are empty and the page
	// has to say so instead of leaving four "No rows" tables.
	var banner statsBanner
	db := statsDBStatus(ctx)
	switch {
	case dbErr != "":
		banner = statsBanner{Class: "warn", Text: "The jobs database could not be read: " + dbErr +
			". The panels above are unavailable — they are not evidence that nothing ran. The file store holds " +
			pluralJobs(fileTotal) + "; the section below counts them."}
	case db.Empty:
		banner = statsBanner{Class: "warn", Text: fmt.Sprintf(
			"The jobs database is reachable but dark (%s). The queue runs in backend mode %q, on the file store, which holds %s — the file-store section below carries the real numbers.",
			db.Detail, statsBackendMode(), pluralJobs(fileTotal))}
	default:
		banner = statsBanner{Class: "ok", Text: fmt.Sprintf(
			"Reading the jobs database (%s), backend mode %q. The file store holds %s.",
			db.Detail, statsBackendMode(), pluralJobs(fileTotal))}
	}
	page.Banner = banner

	// Only show the file-store section when the database section cannot
	// answer for the window; a live database already has these numbers.
	if dbErr != "" || db.Empty {
		page.FileLabel = "File-backed store (what the queue actually runs on)"
		page.FilePanels = filePanels
	}
	return page
}

// statsWindowStart is the 30-day window the database panels use, so the
// file-store cross-check covers exactly the same days.
func statsWindowStart() time.Time { return time.Now().Add(-30 * 24 * time.Hour) }

// dbStatus is what one probe of the job database says about itself.
type dbStatus struct {
	Empty  bool   // answered, but holds no job or run rows at all
	Detail string // "job_runs 0 rows, jobs 0 rows" or the latest run's day
}

// statsDBEmpty counts the two tables the panels read. One cheap query, so
// the page can tell "no runs in the last 30 days" apart from "this
// database has never been written to" — the two look identical in four
// empty tables.
func statsDBStatus(ctx context.Context) dbStatus {
	pool, err := statsReader(ctx)
	if err != nil {
		return dbStatus{Detail: err.Error()}
	}
	var jobs, runs int64
	var latest *time.Time
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err = pool.QueryRow(qctx, `SELECT (SELECT count(*) FROM jobs),
	       (SELECT count(*) FROM job_runs),
	       (SELECT max(started_at) FROM job_runs)`).Scan(&jobs, &runs, &latest)
	if err != nil {
		return dbStatus{Detail: err.Error()}
	}
	if jobs == 0 && runs == 0 {
		return dbStatus{Empty: true, Detail: "job_runs 0 rows, jobs 0 rows"}
	}
	if latest != nil {
		return dbStatus{Detail: fmt.Sprintf("%d runs, latest %s", runs, latest.Format("2006-01-02"))}
	}
	return dbStatus{Detail: fmt.Sprintf("%d runs, %d jobs", runs, jobs)}
}

// statsBackendMode is the store's effective backend mode ("files", "dual",
// "db", "dbonly"): the reason a dark database may be expected rather than
// broken.
func statsBackendMode() string {
	st, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		return "unknown"
	}
	return string(st.Mode())
}

// pluralJobs renders a job count the way the rest of the UI counts them.
func pluralJobs(n int) string {
	if n == 1 {
		return "1 job"
	}
	return strconv.Itoa(n) + " jobs"
}

// statsNumCols are the columns rendered right-aligned.
var statsNumCols = map[string]bool{
	"runs": true, "failures": true, "tokens_in": true, "tokens_out": true,
	"cost_usd": true, "kwh": true, "power_cost_usd": true,
	"jobs": true, "done": true, "failed": true, "open": true,
}

// runStatsQuery runs one panel query and formats every cell to a string.
// Headers come from the result's field names, so the SQL and the table
// cannot drift.
func runStatsQuery(ctx context.Context, pool *pgxpool.Pool, sqlText string) ([]statsHeader, [][]string, error) {
	rows, err := pool.Query(ctx, sqlText)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	fds := rows.FieldDescriptions()
	headers := make([]statsHeader, len(fds))
	for i, fd := range fds {
		headers[i] = statsHeader{Name: fd.Name, Num: statsNumCols[fd.Name]}
	}
	var out [][]string
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return headers, out, err
		}
		cells := make([]string, len(vals))
		for i, v := range vals {
			cells[i] = formatStatValue(v)
		}
		out = append(out, cells)
	}
	return headers, out, rows.Err()
}

// formatStatValue renders one cell. NULLs are an em dash; day-level
// timestamps render as dates; intervals as human durations; numerics keep
// the decimal text Postgres produced (no float rounding of a cost column).
func formatStatValue(v any) string {
	switch t := v.(type) {
	case nil:
		return "—"
	case time.Time:
		return t.Format("2006-01-02")
	case pgtype.Interval:
		if !t.Valid {
			return "—"
		}
		return formatIntervalMicros(t.Microseconds)
	case pgtype.Numeric:
		if !t.Valid {
			return "—"
		}
		v, err := t.Value()
		if err != nil {
			return "—"
		}
		return formatStatValue(v)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case []byte:
		if len(t) == 0 {
			return "—"
		}
		return string(t)
	case string:
		return t
	default:
		return fmt.Sprint(v)
	}
}

// formatIntervalMicros renders a Postgres interval as 1d2h3m4s-style text,
// dropping zero units and keeping at least one.
func formatIntervalMicros(micros int64) string {
	d := time.Duration(micros) * time.Microsecond
	if d <= 0 {
		return "0s"
	}
	days := int64(d / (24 * time.Hour))
	d -= time.Duration(days) * 24 * time.Hour
	hours := int64(d / time.Hour)
	d -= time.Duration(hours) * time.Hour
	mins := int64(d / time.Minute)
	d -= time.Duration(mins) * time.Minute
	secs := int64(d / time.Second)

	var b strings.Builder
	if days > 0 {
		fmt.Fprintf(&b, "%dd", days)
	}
	if hours > 0 || days > 0 {
		fmt.Fprintf(&b, "%dh", hours)
	}
	if mins > 0 || hours > 0 || days > 0 {
		fmt.Fprintf(&b, "%dm", mins)
	}
	fmt.Fprintf(&b, "%ds", secs)
	return b.String()
}

// fileStorePanels renders the same picture from the file-backed job store
// — the source the queue page reads and, in backend mode "files" (the
// default, and what this box runs), the only source anything writes. The
// database panels mirror these numbers once the job store is migrated;
// until then they are the page's real answer.
//
// Buckets are terminal states by the day the job finished: a job that ran
// more than once lands once per finished_at, which is what "runs" means
// here (the same definition job_runs uses).
func fileStorePanels(jobs []agentjob.Job, since time.Time) []statsPanel {
	type dayRow struct{ done, failed, skipped, other int }
	days := map[string]*dayRow{}
	models := map[string]int{}
	drivers := map[string]int{}
	var inWindow int

	for _, j := range jobs {
		at, ok := parseJobTime(j.FinishedAt)
		if !ok || at.Before(since) {
			continue
		}
		day := at.Format("2006-01-02")
		row := days[day]
		if row == nil {
			row = &dayRow{}
			days[day] = row
		}
		inWindow++
		switch j.Status {
		case agentjob.Done:
			row.done++
		case "failed":
			row.failed++
		case "skipped":
			row.skipped++
		default:
			row.other++
		}
		if m := j.Model; m != "" {
			models[m]++
		} else {
			models["(unknown)"]++
		}
		if d := j.RanWith; d != "" {
			drivers[d]++
		} else {
			drivers["(unknown)"]++
		}
	}

	out := make([]statsPanel, 0, 3)

	dayPanel := statsPanel{
		Title: "Runs per day",
		Sub: fmt.Sprintf("%s finished in the last 30 days, by the day they finished.",
			strconv.Itoa(inWindow)),
		Headers: []statsHeader{
			{Name: "day"}, {Name: "runs", Num: true}, {Name: "done", Num: true},
			{Name: "failed", Num: true}, {Name: "skipped", Num: true},
			{Name: "other", Num: true},
		},
	}
	for day, r := range days {
		total := r.done + r.failed + r.skipped + r.other
		dayPanel.Rows = append(dayPanel.Rows, []string{
			day, strconv.Itoa(total), strconv.Itoa(r.done), strconv.Itoa(r.failed),
			strconv.Itoa(r.skipped), strconv.Itoa(r.other),
		})
	}
	sortStatsRowsByDayDesc(dayPanel.Rows)
	out = append(out, dayPanel)
	out = append(out, statsByPanel("Runs per model", models,
		"Which model ran each job in the window (state.model)."))
	out = append(out, statsByPanel("Runs per driver", drivers,
		"Which driver ran each job in the window (state.ran_with)."))
	return out
}

// statsByPanel builds one grouped-count table, most common first.
func statsByPanel(title string, counts map[string]int, sub string) statsPanel {
	p := statsPanel{
		Title:   title,
		Sub:     sub,
		Headers: []statsHeader{{Name: title[len("Runs per "):]}, {Name: "runs", Num: true}},
	}
	for k, n := range counts {
		p.Rows = append(p.Rows, []string{k, strconv.Itoa(n)})
	}
	sort.SliceStable(p.Rows, func(i, j int) bool {
		a, _ := strconv.Atoi(p.Rows[i][1])
		b, _ := strconv.Atoi(p.Rows[j][1])
		if a != b {
			return a > b
		}
		return p.Rows[i][0] < p.Rows[j][0]
	})
	if len(p.Rows) > 20 {
		p.Rows = p.Rows[:20]
		p.Sub += " (top 20)"
	}
	return p
}

// parseJobTime reads a store timestamp. The store writes RFC3339 with
// seconds; sub-second and offset variants are accepted so a job from any
// writer counts, and an unparseable one is dropped rather than guessed at.
func parseJobTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// sortStatsRowsByDayDesc orders rows whose first cell is a YYYY-MM-DD day,
// newest first, ties broken by the day itself so the table is stable.
func sortStatsRowsByDayDesc(rows [][]string) {
	sort.SliceStable(rows, func(i, j int) bool { return rows[i][0] > rows[j][0] })
}
