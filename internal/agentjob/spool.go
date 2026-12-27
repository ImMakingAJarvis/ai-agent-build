// The Postgres-outage policy for the job store's final write.
//
// A round's last write (Runner.Finish settling the job) must not be lost
// because Postgres is down at the worst moment. It applies where the
// database is the truth (db and dbonly); in files and dual mode the files
// are the record. In order:
//
//  1. classify: a connection-level failure is safe to retry; anything else
//     is a bug or bad data, and retrying or spooling would only hide it.
//  2. SettleWrite: retry for 15 minutes with exponential backoff.
//  3. SpoolWrite: when the window closes, the settled state goes to
//     ~/.local/state/jarvis/jobdb-spool/, one file per pending write.
//  4. Replay: once the database is back, the spool is applied oldest first
//     through the store's own write path, so events, doorbells and lease
//     fencing behave as they do for a live write. A job that moved on in
//     the meantime keeps its newer state and gets a stale_write event.
package agentjob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// ErrSpooled wraps the error returned by SettleWrite when the retry
// window closed and the write was spooled to disk: the record is safe
// (Replay applies it) but it is not in the database yet.
var ErrSpooled = errors.New("agentjob: write spooled to disk for replay")

// Retry tuning for the final write. These are vars (not consts) so the
// tests can shorten the window; production never changes them.
var (
	// spoolRetryWindow is how long the final write keeps retrying the
	// database before spooling (the job spec: 15 minutes).
	spoolRetryWindow = 15 * time.Minute
	// spoolRetryBase is the first backoff step; it doubles each attempt.
	spoolRetryBase = 1 * time.Second
	// spoolRetryMax caps the backoff so the tail of the window still
	// polls often enough to catch a fast recovery.
	spoolRetryMax = 30 * time.Second
)

// classify reports whether err is a connection-level failure — the kind
// where the database may come back and the write may succeed on a retry.
//
// True for:
//   - errors pgconn.SafeToRetry recognises,
//   - errors implementing net.Error with Timeout() or Temporary() true,
//   - failed dials (*net.OpError with Op "dial": connection refused,
//     no route, DNS),
//   - SQLSTATE class 08 (connection exception) and code 57P01 (admin
//     shutdown).
//
// Everything else — syntax errors, constraint violations, a missing
// file — is a hard error and must NOT be spooled: replaying it would
// fail the same way forever.
//
// pgconn.SafeToRetry type-asserts on the bare error, so wrapped errors
// are matched here with errors.As instead.
func classify(err error) bool {
	if err == nil {
		return false
	}
	// A missing file is never an outage. syscall.Errno implements
	// net.Error, so a *fs.PathError wrapping ENOENT would otherwise
	// risk classifying as a connection failure — check first.
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if pgconn.SafeToRetry(err) {
		return true
	}
	// net.Error Timeout()/Temporary(): Temporary is deprecated in the
	// stdlib but still part of the interface, and dial errors still
	// set it on some platforms.
	var ne net.Error
	if errors.As(err, &ne) && (ne.Timeout() || ne.Temporary()) {
		return true
	}
	// A failed dial (connection refused, no route, DNS) reaches us as
	// *net.OpError{Op:"dial"} inside pgconn's connect errors — and
	// pgconn.SafeToRetry does not see it: pgx v5.13's *ConnectError has
	// no SafeToRetry method, so a dead database would classify as a hard
	// error and the retry window would never run. A failed dial never
	// sent data to the server: it is always safe to retry.
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if strings.HasPrefix(pgErr.Code, "08") { // connection exception class
			return true
		}
		if pgErr.Code == "57P01" { // admin shutdown
			return true
		}
	}
	return false
}

// SpooledWrite is one pending settle: the job and the state the round
// ended with.
type SpooledWrite struct {
	// At is when the write was spooled, RFC3339 with nanoseconds (UTC).
	// It is also the filename prefix, so replay can order oldest first.
	At string `json:"at"`
	// JobID is the job the write belongs to.
	JobID string `json:"job_id"`
	// Op names the write's purpose ("finish"). It is part of the filename.
	Op string `json:"op"`
	// State is the settled state document.
	State State `json:"state"`
}

