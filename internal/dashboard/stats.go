package dashboard

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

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

// statsPage is the template's input.
type statsPage struct {
	Panels []statsPanel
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
	data := statsPage{Panels: gatherStats(r.Context())}
	var buf strings.Builder
	if err := s.tmpl.ExecuteTemplate(&buf, "stats", data); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(buf.String()))
}

// gatherStats runs the four panel queries. Each panel is independent: a
// query error (or no pool at all) lands in that panel's Err and the rest
// still render.
func gatherStats(ctx context.Context) []statsPanel {
	out := make([]statsPanel, 0, len(statsPanelDefs))
	for _, d := range statsPanelDefs {
		p := statsPanel{Title: d.title, Sub: d.sub}
		sqlText, err := jobdb.Query("stats_" + d.name)
		if err != nil {
			p.Err = err.Error()
			out = append(out, p)
			continue
		}
		p.SQL = sqlText
		pool, err := statsReader(ctx)
		if err != nil {
			p.Err = err.Error()
			out = append(out, p)
			continue
		}
		p.Headers, p.Rows, err = runStatsQuery(ctx, pool, sqlText)
		if err != nil {
			p.Err = err.Error()
		}
		out = append(out, p)
	}
	return out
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