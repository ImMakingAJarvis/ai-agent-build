// jobsdb.go: the five Postgres-backed job-store pages (plan-jobs-db,
// dashboard-jobsdb-pages): /ledger, /jobs/{id}/timeline, /history,
// /nodes and /stats.
//
// The pool in here is deliberately separate from the job store's own
// pools: it connects as the jarvis_reader role — a member of the
// jarvis_read group, SELECT-only, no write grants anywhere (the rights
// are granted in migrations/0001_jobs.sql; the code never writes) —
// and every connection carries a short statement_timeout, so a heavy
// dashboard query can never hold up the store's writers. The DSN names
// the role (user=jarvis_reader in JARVIS_JOBSDB_DSN); the dashboard
// itself only ever reads.
//
// Every panel renders from the embedded queries in internal/jobdb/
// queries (jobdb.Query) and shows the exact SQL it ran in a <details>
// toggle above the panel. Timestamps go to the client as RFC3339 and
// are rendered in the viewer's zone by moment.js — never formatted
// server-side (the owner's standing rule).
//
// With JARVIS_JOBSDB_DSN unset (or the connect failing at start) the
// pages still render, with a notice where the data would be.
package dashboard

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// jobsDBEnv names the DSN of the read-only job-store pool. It connects
// as the jarvis_reader role; see the package comment.
const jobsDBEnv = "JARVIS_JOBSDB_DSN"

const (
	// jobsDBStatementTimeout caps every dashboard statement. The pages
	// read aggregates and recent rows; anything slower is a bug, not a
	// workload, and must not queue behind the store's writers.
	jobsDBStatementTimeout = "5s"
	// jobsDBMaxConns keeps the reader pool small: five panels, one
	// viewer at a time in practice, and the server's connection budget
	// is shared with the store's writer pools.
	jobsDBMaxConns int32 = 4
)

// jobsDB is the read-only pool behind the five pages. A nil *jobsDB on
// the Server means "not configured"; the handlers render a notice.
type jobsDB struct {
	pool *pgxpool.Pool
}

// openJobsDB builds the reader pool: short statement timeout on every
// connection, a small ceiling, and a ping so a bad DSN fails at start
// instead of on the first page view.
func openJobsDB(ctx context.Context, dsn string) (*jobsDB, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse dsn: %w", err)
	}
	cfg.MaxConns = jobsDBMaxConns
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		if _, err := conn.Exec(ctx, "SET statement_timeout = '"+jobsDBStatementTimeout+"'"); err != nil {
			return fmt.Errorf("set statement_timeout: %w", err)
		}
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	return &jobsDB{pool: pool}, nil
}

// initJobsDB wires the pool from the environment, if set. A failure is
// logged and left nil — the pages render their notice — because the
// dashboard serves much more than these five pages.
func initJobsDB() *jobsDB {
	dsn := os.Getenv(jobsDBEnv)
	if dsn == "" {
		return nil
	}
	jd, err := openJobsDB(context.Background(), dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "dashboard: jobsdb: %v — the /ledger /nodes /stats pages will show a notice\n", err)
		return nil
	}
	return jd
}

// notConfigured is the panel error shown when the DSN is unset or the
// pool died at start.
const notConfigured = "job store not configured: set " + jobsDBEnv + " (user jarvis_reader)"

// queryText returns the embedded SQL of a panel query — the text the
// page shows in its <details> toggle and the text jobsdbQuery executes,
// from the same source (internal/jobdb/queries).
func queryText(name string) string {
	q, err := jobdb.Query(name)
	if err != nil {
		return "-- " + err.Error()
	}
	return q
}

// statsWindow maps the ?window= values of /stats to a duration. The
// default is a day; the list is a whitelist so the parameter can never
// become an unbounded scan.
var statsWindow = map[string]time.Duration{
	"1h":  time.Hour,
	"6h":  6 * time.Hour,
	"24h": 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour,
}

// pgInterval matches the "N seconds|minutes" the /nodes liveness
// threshold accepts. Bind parameters are injection-safe, but an invalid
// interval would fail the query, so the shape is checked first.
var pgInterval = regexp.MustCompile(`^\d{1,4} (seconds|minutes)$`)

// --- row shapes -------------------------------------------------------
//
// One struct per query, in the column order the query documents. All
// timestamps are pre-formatted RFC3339 (string fields) so the template
// never guesses at time.Time's rendering; the client's moment.js turns
// them into the viewer's local zone.

type ledgerRow struct {
	Seq        int64
	At         string
	JobID      string
	Event      string
	FromStatus *string
	ToStatus   *string
	Actor      string
	Title      *string
	JobStatus  *string
	Pool       *string
}

type timelineRow struct {
	Seq        int64
	At         string
	Event      string
	FromStatus *string
	ToStatus   *string
	Actor      string
	Detail     string // jsonb payload, rendered as text
}

