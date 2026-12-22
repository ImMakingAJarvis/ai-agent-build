// Read-only SQL queries for the dashboard panels and the docs
// (plan-jobs-db, jobdb-queries-sql).
//
// Every query lives in queries/<name>.sql as a file, embedded here, so
// the docs can show the exact text that runs and a typo fails the build
// (queries_test.go EXPLAINs each one against a migrated schema).
// examples/<name>.sql holds the runnable copy used in the
// documentation; the test asserts the two are byte-identical.
package jobdb

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
)

//go:embed queries/*.sql
//go:embed queries/examples/*.sql
var queryFS embed.FS

const (
	queryDir   = "queries"
	exampleDir = "queries/examples"
)

// Query returns the text of the named query — "ledger", "job_timeline"
// or "ledger.sql" all work. The name must be a bare file name from
// queries/; anything else (including a path or an examples/ name) is an
// error, so a caller can never accidentally run a doc copy.
func Query(name string) (string, error) {
	name = strings.TrimSuffix(name, ".sql")
	if name == "" || name != path.Base(name) || name == "." || name == ".." {
		return "", fmt.Errorf("jobdb: bad query name %q", name)
	}
	b, err := queryFS.ReadFile(path.Join(queryDir, name+".sql"))
	if err != nil {
		return "", fmt.Errorf("jobdb: unknown query %q (have: %s)", name,
			strings.Join(QueryNames(), ", "))
	}
	return string(b), nil
}

// QueryNames lists the embedded queries, sorted. These are the names
// Query accepts; the examples/ copies are not separate queries.
func QueryNames() []string {
	entries, err := fs.ReadDir(queryFS, queryDir)
	if err != nil {
		// queries/ is embedded in the binary; it is always there.
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		names = append(names, strings.TrimSuffix(e.Name(), ".sql"))
	}
	slices.Sort(names)
	return names
}

// Example returns the documentation copy of a query — the file under
// queries/examples/. The test keeps it identical to Query(name); it is
// exported so the docs tooling can show what runs.
func Example(name string) (string, error) {
	name = strings.TrimSuffix(name, ".sql")
	if name == "" || name != path.Base(name) {
		return "", fmt.Errorf("jobdb: bad example name %q", name)
	}
	b, err := queryFS.ReadFile(path.Join(exampleDir, name+".sql"))
	if err != nil {
		return "", fmt.Errorf("jobdb: unknown example %q", name)
	}
	return string(b), nil
}