package agentjob

// Backfill, verify and export (card pgq-10): the three moves between the
// file store and Postgres that the cutover to dbonly (pgq-13) needs.
//
//   - Backfill copies what the files hold into the database — jobs, their
//     synthetic event ledger, coordination files, settings and the
//     jobs.jsonl run history — without ever overwriting a row the dual
//     write (pgq-9) already owns. It is safe to run twice, and against a
//     store that is already mirroring.
//   - Verify compares both sides document by document (normalized through
//     the Go structs, so formatting and field order never matter) and
//     reports missing / differs / extra; -fix repairs from the side the
//     store's mode calls the truth.
//   - Export writes every row back out to disk — the rollback path out of
//     dbonly, into the live store or a directory of your choice.
//
// None of them change the backend mode: they connect through PoolFor(s)
// (JARVIS_PG_DSN, else the infra settings + secrets) and work in any mode.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// BackfillReport counts what one Backfill pass found and did. JobsBad is
// a job directory with a job.json the store cannot read (Get or marshal
// failed) — backfill skips it and says so, it does not guess.
type BackfillReport struct {
	JobsInserted     int
	JobsExisting     int
	JobsBad          int
	EventsInserted   int
	FilesInserted    int
	SettingsInserted int
	SettingsExisting int
	RunsInserted     int
	RunsExisting     int
	DryRun           bool
}

// VerifyDiff is one job whose file documents and database row disagree,
// with the fields that differ (paths like "state.summary", or a file name
// when the file itself could not be read or parsed).
type VerifyDiff struct {
	ID     string
	Fields []string
}

// VerifyReport is one Verify pass. Missing: a job directory with no row.
// Extra: a row with no job directory. Clean is true when nothing differs
// and the two sides hold the same ids.
type VerifyReport struct {
	Missing []string
	Extra   []string
	Differs []VerifyDiff
	Fixed   int // repairs applied (-fix only)
	Checked int // ids examined (after Limit)
}

// Clean reports whether verify found nothing.
func (r VerifyReport) Clean() bool {
	return len(r.Missing) == 0 && len(r.Extra) == 0 && len(r.Differs) == 0
}

// ExportReport counts what one Export pass wrote.
type ExportReport struct {
	Jobs  int
	Files int
	Dir   string
}

// VerifyOptions tunes one Verify pass: Limit caps the number of ids
// examined (0 = all, sorted union of both sides — a smoke test on a big
// store), Fix repairs what it finds from the side the mode calls the
// truth (files in files/dual, the row in db/dbonly).
type VerifyOptions struct {
	Limit int
	Fix   bool
}

// Backfill copies the file store into Postgres. For every jobs/<id>/ with
// a job.json it Inserts the row only when missing (the dual write is
// always newer, so a row that exists is never touched); an inserted job
// also gets its synthetic event ledger (actor "backfill", detail
// {"synthetic":true}, backdated to the timestamps the job carries), its
// dbFiles, and — once per pass — the settings and the jobs.jsonl history.
// dryRun writes nothing and counts what a real pass would.
func (s *Store) Backfill(ctx context.Context, dryRun bool) (BackfillReport, error) {
	var rep BackfillReport
	rep.DryRun = dryRun
	pool, err := PoolFor(s)
	if err != nil {
		return rep, err
	}
	entries, err := os.ReadDir(filepath.Join(s.dir, "jobs"))
	if err != nil {
		if os.IsNotExist(err) {
			return rep, nil // no jobs at all: nothing to backfill
		}
		return rep, err
	}
	for _, e := range entries {
		if !e.IsDir() || !ValidID(e.Name()) {
			continue
		}
		id := e.Name()
		if _, err := os.Stat(filepath.Join(s.JobDir(id), "job.json")); err != nil {
			continue // a directory without job.json is not a job
		}
		j, err := s.Get(id)
		if err != nil {
			rep.JobsBad++
			continue
		}
		row, err := s.rowFor(j)
		if err != nil {
			rep.JobsBad++
			continue
		}
		if dryRun {
			n, err := countRows(ctx, pool, `SELECT 1 FROM jobs WHERE id = $1`, id)
			if err != nil {
				return rep, err
			}
			if n > 0 {
				rep.JobsExisting++
			} else {
				rep.JobsInserted++
			}
			continue
		}
		inserted, err := jobdb.InsertJobIfMissing(ctx, pool, row)
		if err != nil {
			return rep, err
		}
		if !inserted {
			rep.JobsExisting++
			continue
		}
		rep.JobsInserted++
		nEv, nFi, err := s.backfillJobExtras(ctx, pool, id, j)
		if err != nil {
			return rep, err
		}
		rep.EventsInserted += nEv
		rep.FilesInserted += nFi
	}
	nIns, nEx, err := s.backfillSettings(ctx, pool, dryRun)
	if err != nil {
		return rep, err
	}
	rep.SettingsInserted, rep.SettingsExisting = nIns, nEx
	nIns, nEx, err = s.backfillRuns(ctx, pool, dryRun)
	if err != nil {
		return rep, err
	}
	rep.RunsInserted, rep.RunsExisting = nIns, nEx
	return rep, nil
}

