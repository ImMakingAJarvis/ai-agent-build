// nodes.go — `jarvis-jobs nodes` (card jobs-lanes-and-next-wait).
//
// The workers table is the fleet's roll call: one row per worker process
// (worker_id '<node>/<lane-or-pool>/<n>'), the node it runs on, the pool
// it serves and the last time it checked in. `nodes` prints that table so
// an operator can see which machines are alive and which have gone quiet
// without reaching for psql.
//
// It reads the database directly through the store's pool, the same way
// `db replay` does: the workers table belongs to the job database, and in
// files mode there is no pool to read. A missing table or an unreachable
// database is reported as such rather than as an empty fleet.

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// workerRow is one line of the workers table as `nodes` prints it.
type workerRow struct {
	workerID string
	node     string
	pool     string
	lastSeen time.Time
	jobID    string
}

const nodesQueryTimeout = 5 * time.Second

// cmdNodes prints the worker fleet, newest check-in last. With no rows it
// says so rather than printing a bare header.
func cmdNodes(store *agentjob.Store, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("nodes", flag.ContinueOnError)
	fs.SetOutput(out)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: jarvis-jobs nodes")
	}
	rows, err := listWorkers(context.Background(), store)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		fmt.Fprintf(out, "no workers registered\n")
		return nil
	}
	fmt.Fprintf(out, "%-32s %-16s %-8s %-25s %s\n", "WORKER", "NODE", "POOL", "LAST SEEN", "JOB")
	for _, w := range rows {
		fmt.Fprintf(out, "%-32s %-16s %-8s %-25s %s\n",
			w.workerID, w.node, w.pool, w.lastSeen.Local().Format(time.RFC3339), w.jobID)
	}
	return nil
}

// listWorkers reads the workers table, oldest check-in first. The store
// supplies the pool; an unreachable database comes back as an
// agentjob.UnreachableError, which failErr prints as the stable line.
func listWorkers(ctx context.Context, store *agentjob.Store) ([]workerRow, error) {
	pool, err := agentjob.PoolFor(store)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, nodesQueryTimeout)
	defer cancel()
	rows, err := pool.Query(ctx, `
		SELECT worker_id, node, pool, last_seen, job_id
		  FROM workers
 	 ORDER BY last_seen, worker_id`)
	if err != nil {
		return nil, fmt.Errorf("read workers: %w", err)
	}
	defer rows.Close()
	var out []workerRow
	for rows.Next() {
		var w workerRow
		if err := rows.Scan(&w.workerID, &w.node, &w.pool, &w.lastSeen, &w.jobID); err != nil {
			return nil, fmt.Errorf("read workers: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}