package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/secrets"
)

// The job store's PostgreSQL seam (plan-jobs-db, pgq-6).
//
// "jarvis-jobs db migrate" is the only way the schema moves: it connects as
// the owner, because DDL is the owner's business. Every other process
// connects as its own role and calls jobdb.Require at start — services
// never migrate themselves.

const (
	ownerRole       = "jarvis_owner" // the role that owns the schema
	ownerSecretName = "postgres-owner"
)

const dbUsage = `usage: jarvis-jobs db <subcommand>

  migrate   apply every pending migration to the job store (as the owner)
  status    server version, schema version, row counts, backend mode,
            pending outbox rows and the tail of jobdb-errors.log
  mode      print the store's backend mode, or set it:
            jarvis-jobs db mode            print (files by default)
            jarvis-jobs db mode dual       files stay the truth, every
                                           write mirrors into Postgres
            jarvis-jobs db mode files      stop mirroring
            jarvis-jobs db mode db|dbonly the database is the source of
                                           truth (pgq-26 serves both)
  replay    apply the writes spooled during a database outage
  default-affinity <lane>  the doorbell affinity a lane listens on
  backfill copy the file store into Postgres (jobs, synthetic events,
            coordination files, settings, jobs.jsonl history); never
            overwrites a row — safe to run twice
            jarvis-jobs db backfill [-dry-run]
  verify   compare the files and the jobs table, document by document;
            prints missing|differs|extra <id> <fields>, exits 1 if
            anything differs
            jarvis-jobs db verify [-fix] [-limit N]
            (-fix repairs from the files in files/dual, from the row
             in db/dbonly)
  export   write every row back out to disk (job.json, state.json,
            job_files) — the rollback path out of dbonly
            jarvis-jobs db export [-dir D]   (default: the live store)
  claim-as claim a ready job in the database AS a named worker (pgq-14):
            jarvis-jobs db claim-as <worker> <id>
`

// dbCmd dispatches "jarvis-jobs db ...". It returns an exit code instead
// of calling die(), so main can os.Exit with it.
func dbCmd(args []string) int {
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "migrate":
		return dbMigrate()
	case "status":
		return dbStatus()
	case "mode":
		return dbMode(args[1:])
	case "backfill":
		return dbBackfill(args[1:])
	case "replay":
		s, err := agentjob.OpenExisting(agentjob.DataDir())
		if err != nil {
			die("%v", err)
		}
		if err := cmdDBReplay(s, args[1:], os.Stdout); err != nil {
			failErr(err)
		}
		return 0
	case "default-affinity":
		if err := cmdDBDefaultAffinity(args[1:], os.Stdout); err != nil {
			die("%v", err)
		}
		return 0
	case "verify":
		return dbVerify(args[1:])
	case "export":
		return dbExport(args[1:])
	case "claim-as":
		return dbClaimAs(args[1:])
	case "help", "-h", "--help":
		fmt.Print(dbUsage)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "jarvis-jobs db: unknown subcommand %q\n\n%s", sub, dbUsage)
		return 2
	}
}

// dbMode is "jarvis-jobs db mode [files|dual|db|dbonly]": with no argument it prints
// the current mode; with one it sets it (agentjob.Store.SetMode, through
// the settings seam — a dual-mode store mirrors the setting too) and tells
// the owner what the change needs to take effect.
func dbMode(args []string) int {
	cur := jobsBackend()
	if len(args) == 0 {
		fmt.Println(cur)
		return 0
	}
	if len(args) > 1 {
		fmt.Fprintf(os.Stderr, "jarvis-jobs db mode: expected at most one mode, got %d arguments\n\n%s", len(args), dbUsage)
		return 2
	}
	want := agentjob.Mode(strings.TrimSpace(strings.ToLower(args[0])))
	switch want {
	case agentjob.ModeFiles, agentjob.ModeDual, agentjob.ModeDB, agentjob.ModeDBOnly:
	default:
		fmt.Fprintf(os.Stderr, "jarvis-jobs db mode: unknown mode %q (files|dual|db|dbonly)\n", args[0])
		return 2
	}
	if string(want) == cur {
		fmt.Printf("backend mode is already %s — nothing to do\n", cur)
		return 0
	}
	s, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		die("%v", err)
	}
	if err := s.SetMode(want); err != nil {
		die("%v", err)
	}
	fmt.Printf("backend mode %s -> %s\n", cur, want)
	fmt.Println("now run: scripts/jarvis-infra-restart postgres")
	return 0
}

