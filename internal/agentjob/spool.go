// Postgres outages (card pgq-15): retry, spool, replay.
//
// A connection error is any failure that says "the database was not reached"
// — pgx's SafeToRetry, a net.Error, SQLSTATE class 08 or 57P01. Everything
// else is a logic error: it is returned, never retried and never spooled.
//
// The runner's final write (Runner.finish) goes through SettleWrite: on a
// connection error it retries every 10 s for up to 15 min; when the budget is
// exhausted the write is spooled to
// ~/.local/state/jarvis/jobdb-spool/<id>-<unix>.json (0600) and the caller
// exits 1. `jarvis-jobs db replay` (and `next`, best effort) drains the spool
// through the same update path, fenced as usual — a spooled write whose lease
// has moved on is recorded as a stale_write, so nothing is silently lost.
package agentjob

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// ErrSpooled wraps the error the caller sees when the final write could not
// be committed and was spooled to disk instead: the round's outcome is
// recorded, the process exits 1, and the replay puts it into the database.
var ErrSpooled = errors.New("agentjob: postgres unreachable, final write spooled")

// IsConnectionError reports whether err is a connection error — the class
// the outage policy (retry, spool) acts on. pgx's SafeToRetry, any net.Error
// (a dial/IO failure), SQLSTATE class 08 (connection exception) and 57P01
// (admin shutdown) are connection errors; every other error is a logic error
// and is never retried.
func IsConnectionError(err error) bool {
	if err == nil {
		return false
	}
	// A missing file is a logic error even though syscall.Errno (what an
	// open/stat failure carries) implements net.Error — errors.As below
	// would otherwise match every *fs.PathError wrapping an ENOENT.
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if pgconn.SafeToRetry(err) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if strings.HasPrefix(pgErr.Code, "08") || pgErr.Code == "57P01" {
			return true
		}
	}
	return false
}

// The retry policy for the final write (card pgq-15): retry every
// spoolRetryInterval for up to spoolRetryBudget, then spool. They are vars so
// the test suite can shrink them; the production values are the card's.
var (
	spoolRetryInterval = 10 * time.Second
	spoolRetryBudget   = 15 * time.Minute
)

// SpoolDir is where spooled final writes wait for the database to come back:
// ~/.local/state/jarvis/jobdb-spool, or JARVIS_SPOOL_DIR when set (the tests
// point it at a temp dir).
func SpoolDir() string {
	if d := os.Getenv("JARVIS_SPOOL_DIR"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "state", "jarvis", "jobdb-spool")
}

// SpoolRecord is one spooled final write: the job's settled State as fn
// computed it, the event that carries it, and the worker that spooled it —
// the replay fences against that worker (pgq-14) and attributes the event to
// it. At is when the spool file was written; the replay walks files in it.
type SpoolRecord struct {
	ID     string    `json:"id"`
	Worker string    `json:"worker"`
	State  State     `json:"state"`
	Event  Event     `json:"event"`
	At     time.Time `json:"at"`
}

// SpoolWrite writes rec to <id>-<unix>.json under SpoolDir, 0600, atomically
// (temp + rename), and returns the path. A spool file that cannot be written
// is the one failure the outage policy cannot recover from — it is returned,
// and the caller's write failure with it.
func SpoolWrite(rec SpoolRecord) (string, error) {
	dir := SpoolDir()
	if dir == "" {
		return "", errors.New("agentjob: spool dir unavailable (no home directory)")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".spool-*")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("%s-%d.json", rec.ID, rec.At.Unix()))
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return path, nil
}

