// db_spool.go — the spool and lane subcommands of `jarvis-jobs db`
// (card jobs-spool-cmd; see internal/agentjob/spool.go for the policy).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// cmdDBDefaultAffinity prints the affinity key a lane maps to: the second
// half of the doorbell routing key "<pool>.<affinity>". It reads the lane
// table in lanes.go and nothing else.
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
// mtime. A missing directory is "nothing spooled".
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

// printSpool is the spool part of `db status`. It never touches the
// database: during an outage it is what an operator needs to see.
func printSpool(out io.Writer) error {
	dir, err := agentjob.SpoolDir()
	if err != nil {
		return err
	}
	pending, oldest, bad, err := spoolStats(dir)
	if err != nil {
		return err
	}
	if pending == 0 {
		fmt.Fprintf(out, "spool       empty (%s)\n", dir)
	} else {
		age := "age unknown"
		if !oldest.IsZero() {
			age = "oldest " + time.Since(oldest).Round(time.Second).String()
		}
		fmt.Fprintf(out, "spool       %d write(s) waiting in %s (%s)\n", pending, dir, age)
	}
	if bad > 0 {
		fmt.Fprintf(out, "spool       %d quarantined file(s) (*.bad) — inspect before deleting\n", bad)
	}
	return nil
}

// cmdDBReplay applies the spool directory's pending writes, oldest first.
//
//	jarvis-jobs db replay
func cmdDBReplay(store *agentjob.Store, args []string, out io.Writer) error {
	if len(args) != 0 {
		return fmt.Errorf("usage: jarvis-jobs db replay")
	}
	applied, err := agentjob.Replay(context.Background(), store)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "replayed: %d\n", applied)
	return nil
}

// replaySpool is `next`'s pre-serving step: writes spooled during a
// database outage are applied before the queue serves. Best effort: a
// failure is a stderr note, and the files stay for the next attempt.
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
	applied, err := agentjob.Replay(context.Background(), store)
	if err != nil {
		fmt.Fprintf(os.Stderr, "jarvis-jobs: spool replay incomplete (%d pending): %v\n", pending, err)
		return
	}
	if applied > 0 {
		fmt.Fprintf(os.Stderr, "jarvis-jobs: replayed %d spooled write(s)\n", applied)
	}
}