// dbClaimAs is "jarvis-jobs db claim-as <worker> <id>" (card pgq-14): the
// database-side claim — a ready job is claimed in Postgres AS <worker> (a
// named stand-in worker), taking a lease. No-op guard: it errors unless the
// store reads the database.
func dbClaimAs(args []string) int {
	if len(args) != 2 || args[0] == "" || args[1] == "" {
		fmt.Fprintf(os.Stderr, "jarvis-jobs db claim-as: expected <worker> <id>\n\n%s", dbUsage)
		return 2
	}
	s, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		die("%v", err)
	}
	defer s.Close()
	j, err := s.ClaimAs(args[0], args[1])
	if err != nil {
		die("%v", err)
	}
	fmt.Printf("claimed %s as %s\n", j.ID, args[0])
	return 0
}

func dbMigrate() int {
	ctx := context.Background()
	pool, err := openOwner(ctx)
	if err != nil {
		die("%v", err)
	}
	defer pool.Close()

	before, _ := jobdb.Version(ctx, pool)
	if err := jobdb.Migrate(ctx, pool); err != nil {
		die("%v", err)
	}
	after, err := jobdb.Version(ctx, pool)
	if err != nil {
		die("%v", err)
	}
	if before == after {
		fmt.Printf("schema already at version %d — nothing to do\n", after)
		return 0
	}
	fmt.Printf("schema %d -> %d\n", before, after)
	return 0
}

// statusTables are counted in schema order. The list is fixed: table names
// come from here, never from user input.
var statusTables = []string{
	"schema_migrations",
	"jobs", "job_events", "job_runs", "job_outbox", "job_files",
	"store_settings", "workers",
}

func dbStatus() int {
	// The spool is local, and printed before the database is dialled: it is
	// what an operator needs to see during an outage.
	if err := printSpool(os.Stdout); err != nil {
		die("%v", err)
	}
	ctx := context.Background()
	pool, err := openOwner(ctx)
	if err != nil {
		die("%v", err)
	}
	defer pool.Close()

	var server string
	if err := pool.QueryRow(ctx, `SELECT version()`).Scan(&server); err != nil {
		die("%v", err)
	}
	v, err := jobdb.Version(ctx, pool)
	if err != nil {
		die("%v", err)
	}
	migrations, _ := jobdb.Migrations()
	fmt.Printf("server      %s\n", server)
	fmt.Printf("schema      %d of %d\n", v, len(migrations))
	fmt.Printf("backend     %s\n", jobsBackend())

	for _, table := range statusTables {
		n, ok, err := tableCount(ctx, pool, table)
		if err != nil {
			die("%v", err)
		}
		if !ok {
			fmt.Printf("  %-18s  (not migrated)\n", table)
			continue
		}
		fmt.Printf("  %-18s  %d\n", table, n)
	}

	// The outbox is the queue the doorbell publishes from: pending rows are
	// what a stalled plane-bridge would leave behind.
	if n, ok, err := pendingOutbox(ctx, pool); err == nil && ok {
		fmt.Printf("outbox      %d pending\n", n)
	} else if err != nil {
		die("%v", err)
	}

	tail, err := errorLogTail(5)
	if err != nil {
		die("%v", err)
	}
	if tail == "" {
		fmt.Printf("jobdb-errors.log  (none)\n")
		return 0
	}
	fmt.Printf("jobdb-errors.log (last %d)\n", 5)
	for _, line := range strings.Split(strings.TrimRight(tail, "\n"), "\n") {
		fmt.Println("  " + line)
	}
	return 0
}

// tableCount returns the row count of one table, or ok=false when the
// table is not in the current search_path yet.
func tableCount(ctx context.Context, pool *pgxpool.Pool, table string) (int64, bool, error) {
	var exists bool
	err := pool.QueryRow(ctx,
		`SELECT exists (SELECT 1 FROM information_schema.tables
		               WHERE table_schema = current_schema() AND table_name = $1)`,
		table).Scan(&exists)
	if err != nil {
		return 0, false, fmt.Errorf("jobdb: check table %s: %w", table, err)
	}
	if !exists {
		return 0, false, nil
	}
	var n int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		return 0, false, fmt.Errorf("jobdb: count %s: %w", table, err)
	}
	return n, true, nil
}

