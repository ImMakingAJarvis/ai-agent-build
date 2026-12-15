package jobdb

import (
	"context"
	"fmt"
)

// AddOutbox inserts one doorbell row: "pool <routing_key> has runnable
// work, job <jobID> is behind it". The schema's AFTER INSERT trigger fires
// pg_notify('job_outbox', id) in the same transaction, so a committed row
// is a delivered wake and a rolled-back one is silence.
//
// Which rules insert which rows (ready transitions, cleared not_before,
// unblocked dependents, freed group slots) is the store's business — this
// package is row level. Routing keys are "<pool>.<affinity>".
func AddOutbox(ctx context.Context, q Querier, jobID, routingKey, reason string) error {
	if jobID == "" || routingKey == "" {
		return fmt.Errorf("jobdb: AddOutbox: job_id and routing_key are required")
	}
	_, err := q.Exec(ctx, `
		INSERT INTO job_outbox (job_id, routing_key, reason)
		VALUES ($1, $2, $3)`,
		jobID, routingKey, reason)
	if err != nil {
		return fmt.Errorf("jobdb: outbox row for job %s: %w", jobID, err)
	}
	return nil
}