// rowFor builds the JobRow a job's documents imply — the same routing
// columns the dual write computes (PoolFor, Epic, affinityFromJob).
func (s *Store) rowFor(j Job) (jobdb.JobRow, error) {
	specB, err := json.Marshal(j.Spec)
	if err != nil {
		return jobdb.JobRow{}, err
	}
	stateB, err := json.Marshal(j.State)
	if err != nil {
		return jobdb.JobRow{}, err
	}
	return jobdb.JobRow{
		ID: j.ID, Spec: specB, State: stateB,
		Pool: "default", Grp: j.Epic,
		Affinity: affinityFromJob(j),
	}, nil
}

// syntheticEvent is one ledger line Backfill writes with its own `at`:
// jobdb.AppendEvent defaults the timestamp to now, and a backfill must
// place the events where the job actually lived.
type syntheticEvent struct {
	kind string
	at   time.Time
}

// syntheticDetail marks the ledger lines backfill invented.
var syntheticDetail = []byte(`{"synthetic":true}`)

// backfillJobExtras writes the synthetic events and the dbFiles of a job
// that was just inserted. The events follow the timestamps the job
// carries: ingested at created_at, claimed/started at the state's times,
// finished/failed/skipped at finished_at when the status says so, then
// backfilled at now. An unparseable timestamp skips its event — a bad
// date must not lose the job.
func (s *Store) backfillJobExtras(ctx context.Context, pool *pgxpool.Pool, id string, j Job) (events, files int, err error) {
	var evs []syntheticEvent
	if !j.Spec.CreatedAt.IsZero() {
		evs = append(evs, syntheticEvent{EventIngested, j.Spec.CreatedAt})
	}
	if t, ok := parseBackfillTS(j.State.ClaimedAt); ok {
		evs = append(evs, syntheticEvent{EventClaimed, t})
	}
	if t, ok := parseBackfillTS(j.State.StartedAt); ok {
		evs = append(evs, syntheticEvent{EventStarted, t})
	}
	if kind, ok := statusKinds[j.State.Status]; ok {
		switch kind {
		case EventFinished, EventFailed, EventSkipped:
			if t, ok := parseBackfillTS(j.State.FinishedAt); ok {
				evs = append(evs, syntheticEvent{kind, t})
			}
		}
	}
	evs = append(evs, syntheticEvent{EventBackfilled, time.Now().UTC()})
	for _, e := range evs {
		tag, err := pool.Exec(ctx,
			`INSERT INTO job_events (at, job_id, event, actor, detail) VALUES ($1, $2, $3, 'backfill', $4)`,
			e.at, id, e.kind, syntheticDetail)
		if err != nil {
			return events, files, fmt.Errorf("agentjob: backfill event %s %s: %w", id, e.kind, err)
		}
		if tag.RowsAffected() == 1 {
			events++
		}
	}
	for _, name := range dbFiles {
		body, err := os.ReadFile(filepath.Join(s.JobDir(id), name))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return events, files, err
		}
		if err := jobdb.PutFile(ctx, pool, id, name, body); err != nil {
			return events, files, err
		}
		files++
	}
	return events, files, nil
}