// EnvSpoolDir overrides the spool directory (tests; never needed in
// production).
const EnvSpoolDir = "JARVIS_SPOOL_DIR"

// SpoolDir returns the spool directory: $JARVIS_SPOOL_DIR when set,
// else ~/.local/state/jarvis/jobdb-spool.
func SpoolDir() (string, error) {
	if d := os.Getenv(EnvSpoolDir); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("agentjob: spool dir: home: %w", err)
	}
	return filepath.Join(home, ".local", "state", "jarvis", "jobdb-spool"), nil
}

// sanitizeName keeps a filename component to characters that are safe
// everywhere (job ids are hex-like today, but the spool must not depend
// on that).
func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "job"
	}
	return b.String()
}

// spoolFileName builds <RFC3339-nanos>_<jobid>_<op>.json.
func spoolFileName(w SpooledWrite) string {
	return fmt.Sprintf("%s_%s_%s.json", w.At, sanitizeName(w.JobID), sanitizeName(w.Op))
}

// SpoolWrite writes one pending write to the spool directory as a single
// JSON file at mode 0600, atomically (temp file plus rename), so a
// crash mid-write can never leave a half file that Replay would trip on.
func SpoolWrite(w SpooledWrite) error {
	if w.At == "" {
		w.At = time.Now().UTC().Format(time.RFC3339Nano)
	}
	dir, err := SpoolDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("agentjob: spool dir: %w", err)
	}
	data, err := json.Marshal(&w)
	if err != nil {
		return fmt.Errorf("agentjob: spool encode: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".spool-*")
	if err != nil {
		return fmt.Errorf("agentjob: spool temp: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		// On any failure path the temp file must not linger in the
		// spool dir (replay only picks up *.json, but keep it clean).
		_ = os.Remove(tmpName)
	}()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("agentjob: spool write: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("agentjob: spool sync: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("agentjob: spool chmod: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("agentjob: spool close: %w", err)
	}
	final := filepath.Join(dir, spoolFileName(w))
	if err := os.Rename(tmpName, final); err != nil {
		return fmt.Errorf("agentjob: spool rename: %w", err)
	}
	return nil
}

// SettleWrite is the runner's final write: it calls write (the database
// write for the round's settled state). A hard error (classify false) is
// returned as-is and never spooled. A connection error is retried with
// exponential backoff (spoolRetryBase doubling to spoolRetryMax) until
// spoolRetryWindow has passed or ctx is done; then the full payload is
// spooled to disk and the returned error wraps ErrSpooled (with the
// last database error inside it).
//
// write is only retried while classify says the failure is a connection
// failure — the caller's write function may return anything.
func SettleWrite(ctx context.Context, w SpooledWrite, write func(ctx context.Context) error) error {
	if w.At == "" {
		w.At = time.Now().UTC().Format(time.RFC3339Nano)
	}
	deadline := time.Now().Add(spoolRetryWindow)
	backoff := spoolRetryBase
	var lastErr error // the last connection error, reported inside ErrSpooled
	for {
		err := write(ctx)
		if err == nil {
			return nil
		}
		if !classify(err) {
			// Hard error: retrying or spooling would only hide a bug.
			return err
		}
		lastErr = err
		// Connection failure: retry until the window closes.
		if ctx.Err() != nil || !time.Now().Add(backoff).Before(deadline) {
			break
		}
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
		}
		if backoff *= 2; backoff > spoolRetryMax {
			backoff = spoolRetryMax
		}
	}
	// Window exhausted (or ctx done) on a connection failure: spool the
	// payload so the record survives until Replay.
	if serr := SpoolWrite(w); serr != nil {
		return fmt.Errorf("agentjob: settle write failed and spool failed too: spool: %w; last: %w", serr, lastErr)
	}
	return fmt.Errorf("agentjob: settle write spooled after retry window: %w; last: %w", ErrSpooled, lastErr)
}

// Replay applies the spool directory's pending writes through the store,
// oldest first (by the payload's At timestamp, filename as tiebreak), and
// deletes each file only after its write committed. It returns the number
// of files dealt with.
//
//   - No spool directory: nothing to do, (0, nil).
//   - A corrupt (unparseable) file is quarantined to <name>.bad and replay
//     continues: one bad file must not block the rest.
//   - An apply failure stops the replay and returns the error; the file
//     stays for the next attempt, and order is kept.
func Replay(ctx context.Context, s *Store) (int, error) {
	return replayWith(ctx, func(_ context.Context, w SpooledWrite) error {
		return s.applySpooled(w)
	})
}

// applySpooled writes one spooled state if the job is still where that
// round left it. Otherwise (the lease expired and the job was requeued, or
// another round claimed it) the row wins and the attempt is recorded as a
// stale_write, so the summary is not silently lost.
func (s *Store) applySpooled(w SpooledWrite) error {
	stale, from := false, ""
	_, err := s.update(w.JobID, Event{}, func(j *Job) error {
		if !sameRound(j.State, w.State) {
			stale, from = !reflect.DeepEqual(j.State, w.State), j.Status
			return ErrNoChange
		}
		j.State = w.State
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil // purged since: nothing left to settle
	}
	if err != nil {
		return err
	}
	if stale {
		s.writeStaleWrite(w.JobID, from, w.State)
		return nil
	}
	_, err = s.SweepDeps()
	return err
}

// sameRound reports whether cur is still the in-flight round that produced
// settled.
func sameRound(cur, settled State) bool {
	switch cur.Status {
	case Claimed, Running, Paused:
		return cur.StartedAt == settled.StartedAt
	}
	return false
}

// replayWith is Replay with the apply step injectable (tests drive it
// without a database).
func replayWith(ctx context.Context, apply func(ctx context.Context, w SpooledWrite) error) (int, error) {
	dir, err := SpoolDir()
	if err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil // nothing spooled
	}
	if err != nil {
		return 0, fmt.Errorf("agentjob: replay: read spool dir: %w", err)
	}

	type item struct {
		at   time.Time
		name string
		w    SpooledWrite
	}
	var items []item
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return 0, fmt.Errorf("agentjob: replay: read %s: %w", e.Name(), rerr)
		}
		var w SpooledWrite
		if jerr := json.Unmarshal(data, &w); jerr != nil {
			// Corrupt file: quarantine it, keep going.
			_ = os.Rename(path, path+".bad")
			continue
		}
		at, perr := time.Parse(time.RFC3339Nano, w.At)
		if perr != nil {
			at = time.Time{} // unparseable timestamp sorts first; name breaks ties
		}
		items = append(items, item{at: at, name: e.Name(), w: w})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].at.Equal(items[j].at) {
			return items[i].at.Before(items[j].at)
		}
		return items[i].name < items[j].name
	})

	n := 0
	for _, it := range items {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return n, ctxErr
		}
		if aerr := apply(ctx, it.w); aerr != nil {
			// The file stays: it was not applied, so it is not deleted.
			return n, fmt.Errorf("agentjob: replay %s: %w", it.name, aerr)
		}
		// Applied and committed — now (and only now) delete the file.
		if derr := os.Remove(filepath.Join(dir, it.name)); derr != nil {
			return n, fmt.Errorf("agentjob: replay %s: applied but delete failed: %w", it.name, derr)
		}
		n++
	}
	return n, nil
}

// settle writes a finished round's state. Where the database is the truth,
// a connection failure is retried and then spooled, and a spooled settle is
// not a failed round: the record is safe on disk and Replay applies it.
func (r *Runner) settle(id string, st State) error {
	if !r.Store.readsDB() {
		return r.Store.SetStatus(id, st)
	}
	w := SpooledWrite{JobID: id, Op: "finish", State: st}
	err := SettleWrite(context.Background(), w, func(context.Context) error {
		return r.Store.SetStatus(id, st)
	})
	if errors.Is(err, ErrSpooled) {
		r.Store.dbError(id, "settle", err)
		return nil
	}
	return err
}
