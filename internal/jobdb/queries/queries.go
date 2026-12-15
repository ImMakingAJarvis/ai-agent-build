// Package queries holds the job-store SQL as files: the dashboard's
// /stats panels (stats_*.sql, embedded here for the page and its SQL
// toggle) and the examples Nathan pastes into psql (examples/*.sql,
// embedded so docs/jobs-database.md can include them verbatim and a test
// can run every one against the test database — the docs cannot go stale).
//
// The files are written to run as-is in `psql jarvis` (no placeholders);
// the dashboard runs the same text through its read-only pool.
package queries

import (
	"embed"
	"fmt"
	"io/fs"
	"sort"
)

//go:embed stats_*.sql
var statsFS embed.FS

//go:embed examples/*.sql
var examplesFS embed.FS

// Stats returns the text of one stats panel query by its short name
// ("model_daily" -> stats_model_daily.sql).
func Stats(name string) (string, error) {
	b, err := statsFS.ReadFile("stats_" + name + ".sql")
	if err != nil {
		return "", fmt.Errorf("queries: stats %q: %w", name, err)
	}
	return string(b), nil
}

// StatsNames lists the stats panel queries, in display order.
func StatsNames() []string {
	return []string{"model_daily", "driver_daily", "failures_daily", "top_errors"}
}

// Examples lists the example query files, sorted: "name.sql" -> text.
func Examples() (map[string]string, error) {
	entries, err := fs.ReadDir(examplesFS, "examples")
	if err != nil {
		return nil, fmt.Errorf("queries: examples: %w", err)
	}
	out := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || len(e.Name()) < 5 || e.Name()[len(e.Name())-4:] != ".sql" {
			continue
		}
		b, err := examplesFS.ReadFile("examples/" + e.Name())
		if err != nil {
			return nil, fmt.Errorf("queries: read example %s: %w", e.Name(), err)
		}
		out[e.Name()] = string(b)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("queries: no example files embedded")
	}
	return out, nil
}

// ExampleNames returns the sorted example file names.
func ExampleNames() ([]string, error) {
	m, err := Examples()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names, nil
}