// backfillSettings copies every settings/*.json and the store-root
// band_order.json into store_settings, when missing (the live setting
// wins — backfill never overwrites what the store already wrote).
func (s *Store) backfillSettings(ctx context.Context, pool *pgxpool.Pool, dryRun bool) (inserted, existing int, err error) {
	type settingFile struct{ name, path string }
	var files []settingFile
	entries, err := os.ReadDir(s.settingsDir())
	switch {
	case err == nil:
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			name := strings.TrimSuffix(e.Name(), ".json")
			if name == bandOrderFile {
				continue // band_order lives at the store root, not in settings/
			}
			files = append(files, settingFile{name, filepath.Join(s.settingsDir(), e.Name())})
		}
	case !os.IsNotExist(err):
		return 0, 0, err
	}
	if b, err := os.Stat(s.bandOrderPath()); err == nil && !b.IsDir() {
		files = append(files, settingFile{bandOrderFile, s.bandOrderPath()})
	}
	for _, f := range files {
		body, err := os.ReadFile(f.path)
		if err != nil {
			return inserted, existing, err
		}
		if dryRun {
			n, err := countRows(ctx, pool, `SELECT 1 FROM store_settings WHERE name = $1`, f.name)
			if err != nil {
				return inserted, existing, err
			}
			if n > 0 {
				existing++
			} else {
				inserted++
			}
			continue
		}
		tag, err := pool.Exec(ctx,
			`INSERT INTO store_settings (name, value) VALUES ($1, $2) ON CONFLICT (name) DO NOTHING`,
			f.name, string(body))
		if err != nil {
			return inserted, existing, fmt.Errorf("agentjob: backfill setting %s: %w", f.name, err)
		}
		if tag.RowsAffected() == 1 {
			inserted++
		} else {
			existing++
		}
	}
	return inserted, existing, nil
}

// histRun is one (id, started_at) pair from jobs.jsonl, merged from the
// running record that opened it and the terminal record that closed it.
type histRun struct {
	rec      queue.JobRecord
	started  time.Time
	finished time.Time
	closed   bool
}

// outcome maps the closing record's status onto job_runs.outcome. A run
// nothing ever closed is unpaired: outcome "unknown", per the card.
func (r histRun) outcome() string {
	if !r.closed {
		return "unknown"
	}
	return r.rec.Status
}

// backfillRuns replays <dir>/jobs.jsonl into job_runs with source
// "history". Pairing: a "running" record opens a run, the next record
// with the same id and started_at carrying a terminal status closes it
// (queue.History writes the terminal record as a rewrite of the same
// run); a run nothing closed keeps outcome "unknown". ON CONFLICT
// (job_id, started_at) DO NOTHING — a run the store already recorded is
// never touched.
func (s *Store) backfillRuns(ctx context.Context, pool *pgxpool.Pool, dryRun bool) (inserted, existing int, err error) {
	f, err := os.Open(filepath.Join(s.dir, "jobs.jsonl"))
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	defer f.Close()

	var order []string
	runs := map[string]*histRun{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024) // history lines carry titles and summaries
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var rec queue.JobRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			continue // an unreadable line is skipped, not fatal
		}
		started, ok := parseBackfillTS(rec.StartedAt)
		if rec.ID == "" || !ok {
			continue
		}
		key := rec.ID + "\x00" + rec.StartedAt
		r, ok := runs[key]
		if !ok {
			r = &histRun{rec: rec, started: started}
			runs[key] = r
			order = append(order, key)
		}
		if r.closed {
			continue
		}
		switch rec.Status {
		case "completed", "failed", "denied":
			r.rec, r.closed = rec, true
			if t, ok := parseBackfillTS(rec.FinishedAt); ok {
				r.finished = t
			}
		case "running":
			// the opening record: kept as-is until a terminal closes it
		}
	}

	for _, key := range order {
		r := runs[key]
		if dryRun {
			n, err := countRows(ctx, pool,
				`SELECT 1 FROM job_runs WHERE job_id = $1 AND started_at = $2`, r.rec.ID, r.started)
			if err != nil {
				return inserted, existing, err
			}
			if n > 0 {
				existing++
			} else {
				inserted++
			}
			continue
		}
		var fin *time.Time
		if r.closed && !r.finished.IsZero() {
			fin = &r.finished
		}
		var durMs *int64
		if d, err := time.ParseDuration(r.rec.Duration); err == nil {
			ms := d.Milliseconds()
			durMs = &ms
		}
		var recErr any
		if r.rec.Error != "" {
			recErr = r.rec.Error
		}
		tag, err := pool.Exec(ctx, `
			INSERT INTO job_runs
				(job_id, attempt, driver, model, source, started_at, finished_at, outcome,
				 duration_ms, input_tokens, output_tokens, est_cost_usd, cost_usd, kwh, power_cost_usd, error)
			VALUES ($1, 1, $2, $3, 'history', $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
			ON CONFLICT (job_id, started_at) DO NOTHING`,
			r.rec.ID, r.rec.Driver, r.rec.Model, r.started, fin, r.outcome(), durMs,
			r.rec.InputTokens, r.rec.OutputTokens,
			r.rec.EstimatedCost, r.rec.ActualCost, r.rec.Kwh, r.rec.PowerCost, recErr)
		if err != nil {
			return inserted, existing, fmt.Errorf("agentjob: backfill run %s: %w", r.rec.ID, err)
		}
		if tag.RowsAffected() == 1 {
			inserted++
		} else {
			existing++
		}
	}
	return inserted, existing, nil
}