type historyRow struct {
	RunID        int64
	JobID        string
	Attempt      int
	Worker       string
	Node         string
	Pool         string
	Driver       string
	Model        string
	Source       string
	StartedAt    string
	FinishedAt   *string
	Outcome      string
	DurationMS   *int64
	InputTokens  *int64
	OutputTokens *int64
	EstCostUSD   *float64
	CostUSD      *float64
	Kwh          *float64
	PowerCostUSD *float64
	Error        *string
}

type nodesRow struct {
	WorkerID    string
	Node        string
	Pool        string
	StartedAt   string
	LastSeen    string
	Alive       bool
	JobID       *string
	LeaseOwner  *string
	LeaseUntil  *string
	LeaseActive bool
}

type countRow struct {
	Key   *string // status or pool; nil when null
	Count int64
}

type statsDurationRow struct {
	Runs         int64
	P50MS        *float64
	P95MS        *float64
	P50Cost      *float64
	P95Cost      *float64
	TotalCostUSD float64
}

// --- page data --------------------------------------------------------

type ledgerPageData struct {
	Limit     int
	Rows      []ledgerRow
	Err       string
	LedgerSQL string
}

type timelinePageData struct {
	JobID       string
	Rows        []timelineRow
	Err         string
	TimelineSQL string
}

type historyPageData struct {
	JobID      string
	Rows       []historyRow
	Err        string
	HistorySQL string
}

type nodesPageData struct {
	AliveIn  string
	Rows     []nodesRow
	Err      string
	NodesSQL string
}

type statsPageData struct {
	Window      string
	From        string
	To          string
	ByState     []countRow
	ByPool      []countRow
	Duration    *statsDurationRow
	ErrState    string
	ErrPool     string
	ErrDuration string
	StateSQL    string
	PoolSQL     string
	DurationSQL string
}

// --- handlers ---------------------------------------------------------

// handleLedgerPage serves GET /ledger: the recent job_events joined to
// their jobs, newest first. ?limit= clamps to 1..200 (default 50).
func (s *Server) handleLedgerPage(w http.ResponseWriter, r *http.Request) {
	data := ledgerPageData{Limit: 50, LedgerSQL: queryText("ledger")}
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			data.Limit = n
		}
	}
	if data.Limit < 1 {
		data.Limit = 1
	}
	if data.Limit > 200 {
		data.Limit = 200
	}
	rows, err := s.jobsdbQuery(r, "ledger", data.Limit)
	if err != nil {
		data.Err = err.Error()
	} else {
		for rows.Next() {
			var x ledgerRow
			var at time.Time
			if err := rows.Scan(&x.Seq, &at, &x.JobID, &x.Event, &x.FromStatus,
				&x.ToStatus, &x.Actor, &x.Title, &x.JobStatus, &x.Pool); err != nil {
				data.Err = err.Error()
				break
			}
			x.At = rfc3339(at)
			data.Rows = append(data.Rows, x)
		}
		if err == nil {
			if err := rows.Err(); err != nil {
				data.Err = err.Error()
			}
		}
	}
	s.renderSection(w, "ledger.html", data)
}

// handleJobTimelinePage serves GET /jobs/{id}/timeline: one job's full
// event chain, oldest first.
func (s *Server) handleJobTimelinePage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	data := timelinePageData{JobID: id, TimelineSQL: queryText("job_timeline")}
	rows, err := s.jobsdbQuery(r, "job_timeline", id)
	if err != nil {
		data.Err = err.Error()
	} else {
		for rows.Next() {
			var x timelineRow
			var at time.Time
			var detail []byte
			if err := rows.Scan(&x.Seq, &at, &x.Event, &x.FromStatus, &x.ToStatus,
				&x.Actor, &detail); err != nil {
				data.Err = err.Error()
				break
			}
			x.At = rfc3339(at)
			x.Detail = string(detail)
			data.Rows = append(data.Rows, x)
		}
		if err == nil {
			if err := rows.Err(); err != nil {
				data.Err = err.Error()
			}
		}
	}
	s.renderSection(w, "timeline.html", data)
}

// handleHistoryPage serves GET /history?job=<id>: every attempt at one
// job — attempt numbering, outcome, duration and cost.
func (s *Server) handleHistoryPage(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("job")
	data := historyPageData{JobID: id, HistorySQL: queryText("history")}
	if id != "" {
		rows, err := s.jobsdbQuery(r, "history", id)
		if err != nil {
			data.Err = err.Error()
		} else {
			for rows.Next() {
				var x historyRow
				var started, finished pgtype.Timestamptz
				if err := rows.Scan(&x.RunID, &x.JobID, &x.Attempt, &x.Worker,
					&x.Node, &x.Pool, &x.Driver, &x.Model, &x.Source, &started,
					&finished, &x.Outcome, &x.DurationMS, &x.InputTokens,
					&x.OutputTokens, &x.EstCostUSD, &x.CostUSD, &x.Kwh,
					&x.PowerCostUSD, &x.Error); err != nil {
					data.Err = err.Error()
					break
				}
				x.StartedAt = rfc3339(started.Time)
				if finished.Valid {
					f := rfc3339(finished.Time)
					x.FinishedAt = &f
				}
				data.Rows = append(data.Rows, x)
			}
			if err == nil {
				if err := rows.Err(); err != nil {
					data.Err = err.Error()
				}
			}
		}
	}
	// No job asked for: the page says so (200), with the SQL toggle
	// still visible — the query is the contract either way. A missing
	// pool is still worth naming.
	if id == "" && s.jobsdb == nil {
		data.Err = notConfigured
	}
	s.renderSection(w, "history.html", data)
}

