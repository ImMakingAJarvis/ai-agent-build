package main

// purge (card pgq-21) — remove a job's row, its job_files rows, its mirror
// folder and its unpublished outbox messages, leaving one `purged` event in
// the ledger: job_events carries no FK to jobs, so the history outlives the
// job (migration 0001: "no FK: the ledger outlives a purge").
//
// The guard: only jobs tagged e2e may be purged without -force. The e2e
// gates create throwaway stand-in jobs (tagged e2e) and used to rm -rf their
// folders; going through purge keeps the ledger honest about what vanished
// and makes an accidental purge of a real job impossible.

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/infra"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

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
	if !*force {
		tagged := false
		for _, t := range j.Tags {
			if t == "e2e" {
				tagged = true
				break
			}
		}
		if !tagged {
			return fmt.Errorf("purge %s: refused — job is not tagged e2e (use -force to purge anyway)", id)
		}
	}

	mode := store.Mode()
	if mode == agentjob.ModeFiles {
		// No database, no ledger: the folder is the whole job.
		if err := os.RemoveAll(store.JobDir(id)); err != nil {
			return fmt.Errorf("purge %s: remove folder: %w", id, err)
		}
		fmt.Fprintf(w, "purged %s (files mode: folder removed; no ledger rows)\n", id)
		return nil
	}

	dsn, err := infra.PostgresDSN()
	if err != nil {
		return fmt.Errorf("purge %s: postgres endpoint: %w", id, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := jobdb.Open(ctx, dsn)
	if err != nil {
		return fmt.Errorf("purge %s: connect: %w", id, err)
	}
	defer pool.Close()
	if err := jobdb.Require(ctx, pool, 1); err != nil {
		return fmt.Errorf("purge %s: %w", id, err)
	}

	detail, _ := json.Marshal(map[string]string{"mode": mode, "force": fmt.Sprint(*force)})
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("purge %s: begin: %w", id, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit
	if err := jobdb.AppendEvent(ctx, tx, jobdb.EventRow{
		JobID:      id,
		Event:      "purged",
		FromStatus: j.Status,
		ToStatus:   "",
		Actor:      agentjob.Actor(),
		Detail:     detail,
	}); err != nil {
		return fmt.Errorf("purge %s: ledger event: %w", id, err)
	}
	for _, q := range []struct{ sql, what string }{
		{"DELETE FROM job_files WHERE job_id = $1", "job_files"},
		{"DELETE FROM job_outbox WHERE job_id = $1", "job_outbox"},
		{"DELETE FROM jobs WHERE id = $1", "job row"},
	} {
		if _, err := tx.Exec(ctx, q.sql, id); err != nil {
			return fmt.Errorf("purge %s: delete %s: %w", id, q.what, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("purge %s: commit: %w", id, err)
	}

	// The mirror folder (dual/db modes keep files in sync): drop it too when
	// it is still there, so a later files-mode read cannot resurrect the job.
	if err := os.RemoveAll(store.JobDir(id)); err != nil {
		return fmt.Errorf("purge %s: remove mirror folder: %w", id, err)
	}
	fmt.Fprintf(w, "purged %s (row, files and folder removed; the ledger keeps the history)\n", id)
	return nil
}