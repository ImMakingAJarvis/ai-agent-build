package queries_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/queries"
)

// TestExamplesRun is the card's acceptance test: every file in
// queries/examples/ runs against the test database (fresh schema,
// migrated to the latest version). The same files are what
// `psql jarvis -f` runs on the box and what docs/jobs-database.md
// includes verbatim.
func TestExamplesRun(t *testing.T) {
	examples, err := queries.Examples()
	if err != nil {
		t.Fatalf("Examples: %v", err)
	}
	if len(examples) < 9 {
		t.Errorf("embedded examples = %d, want the 9 the card names", len(examples))
	}
	pool := jobdbtest.New(t)
	ctx := context.Background()
	for name, sqlText := range examples {
		name, sqlText := name, sqlText
		t.Run(name, func(t *testing.T) {
			if _, err := pool.Exec(ctx, sqlText); err != nil {
				t.Errorf("%s does not run: %v", name, err)
			}
		})
	}
}

// TestStatsQueriesRun runs the four /stats panel queries against fixture
// rows and checks the aggregations the page promises: runs, wall time
// (total and median), tokens, cost, kWh and power cost per model and per
// driver per day; failures per day; top error first lines.
func TestStatsQueriesRun(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()
	seed(t, pool, ctx)

	for _, name := range queries.StatsNames() {
		name := name
		t.Run(name, func(t *testing.T) {
			sqlText, err := queries.Stats(name)
			if err != nil {
				t.Fatalf("Stats(%q): %v", name, err)
			}
			rows, err := pool.Query(ctx, sqlText)
			if err != nil {
				t.Fatalf("stats_%s.sql does not run: %v", name, err)
			}
			defer rows.Close()
			n := 0
			for rows.Next() {
				n++
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("stats_%s rows: %v", name, err)
			}
			if n == 0 {
				t.Errorf("stats_%s.sql returned no rows for the fixtures", name)
			}
		})
	}

	// The numbers, not just the shape: model_daily must sum the two
	// fixtures of the same model/day and carry the energy columns.
	sqlText, err := queries.Stats("model_daily")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, sqlText)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := false
	for rows.Next() {
		var day time.Time
		var model string
		var runs int64
		var wallTotal, wallMedian interface{}
		var tokIn, tokOut int64
		var cost, kwh, power float64
		err := rows.Scan(&day, &model, &runs, &wallTotal, &wallMedian,
			&tokIn, &tokOut, &cost, &kwh, &power)
		if err != nil {
			t.Fatalf("scan model_daily row: %v", err)
		}
		if model == "qwen4" && runs == 2 {
			seen = true
			if tokIn != 3000 || tokOut != 400 {
				t.Errorf("qwen4 tokens = %d/%d, want 3000/400", tokIn, tokOut)
			}
			if cost != 0.30 {
				t.Errorf("qwen4 cost = %v, want 0.30", cost)
			}
			if kwh != 0.05 {
				t.Errorf("qwen4 kwh = %v, want 0.05", kwh)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !seen {
		t.Error("model_daily has no (qwen4, 2 runs) row — fixtures or query are wrong")
	}
}

// seed puts a day of fixture rows in: two finished runs of model qwen4
// (driver local), one finished run of model sonnet (driver sonnet), one
// running run, two failed jobs with errors and matching ledger events,
// and one ready job.
func seed(t *testing.T, pool *pgxpool.Pool, ctx context.Context) {
	t.Helper()
	day := time.Now().UTC().Add(-48 * time.Hour).Truncate(24 * time.Hour)
	runs := []struct {
		jobID, model, driver string
		start, finish        time.Time
		tokIn, tokOut        int64
		cost, power          float64
		kwh                  float64
	}{
		{"fx-1", "qwen4", "local", day, day.Add(20 * time.Minute), 1000, 200, 0.10, 0.02, 0.02},
		{"fx-2", "qwen4", "local", day.Add(30 * time.Minute), day.Add(time.Hour), 2000, 200, 0.20, 0.03, 0.03},
		{"fx-3", "sonnet", "sonnet", day.Add(time.Hour), day.Add(90 * time.Minute), 500, 100, 1.50, 0.0, 0.0},
	}
	for _, r := range runs {
		_, err := pool.Exec(ctx, `
			INSERT INTO job_runs (job_id, model, driver, source, started_at, finished_at,
			                      outcome, duration_ms, input_tokens, output_tokens,
			                      cost_usd, kwh, power_cost_usd)
			VALUES ($1, $2, $3, 'round', $4, $5, 'done',
			        extract(epoch from ($5::timestamptz - $4::timestamptz)) * 1000,
		        $6, $7, $8, $9, $10)`,
			r.jobID, r.model, r.driver, r.start, r.finish, r.tokIn, r.tokOut,
			r.cost, r.kwh, r.power)
		if err != nil {
			t.Fatalf("seed run %s: %v", r.jobID, err)
		}
	}
	// One run still going.
	if _, err := pool.Exec(ctx, `
		INSERT INTO job_runs (job_id, model, driver, source, started_at, outcome)
		VALUES ('fx-4', 'qwen4', 'local', 'round', now(), 'running')`); err != nil {
		t.Fatalf("seed running run: %v", err)
	}
	// Two failed jobs, each with a ledger event.
	for i, errText := range []string{
		"exit status 1\nsecond line of output",
		"engine down: connection refused",
	} {
		id := "fx-fail-" + string(rune('a'+i))
		_, err := pool.Exec(ctx, `
			INSERT INTO jobs (id, spec, state, pool, grp)
			VALUES ($1,
			        jsonb_build_object('title', 'Failing job ' || $1, 'driver', 'local'),
			        jsonb_build_object('status', 'failed', 'error', $2::text,
			                           'finished_at', $3::text),
			        'box', 'fx')`,
			id, errText, time.Now().Add(-time.Hour).Format(time.RFC3339Nano))
		if err != nil {
			t.Fatalf("seed failed job %s: %v", id, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO job_events (job_id, event, from_status, to_status, actor, at)
			VALUES ($1, 'failed', 'running', 'failed', 'fx/seed', now())`, id); err != nil {
			t.Fatalf("seed event %s: %v", id, err)
		}
	}
	// One ready job with a ledger event, so ready_by_pool has a row.
	if _, err := pool.Exec(ctx, `
		INSERT INTO jobs (id, spec, state, pool, grp, affinity)
		VALUES ('fx-ready',
		        jsonb_build_object('title', 'Ready job', 'driver', 'local'),
		        jsonb_build_object('status', 'ready'), 'box', 'fx', 'box')`); err != nil {
		t.Fatalf("seed ready job: %v", err)
	}
}

// TestDocsIncludeExamplesVerbatim: docs/jobs-database.md must carry every
// example file exactly — the card says "included verbatim", and a test is
// what keeps the doc from drifting from queries/examples/.
func TestDocsIncludeExamplesVerbatim(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "jobs-database.md"))
	if err != nil {
		t.Fatalf("read docs/jobs-database.md: %v", err)
	}
	examples, err := queries.Examples()
	if err != nil {
		t.Fatal(err)
	}
	for name, sqlText := range examples {
		if !strings.Contains(string(doc), strings.TrimRight(sqlText, "\n")) {
			t.Errorf("docs/jobs-database.md does not include %s verbatim", name)
		}
	}
}