// handleNodesPage serves GET /nodes: the workers, their last_seen and
// the lease state of the job they hold. ?alive=60 seconds is the
// liveness threshold (default 90 seconds).
func (s *Server) handleNodesPage(w http.ResponseWriter, r *http.Request) {
	alive := r.URL.Query().Get("alive")
	if !pgInterval.MatchString(alive) {
		alive = "90 seconds"
	}
	data := nodesPageData{AliveIn: alive, NodesSQL: queryText("nodes")}
	rows, err := s.jobsdbQuery(r, "nodes", alive)
	if err != nil {
		data.Err = err.Error()
	} else {
		for rows.Next() {
			var x nodesRow
			var started, lastSeen, leaseUntil pgtype.Timestamptz
			if err := rows.Scan(&x.WorkerID, &x.Node, &x.Pool, &started,
				&lastSeen, &x.Alive, &x.JobID, &x.LeaseOwner, &leaseUntil,
				&x.LeaseActive); err != nil {
				data.Err = err.Error()
				break
			}
			x.StartedAt = rfc3339(started.Time)
			x.LastSeen = rfc3339(lastSeen.Time)
			if leaseUntil.Valid {
				lu := rfc3339(leaseUntil.Time)
				x.LeaseUntil = &lu
			}
			data.Rows = append(data.Rows, x)
		}
		if err == nil {
			if err := rows.Err(); err != nil {
				data.Err = err.Error()
			}
		}
	}
	s.renderSection(w, "nodes.html", data)
}

// handleStatsPage serves GET /stats: counts by state and pool, run
// duration percentiles and cost, over a selectable window
// (?window=1h|6h|24h|7d|30d, default 24h).
func (s *Server) handleStatsPage(w http.ResponseWriter, r *http.Request) {
	win := r.URL.Query().Get("window")
	d, ok := statsWindow[win]
	if !ok {
		win, d = "24h", statsWindow["24h"]
	}
	now := time.Now()
	from, to := now.Add(-d), now
	data := statsPageData{
		Window:      win,
		From:        rfc3339(from),
		To:          rfc3339(to),
		StateSQL:    queryText("stats_by_state"),
		PoolSQL:     queryText("stats_by_pool"),
		DurationSQL: queryText("stats_duration"),
	}

	scanCounts := func(name string, errOut *string) []countRow {
		rows, err := s.jobsdbQuery(r, name, from, to)
		if err != nil {
			*errOut = err.Error()
			return nil
		}
		var out []countRow
		for rows.Next() {
			var x countRow
			if err := rows.Scan(&x.Key, &x.Count); err != nil {
				*errOut = err.Error()
				return out
			}
			out = append(out, x)
		}
		if err := rows.Err(); err != nil {
			*errOut = err.Error()
		}
		return out
	}
	data.ByState = scanCounts("stats_by_state", &data.ErrState)
	data.ByPool = scanCounts("stats_by_pool", &data.ErrPool)

	rows, err := s.jobsdbQuery(r, "stats_duration", from, to)
	if err != nil {
		data.ErrDuration = err.Error()
	} else {
		for rows.Next() {
			var x statsDurationRow
			if err := rows.Scan(&x.Runs, &x.P50MS, &x.P95MS, &x.P50Cost,
				&x.P95Cost, &x.TotalCostUSD); err != nil {
				data.ErrDuration = err.Error()
				break
			}
			data.Duration = &x
		}
		if err == nil {
			if err := rows.Err(); err != nil {
				data.ErrDuration = err.Error()
			}
		}
	}
	s.renderSection(w, "stats.html", data)
}

// --- shared plumbing --------------------------------------------------

// jobsdbQuery runs one embedded query and returns its rows. A nil pool
// is the not-configured notice, surfaced as the panel's error. The
// per-connection statement_timeout bounds the query; r.Context bounds
// the round trip if the server hangs mid-page.
func (s *Server) jobsdbQuery(r *http.Request, name string, args ...any) (pgx.Rows, error) {
	if s.jobsdb == nil {
		return nil, errors.New(notConfigured)
	}
	q, err := jobdb.Query(name)
	if err != nil {
		return nil, err
	}
	return s.jobsdb.pool.Query(r.Context(), q, args...)
}

// rfc3339 formats a scanned timestamp for the client. moment.js renders
// it in the viewer's zone; nothing here is formatted for a zone.
func rfc3339(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}
