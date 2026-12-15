// db.go — the `jarvis-jobs db` command group (card jobs-show-list-json).
//
// `db mode` shows or switches the job store's backend mode (files, dual,
// db, dbonly). The mode lives in <dataDir>/settings/jobs_backend.json and
// is overridden by $JARVIS_JOBS_BACKEND; see internal/agentjob/backend.go.
//
// `db` is allowed here now that the read path exists (card
// agentjob-db-read-path): in dual and db modes Postgres answers the
// reads and takes the writes with the files kept in step, so switching
// to them is a supported operation, not a refused one.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// dbModeSetting mirrors agentjob's settings key for the backend mode
// (settingJobsBackend, unexported there): the reader below names the
// same file the store's writer (Store.SetMode) writes.
const dbModeSetting = "jobs_backend"

// validDBMode parses a mode value, case-insensitively. All four modes
// are valid — files, dual, db and dbonly.
func validDBMode(s string) (agentjob.Mode, bool) {
	switch m := agentjob.Mode(strings.TrimSpace(strings.ToLower(s))); m {
	case agentjob.ModeFiles, agentjob.ModeDual, agentjob.ModeDB, agentjob.ModeDBOnly:
		return m, true
	}
	return "", false
}

// backendModeWithSource returns the effective mode and where it came
// from: the environment override, the settings file, or the built-in
// default. agentjob's resolveMode returns only the mode, so the source
// is derived here with the same resolution order.
func backendModeWithSource(s *agentjob.Store) (agentjob.Mode, string) {
	if env := os.Getenv(agentjob.EnvJobsBackend); env != "" {
		if m, ok := validDBMode(env); ok {
			return m, "env $" + agentjob.EnvJobsBackend
		}
	}
	if v, err := s.GetSetting(dbModeSetting); err == nil && v != "" {
		if m, ok := validDBMode(v); ok {
			return m, "file " + filepath.Join(s.Dir(), "settings", dbModeSetting+".json")
		}
	}
	return agentjob.ModeFiles, "default"
}

// cmdDB dispatches the `db` subcommands.
func cmdDB(store *agentjob.Store, args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: jarvis-jobs db mode|replay|status|default-affinity")
	}
	switch args[0] {
	case "mode":
		return cmdDBMode(store, args[1:], out)
	case "replay":
		return cmdDBReplay(store, args[1:], out)
	case "status":
		return cmdDBStatus(store, out)
	case "default-affinity":
		return cmdDBDefaultAffinity(args[1:], out)
	default:
		return fmt.Errorf("unknown db subcommand %q (want: mode, replay, status, default-affinity)", args[0])
	}
}

// cmdDBDefaultAffinity prints the affinity key a lane maps to (card
// jobs-lanes-and-next-wait): the affinity half of the doorbell routing
// key "<pool>.<affinity>" that a worker on the lane binds beside "any"
// and its own node. It reads the lane table in lanes.go and nothing else
// — no store, no database — so it answers the same way in every mode.
//
//	jarvis-jobs db default-affinity local   # -> box
func cmdDBDefaultAffinity(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("db default-affinity", flag.ContinueOnError)
	fs.SetOutput(out)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: jarvis-jobs db default-affinity <lane>")
	}
	lane := fs.Arg(0)
	if !validLane(lane) {
		return fmt.Errorf("bad lane %q (empty, local or cloud)", lane)
	}
	aff, ok := DefaultAffinityForLane(lane)
	if !ok {
		return fmt.Errorf("lane %q has no affinity", lane)
	}
	name := lane
	if name == "" {
		name = "(default)"
	}
	fmt.Fprintf(out, "%s\t%s\n", name, aff)
	return nil
}

// spoolStats counts the pending writes (*.json) and quarantined files
// (*.bad) in the spool directory and returns the oldest pending write's
// spool time (the file's mtime — the payload's At is equivalent, but the
// mtime survives a payload whose timestamp field was tampered with). A
// missing directory is "nothing spooled", not an error: the spool is only
// created when a write is first spooled.
func spoolStats(dir string) (pending int, oldest time.Time, bad int, err error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, time.Time{}, 0, nil
	}
	if err != nil {
		return 0, time.Time{}, 0, err
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		switch {
		case strings.HasSuffix(name, ".json"):
			pending++
			if fi, ferr := e.Info(); ferr == nil {
				if oldest.IsZero() || fi.ModTime().Before(oldest) {
					oldest = fi.ModTime()
				}
			}
		case strings.HasSuffix(name, ".bad"):
			bad++
		}
	}
	return pending, oldest, bad, nil
}