// Verify compares the file store and the jobs table document by document.
// Both sides are normalized through the Go structs (unmarshal Spec/State,
// marshal again), so indentation and key order never count as drift. It
// reports missing (a job directory with no row), extra (a row with no job
// directory) and differs (the documents disagree, by field); with
// opts.Fix it repairs from the side the mode calls the truth — upserting
// from the files in files/dual, rewriting the files from the row in
// db/dbonly.
func (s *Store) Verify(ctx context.Context, opts VerifyOptions) (VerifyReport, error) {
	var rep VerifyReport
	pool, err := PoolFor(s)
	if err != nil {
		return rep, err
	}
	fileIDs, err := s.fileJobIDs()
	if err != nil {
		return rep, err
	}
	rows, err := pool.Query(ctx, `SELECT id FROM jobs`)
	if err != nil {
		return rep, err
	}
	dbIDs := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return rep, err
		}
		dbIDs[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return rep, err
	}

	// The sorted union of both sides; Limit caps how much of it is examined.
	var ids []string
	seen := map[string]bool{}
	for id := range fileIDs {
		ids = append(ids, id)
		seen[id] = true
	}
	for id := range dbIDs {
		if !seen[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	if opts.Limit > 0 && len(ids) > opts.Limit {
		ids = ids[:opts.Limit]
	}
	rep.Checked = len(ids)

	dbAsTruth := s.Mode() == ModeDB || s.Mode() == ModeDBOnly
	for _, id := range ids {
		inFile, inDB := fileIDs[id], dbIDs[id]
		switch {
		case inFile && !inDB:
			rep.Missing = append(rep.Missing, id)
			if opts.Fix && !dbAsTruth {
				if err := s.upsertJobFromFiles(ctx, pool, id); err != nil {
					return rep, err
				}
				rep.Fixed++
			}
		case !inFile && inDB:
			rep.Extra = append(rep.Extra, id)
			if opts.Fix && dbAsTruth {
				if err := s.repairFromRow(ctx, pool, id); err != nil {
					return rep, err
				}
				rep.Fixed++
			}
		default:
			diff, err := s.verifyJobDocs(ctx, pool, id)
			if err != nil {
				return rep, err
			}
			if len(diff.Fields) > 0 {
				rep.Differs = append(rep.Differs, diff)
				if opts.Fix {
					if dbAsTruth {
						err = s.repairFromRow(ctx, pool, id)
					} else {
						err = s.upsertJobFromFiles(ctx, pool, id)
					}
					if err != nil {
						return rep, err
					}
					rep.Fixed++
				}
			}
		}
	}
	return rep, nil
}

// fileJobIDs lists the job directories the store can actually read — both
// job.json and state.json present and parseable, the same bar Backfill
// sets before it inserts a row. A directory that misses the bar is not a
// job here (backfill counts it bad; verify ignores it, so a corrupt file
// neither blocks the clean check nor crashes -fix).
func (s *Store) fileJobIDs() (map[string]bool, error) {
	ids := map[string]bool{}
	entries, err := os.ReadDir(filepath.Join(s.dir, "jobs"))
	if err != nil {
		if os.IsNotExist(err) {
			return ids, nil
		}
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || !ValidID(e.Name()) {
			continue
		}
		if readableJobPair(s.JobDir(e.Name())) {
			ids[e.Name()] = true
		}
	}
	return ids, nil
}

// readableJobPair reports whether a job directory holds a job.json and a
// state.json that both parse.
func readableJobPair(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, "job.json"))
	if err != nil {
		return false
	}
	var sp Spec
	if json.Unmarshal(b, &sp) != nil {
		return false
	}
	b, err = os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return false
	}
	var st State
	return json.Unmarshal(b, &st) == nil
}

