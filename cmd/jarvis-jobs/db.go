// db.go — the operator's database-side job commands (card jobs-lease-cmds,
// plan-jobs-db).
//
// These are the commands a human runs when the queue needs steering by
// hand: taking ownership of a round that is already in flight during a
// mode switch (db claim-as, and mark-running --worker in yield.go), and
// draining a node that is going away (drain-node). They sit on the same
// lease functions the round path uses — one write path, no second one.
//
// Leases live in the database, so every command here needs the database
// backend (jarvis-jobs db mode dual|db|dbonly). In files mode the store
// answers PoolFor with the mode gate and the command says so rather than
// pretending a lease was stamped.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// cmdDB dispatches the `db` subcommand group.
func cmdDB(store *agentjob.Store, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: jarvis-jobs db claim-as <id> --worker <id>")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "claim-as":
		return cmdDBClaimAs(store, rest)
	default:
		return fmt.Errorf("jarvis-jobs db: unknown subcommand %q (want claim-as)", sub)
	}
}

// requireDBMode refuses the lease commands in files mode with an error
// that says what to do, rather than passing PoolFor's "JARVIS_PG_DSN is
// not set" through to an operator who never asked about DSNs. A lease is
// a database row: there is nothing to stamp in the file store.
func requireDBMode(store *agentjob.Store) error {
	if store.Mode() == agentjob.ModeFiles {
		return fmt.Errorf("leases need the database backend — the store is in files mode; switch it with the db mode command (or set %s) first", agentjob.EnvJobsBackend)
	}
	return nil
}

// claimResult is what db claim-as and mark-running --worker print: the
// lease the operator just stamped, with the job it belongs to.
type claimResult struct {
	ID         string `json:"id"`
	Worker     string `json:"lease_owner"`
	Until      string `json:"lease_until"`
	TTLSeconds int    `json:"lease_seconds"`
	Status     string `json:"status"`
}

// cmdDBClaimAs performs the advisory-lock claim transaction as an
// operator: `jarvis-jobs db claim-as <id> --worker <id>`.
//
// It is Store.ClaimLeaseAs with the operator's worker id — the same
// transaction the loop runs (cluster advisory lock, group cap recount,
// row FOR UPDATE, stamp) — so the claim it produces is a real one, not a
// side channel. The owner is spelled out because the point is to credit
// the worker that will beat the lease, not this CLI process.
//
// It exits non-zero when the job is already claimed by a live lease
// (agentjob.ErrLeaseHeld): that is the answer the operator needs to hear,
// and a script steering the queue must be able to branch on it. It also
// fails on a job that is not claimable at all, and on the group cap.
func cmdDBClaimAs(store *agentjob.Store, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: jarvis-jobs db claim-as <id> --worker <id>")
	}
	id := args[0]
	fs := flag.NewFlagSet("db claim-as", flag.ContinueOnError)
	worker := fs.String("worker", "", "worker id to stamp as the lease owner (required)")
	jsonOut := fs.Bool("json", false, "print the result as JSON")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: jarvis-jobs db claim-as <id> --worker <id>")
	}
	if *worker == "" {
		return fmt.Errorf("db claim-as: --worker is required — the lease must name the worker that will beat it")
	}
	if err := requireDBMode(store); err != nil {
		return err
	}

	job, until, err := store.ClaimLeaseAs(context.Background(), id, *worker)
	if err != nil {
		return err
	}
	res := claimResult{
		ID:         job.ID,
		Worker:     *worker,
		Until:      until.UTC().Format(time.RFC3339),
		TTLSeconds: store.JobLeaseSeconds(),
		Status:     job.Status,
	}
	if *jsonOut {
		return json.NewEncoder(os.Stdout).Encode(res)
	}
	fmt.Printf("claimed %s as %s\n", res.ID, res.Worker)
	fmt.Printf("  lease_owner: %s\n", res.Worker)
	fmt.Printf("  lease_until: %s (%ds lease)\n", res.Until, res.TTLSeconds)
	fmt.Printf("  status:      %s\n", res.Status)
	fmt.Printf("no keeper beats this lease for a foreign worker — the round holding it must\n")
	return nil
}

// cmdDrainNode lists the leases one worker holds and, with --release,
// clears them so the jobs become claimable again:
//
//	jarvis-jobs drain-node --worker <id> [--release] [-json]
//
// Without --worker it lists every worker's leases, which is the question
// an operator asks first when a node misbehaves: who holds what.
//
// --release is the drain: each held job's lease columns go back to NULL
// and the job is claimable at once, instead of waiting out the restart
// grace window and the reaper. The job's status is left alone — a drained
// job is claimable, not silently re-queued — and releasing a lease that
// has already moved on to another owner is reported, not overwritten.
func cmdDrainNode(store *agentjob.Store, args []string) error {
	fs := flag.NewFlagSet("drain-node", flag.ContinueOnError)
	worker := fs.String("worker", "", "only this worker's leases (default: every worker)")
	release := fs.Bool("release", false, "release the listed leases so the jobs become claimable")
	jsonOut := fs.Bool("json", false, "print the result as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: jarvis-jobs drain-node [--worker <id>] [--release] [-json]")
	}
	if err := requireDBMode(store); err != nil {
		return err
	}

	ctx := context.Background()
	leases, err := store.Leases(ctx, *worker)
	if err != nil {
		return err
	}

	if !*release {
		return printLeases(leases, *jsonOut)
	}

	var (
		released []string
		failed   []string
	)
	for _, l := range leases {
		if err := store.ReleaseLeaseAs(ctx, l.ID, l.Owner); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", l.ID, err))
			continue
		}
		released = append(released, l.ID)
	}
	if *jsonOut {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"worker":   *worker,
			"released": released,
			"failed":   failed,
		})
	}
	for _, id := range released {
		fmt.Printf("released %s\n", id)
	}
	if len(failed) > 0 {
		for _, f := range failed {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: %s\n", f)
		}
		return fmt.Errorf("%d of %d leases not released", len(failed), len(leases))
	}
	if len(released) == 0 {
		fmt.Println("no leases to release")
	}
	return nil
}

// printLeases writes the lease list as a table, or as JSON with -json.
func printLeases(leases []agentjob.LeaseInfo, jsonOut bool) error {
	if jsonOut {
		return json.NewEncoder(os.Stdout).Encode(leases)
	}
	if len(leases) == 0 {
		fmt.Println("no leases held")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tSTATUS\tLEASE_OWNER\tLEASE_UNTIL\tLIVE")
	for _, l := range leases {
		until := "-"
		if !l.Until.IsZero() {
			until = l.Until.UTC().Format(time.RFC3339)
		}
		live := "no"
		if l.Live {
			live = "yes"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", l.ID, l.Status, l.Owner, until, live)
	}
	return w.Flush()
}