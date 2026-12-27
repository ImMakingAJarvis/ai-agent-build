package main

// purge (card pgq-21, card jobs-purge-cmd) — remove a job for good: its
// `jobs` row, its `job_files` rows, its `job_runs` rows and its unpublished
// `job_outbox` rows, after appending one `purged` tombstone to `job_events`
// (no FK: the ledger outlives the job, so the history still shows the job
// existed and what took it).
//
// The guard: only jobs tagged e2e may be purged without -force. The e2e
// gates create throwaway stand-in jobs (tagged e2e) and used to rm -rf their
// folders; going through purge keeps the ledger honest about what vanished
// and makes an accidental purge of a real job impossible (exit 1, nothing
// touched).
//
// The folder is handled by the store's backend mode:
//
//	files    the folder is the whole job — no database, no ledger rows.
//	         The folder is ARCHIVED, not deleted: renamed to
//	         jobs/<id>.purged and chmod 0444, so a mistaken purge is
//	         recoverable (chmod 755 it back).
//	dbonly   Postgres is the truth and the files stop; a folder still on
//	         disk is archived the same way, never deleted.
//	dual/db  the folder is only the file mirror of the row, so it goes
//	         with the row.
//
// Everything removed is printed with its id and count.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/infra"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// tagE2E marks a throwaway job — an e2e gate's stand-in, or a test's fixture.
// It is the only tag that lets purge run without -force.
const tagE2E = "e2e"

// purgeRefused is a refusal that ends the process with exit code 1 (not the
// generic 2 of die): the caller asked purge to take a job it may not take,
// and the message says exactly why and what would have allowed it.
type purgeRefused struct{ msg string }

func (e *purgeRefused) Error() string { return e.msg }

// purgeCounts is what one purge removed.
type purgeCounts struct {
	Job     int    // rows deleted from jobs
	Files   int    // rows deleted from job_files
	Runs    int    // rows deleted from job_runs
	Outbox  int    // pending rows deleted from job_outbox
	Event   int    // tombstones appended to job_events
	Folder  string // the folder's new path when it was archived, "" otherwise
	Deleted bool   // true when the folder was removed outright
	HasDB   bool   // true when database rows were in play
}

func cmdPurge(store *agentjob.Store, args []string, w io.Writer) error {
	fs := flag.NewFlagSet("purge", flag.ContinueOnError)
	force := fs.Bool("force", false, "purge any job, not only e2e-tagged ones")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("purge [-force] <id>")
	}
	id := fs.Arg(0)

	j, err := store.Get(id)
	if err != nil {
		return fmt.Errorf("purge %s: %w", id, err)
	}
	if !*force && !j.HasTag(tagE2E) {
		return &purgeRefused{msg: "purge refused: job is not tagged e2e (use -force)"}
	}

	mode := store.Mode()
	var c purgeCounts
	if mode != agentjob.ModeFiles {
		n, err := purgeRows(id, j.Status, string(mode), *force)
		if err != nil {
			return fmt.Errorf("purge %s: %w", id, err)
		}
		c, c.HasDB = n, true
	}

	// The folder. Archived (recoverable) in files and dbonly modes, removed
	// outright in dual/db where it is only the row's mirror.
	if dir := store.JobDir(id); dirExists(dir) {
		if mode == agentjob.ModeFiles || mode == agentjob.ModeDBOnly {
			target := filepath.Join(filepath.Dir(dir), id+".purged")
			// 0755 first: a folder left read-only by an earlier purge
			// cannot be renamed out of the way.
			if err := os.Chmod(dir, 0o755); err != nil {
				return fmt.Errorf("purge %s: chmod folder: %w", id, err)
			}
			if err := os.Rename(dir, target); err != nil {
				return fmt.Errorf("purge %s: archive folder: %w", id, err)
			}
			if err := os.Chmod(target, 0o444); err != nil {
				return fmt.Errorf("purge %s: seal folder: %w", id, err)
			}
			c.Folder = target
		} else if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("purge %s: remove folder: %w", id, err)
		} else {
			c.Deleted = true
		}
	}

	printPurge(id, string(mode), c, w)
	return nil
}

// purgeRows deletes one job's rows in a single transaction and appends its
// tombstone. job_outbox only loses UNPUBLISHED rows: a message jobsd already
// took off the outbox is in flight on the bus and is not this table's to
// delete.
func purgeRows(id, status, mode string, force bool) (purgeCounts, error) {
	var c purgeCounts
	dsn, err := infra.PostgresDSN()
	if err != nil {
		return c, fmt.Errorf("postgres endpoint: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := jobdb.Open(ctx, dsn)
	if err != nil {
		return c, fmt.Errorf("connect: %w", err)
	}
	defer pool.Close()
	if err := jobdb.Require(ctx, pool, 1); err != nil {
		return c, err
	}

	detail, _ := json.Marshal(map[string]any{
		"mode":        mode,
		"force":       force,
		"from_status": status,
	})
	tx, err := pool.Begin(ctx)
	if err != nil {
		return c, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	deletes := []struct {
		what string
		sql  string
		n    *int
	}{
		{"job_files", "DELETE FROM job_files WHERE job_id = $1", &c.Files},
		{"job_runs", "DELETE FROM job_runs WHERE job_id = $1", &c.Runs},
		{"pending job_outbox", "DELETE FROM job_outbox WHERE job_id = $1 AND published_at IS NULL", &c.Outbox},
		{"jobs", "DELETE FROM jobs WHERE id = $1", &c.Job},
	}
	for _, d := range deletes {
		tag, err := tx.Exec(ctx, d.sql, id)
		if err != nil {
			return c, fmt.Errorf("delete %s: %w", d.what, err)
		}
		*d.n += int(tag.RowsAffected())
	}

	// The tombstone: the ledger keeps saying the job existed after its rows
	// are gone (job_events is append-only and has no FK to jobs).
	if err := jobdb.AppendEvent(ctx, tx, jobdb.EventRow{
		JobID:      id,
		Event:      "purged",
		FromStatus: status,
		ToStatus:   "",
		Actor:      agentjob.Actor(),
		Detail:     detail,
	}); err != nil {
		return c, fmt.Errorf("ledger event: %w", err)
	}
	c.Event = 1

	if err := tx.Commit(ctx); err != nil {
		return c, fmt.Errorf("commit: %w", err)
	}
	return c, nil
}

// printPurge reports the ids and the counts of everything removed.
func printPurge(id, mode string, c purgeCounts, w io.Writer) {
	fmt.Fprintf(w, "purged %s (mode %s)\n", id, mode)
	if c.HasDB {
		fmt.Fprintf(w, "  jobs:          %d row (id %s)\n", c.Job, id)
		fmt.Fprintf(w, "  job_files:     %d rows\n", c.Files)
		fmt.Fprintf(w, "  job_runs:      %d rows\n", c.Runs)
		fmt.Fprintf(w, "  job_outbox:    %d pending rows\n", c.Outbox)
		fmt.Fprintf(w, "  job_events:    %d tombstone (event purged, job %s)\n", c.Event, id)
	} else {
		fmt.Fprintf(w, "  jobs:          no database in files mode — the folder was the job\n")
	}
	switch {
	case c.Folder != "":
		fmt.Fprintf(w, "  folder:        archived as %s (0444; chmod 755 to restore)\n", c.Folder)
	case c.Deleted:
		fmt.Fprintf(w, "  folder:        removed (mirror of the deleted row)\n")
	default:
		fmt.Fprintf(w, "  folder:        none on disk\n")
	}
}

func dirExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// purgeRefusedCode is the exit code a refusal ends the process with.
const purgeRefusedCode = 1
