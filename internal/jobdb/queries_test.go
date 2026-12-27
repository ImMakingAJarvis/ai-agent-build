package jobdb_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// wantQueries is the full set of dashboard panels the package must
// ship. A new query file has to be added here on purpose, and a stale
// entry fails until it is removed.
var wantQueries = []string{
	"history",
	"job_timeline",
	"ledger",
	"nodes",
	"stats_by_pool",
	"stats_by_state",
	"stats_driver_daily",
	"stats_duration",
	"stats_failures_daily",
	"stats_model_daily",
	"stats_top_errors",
}

// explainArgs holds one set of bind values per query so the EXPLAIN
// test exercises the real parameter types (int for the LIMIT, text for
// ids and the interval, timestamptz for the windows).
func explainArgs(name string) []any {
	now := time.Now().UTC()
	switch name {
	case "ledger":
		return []any{int64(20)}
	case "job_timeline", "history":
		return []any{"some-job-id"}
	case "nodes":
		return []any{"15 minutes"}
	case "stats_by_state", "stats_by_pool", "stats_duration":
		return []any{now.Add(-24 * time.Hour), now}
	}
	return nil
}

// TestQueriesEmbedded loads every embedded query: non-empty, a SELECT,
// named access both with and without the .sql suffix, and refusals for
// unknown or malformed names. No database needed.
func TestQueriesEmbedded(t *testing.T) {
	got := jobdb.QueryNames()
	if !slices.Equal(got, wantQueries) {
		t.Fatalf("QueryNames() = %v, want %v", got, wantQueries)
	}
	for _, name := range got {
		for _, form := range []string{name, name + ".sql"} {
			text, err := jobdb.Query(form)
			if err != nil {
				t.Errorf("Query(%q): %v", form, err)
				continue
			}
			if strings.TrimSpace(text) == "" {
				t.Errorf("Query(%q): embedded file is empty", form)
			}
			if !strings.Contains(strings.ToUpper(text), "SELECT") {
				t.Errorf("Query(%q): not a SELECT", form)
			}
		}
	}
	for _, bad := range []string{"", "nope", ".sql", "../ledger", "examples/ledger", "ledger.sql;", "stats"} {
		if _, err := jobdb.Query(bad); err == nil {
			t.Errorf("Query(%q): want an error, got none", bad)
		}
	}
}

// TestQueriesExamplesMatch asserts every examples file is a byte-identical
// copy of its queries file and that neither side has an orphan: the docs
// show examples/<name>.sql, and it may never drift from what runs.
func TestQueriesExamplesMatch(t *testing.T) {
	names := jobdb.QueryNames()

	// Every example file corresponds to a query, and matches it.
	entries, err := os.ReadDir("queries/examples")
	if err != nil {
		t.Fatalf("read queries/examples: %v", err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".sql") {
			t.Errorf("queries/examples/%s: not a .sql file", name)
			continue
		}
		base := strings.TrimSuffix(name, ".sql")
		if !slices.Contains(names, base) {
			t.Errorf("queries/examples/%s: no matching queries/%s", name, name)
			continue
		}
		seen[base] = true
		onDisk, err := os.ReadFile(filepath.Join("queries", name))
		if err != nil {
			t.Errorf("read queries/%s: %v", name, err)
			continue
		}
		example, err := os.ReadFile(filepath.Join("queries", "examples", name))
		if err != nil {
			t.Errorf("read queries/examples/%s: %v", name, err)
			continue
		}
		if string(onDisk) != string(example) {
			t.Errorf("queries/examples/%s differs from queries/%s", name, name)
		}
		// The embedded copies agree with the files on disk too.
		emb, err := jobdb.Query(base)
		if err != nil {
			t.Errorf("Query(%q): %v", base, err)
			continue
		}
		if emb != string(onDisk) {
			t.Errorf("embedded %s differs from queries/%s on disk", base, name)
		}
		ex, err := jobdb.Example(base)
		if err != nil {
			t.Errorf("Example(%q): %v", base, err)
			continue
		}
		if ex != string(example) {
			t.Errorf("embedded examples/%s differs from queries/examples/%s on disk", base, name)
		}
	}
	for _, name := range names {
		if !seen[name] {
			t.Errorf("queries/%s.sql has no examples copy", name)
		}
	}
}

// TestQueriesExplain runs EXPLAIN on every query against a migrated
// jobdbtest schema: a typo, a renamed column or a wrong parameter type
// fails the build. Skipped without JARVIS_TEST_PG_DSN (scripts/test-pg).
func TestQueriesExplain(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()
	for _, name := range jobdb.QueryNames() {
		text, err := jobdb.Query(name)
		if err != nil {
			t.Errorf("Query(%q): %v", name, err)
			continue
		}
		args := explainArgs(name)
		var plan string
		row := pool.QueryRow(ctx, "EXPLAIN "+text, args...)
		if err := row.Scan(&plan); err != nil {
			// EXPLAIN planning failed: a typo, a column that does not
			// exist, or a parameter of the wrong type.
			t.Errorf("EXPLAIN %s: %v", name, err)
			continue
		}
		if strings.TrimSpace(plan) == "" {
			t.Errorf("EXPLAIN %s: empty plan", name)
		}
	}
}