// cmdDBReplay applies the spool directory's pending writes to the
// database, oldest first, and prints how many were applied (card
// jobs-spool-cmd). A connection failure surfaces as the CLI's stable
// unreachable-postgres line (exit 1) through failErr; an apply failure
// keeps the files for the next attempt.
//
//	jarvis-jobs db replay
func cmdDBReplay(store *agentjob.Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("db replay", flag.ContinueOnError)
	fs.SetOutput(out)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: jarvis-jobs db replay")
	}
	dir, err := agentjob.SpoolDir()
	if err != nil {
		return err
	}
	pending, _, _, err := spoolStats(dir)
	if err != nil {
		return err
	}
	if pending == 0 {
		fmt.Fprintf(out, "replayed: 0 (spool empty)\n")
		return nil
	}
	pool, err := agentjob.PoolFor(store)
	if err != nil {
		// UnreachableError inside: failErr prints the stable line.
		return err
	}
	applied, err := agentjob.Replay(context.Background(), store, pool)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "replayed: %d\n", applied)
	return nil
}

// cmdDBStatus prints the backend mode and the spool line: how many
// writes are waiting in the spool directory and the age of the oldest
// (card jobs-spool-cmd). It never touches the database — during an
// outage this is exactly the command an operator reaches for.
//
//	jarvis-jobs db status
func cmdDBStatus(store *agentjob.Store, out io.Writer) error {
	mode, source := backendModeWithSource(store)
	fmt.Fprintf(out, "mode: %s (source: %s)\n", mode, source)
	dir, err := agentjob.SpoolDir()
	if err != nil {
		return err
	}
	pending, oldest, bad, err := spoolStats(dir)
	if err != nil {
		return err
	}
	if pending == 0 {
		fmt.Fprintf(out, "spool: empty (%s)\n", dir)
	} else {
		age := "age unknown"
		if !oldest.IsZero() {
			age = "oldest " + time.Since(oldest).Round(time.Second).String()
		}
		fmt.Fprintf(out, "spool: %d write(s) waiting in %s (%s)\n", pending, dir, age)
	}
	if bad > 0 {
		fmt.Fprintf(out, "spool: %d quarantined file(s) (*.bad) — inspect before deleting\n", bad)
	}
	return nil
}

// replaySpool is `next`'s pre-serving step (card jobs-spool-cmd): writes
// spooled during a database outage are applied before the queue serves,
// so a round that finished while Postgres was down lands in the database
// before the next claim. Best-effort by design — in files/dual mode the
// queue serves from files and a replay failure is a stderr note, not a
// refusal to serve; in db/dbonly mode a dead database fails the store
// read itself, loudly, through the unreachable-postgres contract.
func replaySpool(store *agentjob.Store) {
	if store.Mode() == agentjob.ModeFiles {
		return
	}
	dir, err := agentjob.SpoolDir()
	if err != nil {
		return
	}
	pending, _, _, err := spoolStats(dir)
	if err != nil || pending == 0 {
		return
	}
	pool, err := agentjob.PoolFor(store)
	if err != nil {
		fmt.Fprintf(os.Stderr, "jarvis-jobs: spool replay skipped (%d pending): %v\n", pending, err)
		return
	}
	applied, err := agentjob.Replay(context.Background(), store, pool)
	if err != nil {
		fmt.Fprintf(os.Stderr, "jarvis-jobs: spool replay incomplete (%d pending): %v\n", pending, err)
		return
	}
	if applied > 0 {
		fmt.Fprintf(os.Stderr, "jarvis-jobs: replayed %d spooled write(s)\n", applied)
	}
}

// cmdDBMode prints the current backend mode, or sets it.
//
//	jarvis-jobs db mode              # print mode and where it came from
//	jarvis-jobs db mode db           # switch to the database
func cmdDBMode(store *agentjob.Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("db mode", flag.ContinueOnError)
	fs.SetOutput(out)
	if err := fs.Parse(args); err != nil {
		return err
	}

	cur, source := backendModeWithSource(store)

	if fs.NArg() == 0 {
		fmt.Fprintf(out, "mode: %s\n", cur)
		fmt.Fprintf(out, "source: %s\n", source)
		return nil
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: jarvis-jobs db mode [files|dual|db|dbonly]")
	}

	want, ok := validDBMode(fs.Arg(0))
	if !ok {
		return fmt.Errorf("unknown backend mode %q (want: files, dual, db, dbonly)", fs.Arg(0))
	}
	if want == cur {
		fmt.Fprintf(out, "mode: %s (unchanged, source: %s)\n", cur, source)
		return nil
	}
	if err := store.SetMode(want); err != nil {
		return err
	}
	fmt.Fprintf(out, "mode: %s -> %s\n", cur, want)

	// The environment override still wins over the file we just wrote,
	// so say so rather than let the caller think the switch took effect.
	if env := os.Getenv(agentjob.EnvJobsBackend); env != "" {
		if m, ok := validDBMode(env); ok && m != want {
			fmt.Fprintf(out, "note: $%s=%s overrides the file; unset it for %s to take effect\n",
				agentjob.EnvJobsBackend, m, want)
		}
	}
	return nil
}