func pendingOutbox(ctx context.Context, pool *pgxpool.Pool) (int64, bool, error) {
	_, ok, err := tableCount(ctx, pool, "job_outbox")
	if err != nil || !ok {
		return 0, ok, err
	}
	var pending int64
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM job_outbox WHERE published_at IS NULL`).Scan(&pending); err != nil {
		return 0, false, fmt.Errorf("jobdb: count pending outbox rows: %w", err)
	}
	return pending, true, nil
}

// jobsBackend reports the store mode: JARVIS_JOBS_BACKEND, else the mode in
// <dataDir>/settings/jobs_backend.json, else "files" (pgq-9 owns that file
// and the mirror; until it lands, status just reads it).
func jobsBackend() string {
	if m := os.Getenv("JARVIS_JOBS_BACKEND"); m != "" {
		return m
	}
	var doc struct {
		Mode string `json:"mode"`
	}
	b, err := os.ReadFile(filepath.Join(agentjob.DataDir(), "settings", "jobs_backend.json"))
	if err != nil {
		return "files"
	}
	if json.Unmarshal(b, &doc) != nil || doc.Mode == "" {
		return "files"
	}
	return doc.Mode
}

// errorLogTail returns the last n lines of <dataDir>/jobdb-errors.log, or
// "" when there is no log (the normal case: nothing has failed).
func errorLogTail(n int) (string, error) {
	b, err := os.ReadFile(filepath.Join(agentjob.DataDir(), "jobdb-errors.log"))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("jobdb: read jobdb-errors.log: %w", err)
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n"), nil
}

// openOwner connects as the schema owner — the only role with DDL rights.
func openOwner(ctx context.Context) (*pgxpool.Pool, error) {
	dsn, err := ownerDSN()
	if err != nil {
		return nil, err
	}
	return jobdb.Open(ctx, dsn)
}

// ownerDSN builds the owner DSN.
//
//   - JARVIS_PG_OWNER_DSN wins outright: a complete DSN for whoever knows
//     better than this function.
//   - Otherwise JARVIS_PG_DSN gives the shape (host, port, database, TLS)
//     and only the credentials are replaced — the app DSN's user and
//     password are never the owner's.
//   - Otherwise the box defaults: the LAN address, the jarvis database,
//     TLS verify-full against the Jarvis LAN CA.
//
// pgq-3 (internal/infra.PostgresDSN) replaces this once it is merged; the
// contract it must keep is "the owner's DSN, password from the secrets
// store".
func ownerDSN() (string, error) {
	if dsn := os.Getenv("JARVIS_PG_OWNER_DSN"); dsn != "" {
		return dsn, nil
	}
	pw, err := ownerSecret()
	if err != nil {
		return "", err
	}
	host, port, db, sslmode, root := envOr("JARVIS_PG_HOST", "111.1.2.27"),
		envOr("JARVIS_PG_PORT", "5432"), envOr("JARVIS_PG_DB", "jarvis"),
		"", ""
	if base := os.Getenv("JARVIS_PG_DSN"); base != "" {
		cfg, err := pgxpool.ParseConfig(base)
		if err != nil {
			return "", fmt.Errorf("jobdb: parse JARVIS_PG_DSN: %w", err)
		}
		cc := cfg.ConnConfig
		if cc.Host != "" {
			host = cc.Host
		}
		if cc.Port > 0 {
			port = strconv.Itoa(int(cc.Port))
		}
		if cc.Database != "" {
			db = cc.Database
		}
		// pgx folds sslmode into its TLS config and does not hand it back,
		// so read the two TLS params off the raw DSN instead.
		sslmode = dsnParam(base, "sslmode")
		root = dsnParam(base, "sslrootcert")
	}
	if sslmode == "" {
		sslmode = "verify-full"
	}
	if root == "" {
		root = caFile()
	}
	return fmt.Sprintf("postgres://%s@%s:%s/%s?sslmode=%s&sslrootcert=%s",
		url.UserPassword(ownerRole, pw).String(), host, port, url.PathEscape(db),
		url.QueryEscape(sslmode), url.QueryEscape(root)), nil
}

// ownerSecret reads the owner password from the secrets store. The value is
// trimmed: "echo <pw> | jarvis-secrets add postgres-owner" stores the
// newline too, and a newline in a DSN is a parse error nobody would trace.
func ownerSecret() (string, error) {
	st, err := secrets.Open(agentjob.DataDir())
	if err != nil {
		return "", fmt.Errorf("jobdb: secrets: %w", err)
	}
	pw, err := st.Get(ownerSecretName)
	if err != nil {
		return "", fmt.Errorf("jobdb: owner password: %w (add it: echo <pw> | jarvis-secrets add %s)", err, ownerSecretName)
	}
	return strings.TrimSpace(pw), nil
}

// caFile is the Jarvis LAN CA the server certificate is verified against.
func caFile() string {
	if f := os.Getenv("JARVIS_CA_FILE"); f != "" {
		return f
	}
	if f := filepath.Join(agentjob.DataDir(), "tls", "jarvis-ca.crt"); fileExists(f) {
		return f
	}
	return "/etc/jarvis/jarvis-ca.crt"
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// dsnParam pulls one parameter out of a raw DSN string.
func dsnParam(dsn, name string) string {
	re := regexp.MustCompile(`[?&]` + regexp.QuoteMeta(name) + `=([^&\s]*)`)
	m := re.FindStringSubmatch(dsn)
	if m == nil {
		return ""
	}
	return m[1]
}

// openStoreForDB opens the file store (for its documents and its lazy
// Postgres pool — s.db() reads JARVIS_PG_DSN, else the infra settings) for
// the backfill/verify/export subcommands. The pool is released by Close.
func openStoreForDB() (*agentjob.Store, int) {
	s, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		die("%v", err)
	}
	return s, 0
}

// dbBackfill is "jarvis-jobs db backfill [-dry-run]" (card pgq-10): copy
// the file store into Postgres without ever overwriting a row. It prints
// what a pass found — jobs inserted/existing/bad and runs inserted/
// existing, plus the events, files and settings that follow.
func dbBackfill(args []string) int {
	fs := flag.NewFlagSet("db backfill", flag.ContinueOnError)
	dry := fs.Bool("dry-run", false, "count what a real pass would write; write nothing")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	s, _ := openStoreForDB()
	rep, err := s.Backfill(context.Background(), *dry)
	if err != nil {
		die("%v", err)
	}
	if *dry {
		fmt.Println("(dry run — nothing written)")
	}
	fmt.Printf("jobs      inserted %d  existing %d  bad %d\n",
		rep.JobsInserted, rep.JobsExisting, rep.JobsBad)
	fmt.Printf("events    inserted %d\n", rep.EventsInserted)
	fmt.Printf("files     inserted %d\n", rep.FilesInserted)
	fmt.Printf("settings  inserted %d  existing %d\n",
		rep.SettingsInserted, rep.SettingsExisting)
	fmt.Printf("runs      inserted %d  existing %d\n",
		rep.RunsInserted, rep.RunsExisting)
	return 0
}

// dbVerify is "jarvis-jobs db verify [-fix] [-limit N]" (card pgq-10):
// compare both sides document by document, print missing|differs|extra
// <id> <fields>, exit 1 if anything differs. -fix repairs from the side
// the mode calls the truth, then re-verifies: the exit code reports the
// final state.
func dbVerify(args []string) int {
	fs := flag.NewFlagSet("db verify", flag.ContinueOnError)
	fix := fs.Bool("fix", false, "repair from the files (files/dual) or from the row (db/dbonly)")
	limit := fs.Int("limit", 0, "examine at most N ids (0 = all)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	s, _ := openStoreForDB()
	ctx := context.Background()
	rep, err := s.Verify(ctx, agentjob.VerifyOptions{Limit: *limit, Fix: *fix})
	if err != nil {
		die("%v", err)
	}
	printVerifyReport(rep)
	if *fix {
		if rep.Fixed > 0 {
			fmt.Printf("fixed %d — re-verifying\n", rep.Fixed)
			after, err := s.Verify(ctx, agentjob.VerifyOptions{Limit: *limit})
			if err != nil {
				die("%v", err)
			}
			printVerifyReport(after)
			rep = after
		}
	}
	if !rep.Clean() {
		return 1
	}
	fmt.Printf("verify: clean (%d ids examined)\n", rep.Checked)
	return 0
}

// printVerifyReport prints one finding per line, in the card's shape:
// missing <id>, differs <id> <fields...>, extra <id>.
func printVerifyReport(rep agentjob.VerifyReport) {
	for _, id := range rep.Missing {
		fmt.Printf("missing %s\n", id)
	}
	for _, d := range rep.Differs {
		fmt.Printf("differs %s %s\n", d.ID, strings.Join(d.Fields, " "))
	}
	for _, id := range rep.Extra {
		fmt.Printf("extra %s\n", id)
	}
}

// dbExport is "jarvis-jobs db export [-dir D]" (card pgq-10): write every
// row back out to disk — the rollback path out of dbonly. Without -dir it
// exports into the live store.
func dbExport(args []string) int {
	fs := flag.NewFlagSet("db export", flag.ContinueOnError)
	dir := fs.String("dir", "", "write into this directory instead of the live store")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	s, _ := openStoreForDB()
	rep, err := s.Export(context.Background(), *dir)
	if err != nil {
		die("%v", err)
	}
	fmt.Printf("exported %d jobs (%d files) into %s\n", rep.Jobs, rep.Files, rep.Dir)
	return 0
}