// SpoolFiles lists the spool files (base names, sorted), skipping anything
// that is not a *.json regular file — the temp files of an interrupted write
// start with "." and never match. A missing directory is an empty spool.
func SpoolFiles() ([]string, error) {
	dir := SpoolDir()
	if dir == "" {
		return nil, errors.New("agentjob: spool dir unavailable (no home directory)")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names, nil
}

// SpoolCount is how many final writes are waiting for the database — what
// "jarvis-jobs db status" shows and what `next` checks before it replays.
func SpoolCount() int {
	names, err := SpoolFiles()
	if err != nil {
		return 0
	}
	return len(names)
}

// SettleWrite is the final write with the outage policy (card pgq-15), used
// by Runner.finish: base is the job as the round last read it, ev carries the
// round's outcome, fn settles the status against the row as the store locks
// it.
//
// A logic error (anything IsConnectionError refuses) is returned untouched —
// it is never retried and never spooled, because replaying it would fail the
// same way. A connection error is retried every spoolRetryInterval until
// spoolRetryBudget has passed; when the budget runs out the write is spooled
// and the error wraps ErrSpooled, so the CLI exits 1 and `db replay` picks
// the write up later. fn runs on every attempt and its last success is what
// gets spooled: the settled State, not the raw one.
func (s *Store) SettleWrite(base Job, ev Event, fn func(*Job) error) (Job, error) {
	var attempted *State
	wrapped := func(j *Job) error {
		err := fn(j)
		if err == nil {
			st := j.State
			attempted = &st
		}
		return err
	}
	deadline := time.Now().Add(spoolRetryBudget)
	var lastErr error
	for {
		nj, err := s.update(base.ID, ev, wrapped)
		if err == nil {
			return nj, nil
		}
		if !IsConnectionError(err) {
			return nj, err
		}
		lastErr = err
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(spoolRetryInterval)
	}
	// The budget is exhausted: spool the final write. The record carries the
	// State fn last settled (or, if fn never ran against a live row, base's —
	// still nothing silently lost).
	st := attempted
	if st == nil {
		probe := base
		if err := wrapped(&probe); err == nil {
			st = &probe.State
		}
	}
	if st == nil {
		st = &base.State
	}
	rec := SpoolRecord{
		ID: base.ID, Worker: s.WorkerID(), State: *st,
		Event: ev, At: time.Now().UTC(),
	}
	path, werr := SpoolWrite(rec)
	if werr != nil {
		return base, fmt.Errorf("agentjob: job %s: spooling the final write failed: %v (last write error: %w)",
			base.ID, werr, lastErr)
	}
	return base, fmt.Errorf("%w: %s: %v", ErrSpooled, path, lastErr)
}

// Replay outcomes for one spool file.
const (
	replayApplied  = iota // the spooled state committed to the row
	replayRecorded        // the write was fenced: a stale_write recorded it
)

// ReplaySpool drains the spool directory: each file is applied through the
// store's update path, fenced as usual (pgq-14), oldest first. A file is
// removed once applied or recorded. A connection error stops the walk —
// postgres is still down and the files stay — while any other per-file error
// (a job that no longer exists, a corrupt record) is kept for the first
// error, reported, and the walk continues: nothing is silently lost either
// way. Returns how many files were applied and recorded.
func (s *Store) ReplaySpool() (applied, recorded int, err error) {
	names, err := SpoolFiles()
	if err != nil {
		return 0, 0, err
	}
	type item struct {
		rec  SpoolRecord
		path string
	}
	var items []item
	var firstErr error
	noteErr := func(e error) {
		if firstErr == nil {
			firstErr = e
		}
	}
	for _, name := range names {
		path := filepath.Join(SpoolDir(), name)
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			noteErr(fmt.Errorf("jobdb: spool %s: read: %w", name, rerr))
			continue
		}
		var rec SpoolRecord
		if uerr := json.Unmarshal(b, &rec); uerr != nil {
			noteErr(fmt.Errorf("jobdb: spool %s: parse: %w", name, uerr))
			continue
		}
		items = append(items, item{rec: rec, path: path})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].rec.At.Before(items[j].rec.At) })
	for _, it := range items {
		kind, kerr := s.replayOne(it.rec)
		switch {
		case kerr == nil:
			if kind == replayApplied {
				applied++
			} else {
				recorded++
			}
			if rerr := os.Remove(it.path); rerr != nil {
				noteErr(fmt.Errorf("jobdb: spool %s: remove: %w", it.path, rerr))
			}
		case IsConnectionError(kerr):
			// Postgres is still down: stop, keep the walk where it was.
			return applied, recorded, fmt.Errorf("jobdb: replay %s: %w", it.rec.ID, kerr)
		default:
			// The job is gone or the write was refused for another reason:
			// the file stays for a human, the walk moves on.
			noteErr(fmt.Errorf("jobdb: replay %s: %w", it.rec.ID, kerr))
		}
	}
	return applied, recorded, firstErr
}

// replayOne applies one spooled record. The fencing (card pgq-14) is armed
// the same way a running round's is: this store's keeper holds the id, and
// the worker identity is pinned to the record's — the worker that spooled the
// write — so updateDB's fence compares the row's lease against that worker.
// The lease still belongs to it (or to nobody): the state commits. The lease
// has moved to another worker: updateDB refuses the write and records the
// stale_write with the spooled summary, and this returns replayRecorded —
// the file is accounted for, nothing silently lost.
func (s *Store) replayOne(rec SpoolRecord) (int, error) {
	if rec.ID == "" {
		return 0, errors.New("agentjob: spool record has no id")
	}
	prevWorker, had := os.LookupEnv("JARVIS_WORKER_ID")
	if rec.Worker != "" {
		if serr := os.Setenv("JARVIS_WORKER_ID", rec.Worker); serr != nil {
			return 0, serr
		}
	}
	s.startKeeper(rec.ID)
	defer func() {
		s.stopKeeper()
		if had {
			_ = os.Setenv("JARVIS_WORKER_ID", prevWorker)
		} else {
			_ = os.Unsetenv("JARVIS_WORKER_ID")
		}
	}()
	st := rec.State
	_, err := s.update(rec.ID, rec.Event, func(j *Job) error {
		j.State = st
		return nil
	})
	if errors.Is(err, ErrLeaseLost) {
		// updateDB already wrote the stale_write (its own transaction, with
		// the spooled summary in the detail): recorded, not applied.
		return replayRecorded, nil
	}
	return replayApplied, err
}