// verifyJobDocs compares one job's two documents, normalized. Fields
// names the top-level keys that differ (spec.*, state.*), or the file's
// name when the file itself is unreadable or malformed.
func (s *Store) verifyJobDocs(ctx context.Context, pool *pgxpool.Pool, id string) (VerifyDiff, error) {
	var specB, stateB []byte
	err := pool.QueryRow(ctx, `SELECT spec, state FROM jobs WHERE id = $1`, id).Scan(&specB, &stateB)
	if err != nil {
		return VerifyDiff{}, fmt.Errorf("agentjob: verify %s: %w", id, err)
	}
	diff := VerifyDiff{ID: id}
	for _, doc := range []struct {
		name   string // job.json / state.json
		prefix string // the diff-field prefix
		db     []byte
		fn     func([]byte) ([]byte, error)
	}{
		{name: "job.json", prefix: "spec", db: specB, fn: normalizeSpec},
		{name: "state.json", prefix: "state", db: stateB, fn: normalizeState},
	} {
		dbNorm, err := doc.fn(doc.db)
		if err != nil {
			return diff, fmt.Errorf("agentjob: verify %s %s: %w", id, doc.name, err)
		}
		fileNorm, ok := readNormalized(filepath.Join(s.JobDir(id), doc.name), doc.fn)
		if !ok {
			diff.Fields = append(diff.Fields, doc.name)
			continue
		}
		if !bytes.Equal(fileNorm, dbNorm) {
			fields, ferr := diffFields(doc.prefix, fileNorm, dbNorm)
			if ferr != nil {
				return diff, ferr
			}
			diff.Fields = append(diff.Fields, fields...)
		}
	}
	return diff, nil
}

// readNormalized reads a file and pushes it through fn, reporting ok=false
// when the file is unreadable or malformed (verify names the file itself).
func readNormalized(path string, fn func([]byte) ([]byte, error)) ([]byte, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	b, err := fn(raw)
	if err != nil {
		return nil, false
	}
	return b, true
}

// normalizeSpec re-marshals a job.json through the Spec struct — the same
// omitempty shape on both sides of a comparison — and applies the owner
// fallback Get applies, so a file that leaves owner empty compares equal
// to the row the store inserted from it.
func normalizeSpec(b []byte) ([]byte, error) {
	var sp Spec
	if err := json.Unmarshal(b, &sp); err != nil {
		return nil, err
	}
	if sp.Owner == "" {
		sp.Owner = DefaultOwner
	}
	return json.Marshal(&sp)
}

// normalizeState re-marshals a state.json through the State struct.
func normalizeState(b []byte) ([]byte, error) {
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	return json.Marshal(&st)
}

// diffFields lists the top-level keys (prefixed) whose values differ
// between two normalized documents.
func diffFields(prefix string, a, b []byte) ([]string, error) {
	var am, bm map[string]any
	if err := json.Unmarshal(a, &am); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &bm); err != nil {
		return nil, err
	}
	keys := map[string]bool{}
	for k := range am {
		keys[k] = true
	}
	for k := range bm {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	var out []string
	for _, k := range sorted {
		av, aok := am[k]
		bv, bok := bm[k]
		if !aok || !bok || !reflect.DeepEqual(av, bv) {
			out = append(out, prefix+"."+k)
		}
	}
	return out, nil
}

// upsertJobFromFiles repairs the row from the files (the truth in
// files/dual): the same row Backfill would build, written with UpsertJob.
func (s *Store) upsertJobFromFiles(ctx context.Context, pool *pgxpool.Pool, id string) error {
	j, err := s.Get(id)
	if err != nil {
		return err
	}
	row, err := s.rowFor(j)
	if err != nil {
		return err
	}
	return jobdb.UpsertJob(ctx, pool, row)
}

