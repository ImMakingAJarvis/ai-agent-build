// jobsdb_test.go: the five Postgres-backed pages against a seeded
// jobdbtest schema (skipped without JARVIS_TEST_PG_DSN — run them with
// scripts/test-pg, which exports it).
//
// Two things are asserted per page: the route returns 200 with seeded
// data, and every rendered panel carries a <details> toggle whose text
// is the exact embedded query (jobdb.Query) the page ran.
package dashboard

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

func TestJobsDBPages(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := t.Context()

	seed := []struct{ sql string; args []any }{
		{`INSERT INTO jobs (id, spec, state, pool, grp) VALUES
		  ($1, '{"title":"Seeded job"}'::jsonb, '{"status":"done"}'::jsonb, 'local', 'test')`,
		 []any{"job-seed"}},
		{`INSERT INTO jobs (id, spec, state, pool, grp) VALUES
		  ($1, '{"title":"Pending job"}'::jsonb, '{"status":"ready"}'::jsonb, 'igpu', 'test')`,
		 []any{"job-seed-2"}},
		{`INSERT INTO job_events (job_id, event, from_status, to_status, actor, detail) VALUES
		  ($1, 'ingested', NULL, 'ready', 'tester', '{"lane":"local"}'::jsonb)`,
		 []any{"job-seed"}},
		{`INSERT INTO job_events (job_id, event, from_status, to_status, actor, detail) VALUES
		  ($1, 'finished', 'running', 'done', 'worker-1', '{"round":3}'::jsonb)`,
		 []any{"job-seed"}},
		{`INSERT INTO job_events (job_id, event, from_status, to_status, actor) VALUES
		  ($1, 'ingested', NULL, 'ready', 'tester')`,
		 []any{"job-seed-2"}},
		{`INSERT INTO job_runs (job_id, attempt, worker, node, pool, driver, model, source,
		  started_at, finished_at, outcome, duration_ms, input_tokens, output_tokens,
		  est_cost_usd, cost_usd) VALUES
		  ($1, 1, 'worker-1', 'box', 'local', 'local', 'qwen4', 'round',
		   now() - interval '2 hours', now() - interval '110 minutes', 'done',
		   60000, 1000, 500, 0.01, 0.008)`,
		 []any{"job-seed"}},
		{`INSERT INTO job_runs (job_id, attempt, worker, node, pool, driver, model, source,
		  started_at, outcome, error) VALUES
		  ($1, 2, 'worker-2', 'box', 'local', 'local', 'qwen4', 'round',
		   now() - interval '30 minutes', 'failed', 'boom')`,
		 []any{"job-seed"}},
		{`INSERT INTO workers (worker_id, node, pool, info, started_at, last_seen, job_id) VALUES
		  ('box/local/1', 'box', 'local', '{"pid":1}'::jsonb, now() - interval '1 hour', now(), 'job-seed')`,
		 nil},
		{`INSERT INTO workers (worker_id, node, pool, info, started_at, last_seen) VALUES
		  ('stale/local/2', 'box', 'local', '{}'::jsonb, now() - interval '3 hours', now() - interval '1 hour')`,
		 nil},
	}
	for _, s := range seed {
		if _, err := pool.Exec(ctx, s.sql, s.args...); err != nil {
			t.Fatalf("seed: %v\n%s", err, s.sql)
		}
	}

	s := newTestServer(t)
	s.jobsdb = &jobsDB{pool: pool}

	pages := []struct {
		path   string
		tmpl   string
		query  string
		mustIn string // extra text the page must carry
	}{
		{"/ledger", "ledger.html", "ledger", "job-seed"},
		{"/jobs/job-seed/timeline", "timeline.html", "job_timeline", "ingested"},
		{"/history?job=job-seed", "history.html", "history", "boom"},
		{"/nodes", "nodes.html", "nodes", "box/local/1"},
		{"/stats?window=7d", "stats.html", "stats_by_state", "done"},
	}
	for _, p := range pages {
		t.Run(p.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.routes().ServeHTTP(w, httptest.NewRequest("GET", p.path, nil))
			if w.Code != http.StatusOK {
				t.Fatalf("GET %s = %d, body: %.400s", p.path, w.Code, w.Body.String())
			}
			body := w.Body.String()
			if !strings.Contains(body, "<details") {
				t.Errorf("GET %s: no <details> SQL toggle in the page", p.path)
			}
			q, err := jobdb.Query(p.query)
			if err != nil {
				t.Fatalf("jobdb.Query(%q): %v", p.query, err)
			}
			if !strings.Contains(body, template.HTMLEscapeString(q)) {
				t.Errorf("GET %s: page does not show the exact %s query text", p.path, p.query)
			}
			if p.mustIn != "" && !strings.Contains(body, p.mustIn) {
				t.Errorf("GET %s: seeded data %q not rendered", p.path, p.mustIn)
			}
		})
	}

	// The stats page carries all three of its queries.
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/stats", nil))
	body := w.Body.String()
	for _, q := range []string{"stats_by_state", "stats_by_pool", "stats_duration"} {
		text, err := jobdb.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(body, template.HTMLEscapeString(text)) {
			t.Errorf("/stats: missing the %s query in its toggle", q)
		}
	}

	// /history without a job still renders (200) and asks for one.
	w = httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/history", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "?job=") {
		t.Errorf("/history without job = %d", w.Code)
	}
}

// TestJobsDBPagesUnconfigured: with no pool (the DSN unset in a fresh
// New()), every page still renders 200 with the not-configured notice —
// a missing job store must not take the dashboard down.
func TestJobsDBPagesUnconfigured(t *testing.T) {
	s := newTestServer(t)
	if s.jobsdb != nil {
		t.Fatal("fresh server has a jobsdb pool; JARVIS_JOBSDB_DSN leaked in")
	}
	for _, path := range []string{"/ledger", "/jobs/x/timeline", "/history", "/nodes", "/stats"} {
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, w.Code)
		}
		if !strings.Contains(w.Body.String(), jobsDBEnv) {
			t.Errorf("GET %s: notice does not name %s", path, jobsDBEnv)
		}
	}
}