// repairFromRow writes one row's documents back to disk (the truth in
// db/dbonly): job.json, state.json and the job's stored job_files, under
// the store's own jobs/ tree.
func (s *Store) repairFromRow(ctx context.Context, pool *pgxpool.Pool, id string) error {
	var specB, stateB []byte
	err := pool.QueryRow(ctx, `SELECT spec, state FROM jobs WHERE id = $1`, id).Scan(&specB, &stateB)
	if err != nil {
		return fmt.Errorf("agentjob: repair %s: %w", id, err)
	}
	_, err = writeJobFiles(ctx, pool, s.dir, id, specB, stateB)
	return err
}

// Export writes every row back out: job.json, state.json and the row's
// job_files under <dir>/jobs/<id>/ — the rollback path out of dbonly.
// dir "" exports into the live store. Files are written atomically and
// an existing file is replaced: export is "the database is the truth".
func (s *Store) Export(ctx context.Context, dir string) (ExportReport, error) {
	var rep ExportReport
	pool, err := PoolFor(s)
	if err != nil {
		return rep, err
	}
	rep.Dir = dir
	if rep.Dir == "" {
		rep.Dir = s.dir
	}
	rows, err := pool.Query(ctx, `SELECT id, spec, state FROM jobs ORDER BY id`)
	if err != nil {
		return rep, err
	}
	type exported struct {
		id     string
		specB  []byte
		stateB []byte
	}
	var list []exported
	for rows.Next() {
		var e exported
		if err := rows.Scan(&e.id, &e.specB, &e.stateB); err != nil {
			rows.Close()
			return rep, err
		}
		list = append(list, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return rep, err
	}
	for _, e := range list {
		if !ValidID(e.id) {
			continue // the schema forbids this; never let it steer a path
		}
		n, err := writeJobFiles(ctx, pool, rep.Dir, e.id, e.specB, e.stateB)
		if err != nil {
			return rep, err
		}
		rep.Jobs++
		rep.Files += n
	}
	return rep, nil
}

// writeJobFiles writes one row's documents under base/jobs/<id>/:
// job.json and state.json normalized through the Go structs (the store's
// own write format), plus every stored job_file. It returns the number of
// job_files written.
func writeJobFiles(ctx context.Context, pool *pgxpool.Pool, base, id string, specB, stateB []byte) (int, error) {
	dir := filepath.Join(base, "jobs", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	var sp Spec
	if err := json.Unmarshal(specB, &sp); err != nil {
		return 0, fmt.Errorf("agentjob: export %s spec: %w", id, err)
	}
	if err := writeJSON(filepath.Join(dir, "job.json"), sp); err != nil {
		return 0, err
	}
	var st State
	if err := json.Unmarshal(stateB, &st); err != nil {
		return 0, fmt.Errorf("agentjob: export %s state: %w", id, err)
	}
	if err := writeJSON(filepath.Join(dir, "state.json"), st); err != nil {
		return 0, err
	}
	files, err := pool.Query(ctx, `SELECT name, body FROM job_files WHERE job_id = $1 ORDER BY name`, id)
	if err != nil {
		return 0, err
	}
	defer files.Close()
	n := 0
	for files.Next() {
		var name string
		var body []byte
		if err := files.Scan(&name, &body); err != nil {
			return n, err
		}
		if err := writeFileAtomic(filepath.Join(dir, name), body); err != nil {
			return n, err
		}
		n++
	}
	return n, files.Err()
}

// parseBackfillTS parses a store timestamp (RFC3339, with or without
// fractional seconds; the space-separated layout some old records carry).
func parseBackfillTS(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// countRows runs a SELECT 1 probe and reports whether it found a row.
func countRows(ctx context.Context, q jobdb.Querier, sql string, args ...any) (int, error) {
	var one int
	err := q.QueryRow(ctx, sql, args...).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return 1, nil
}

// dbFiles are the coordination files the backfill copies into job_files —
// the same set the pgq-8 write seam mirrored while the store ran.
var dbFiles = []string{"continuation.md", "continuation.json", "results.json", "wake.json"}

// writeFileAtomic writes b to path via a temp file + rename; CreateTemp
// makes 0600 and the store's files have always been 0644. Ported with the
// card from the write seam (the export path needs the atomic write too).
func writeFileAtomic(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
