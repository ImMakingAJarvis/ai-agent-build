package jobdb

import (
	"context"
	"encoding/json"
	"fmt"
)

// EventRow is one line of the ledger: what happened to a job, who says it
// happened, and the specifics. The table is append-only (a trigger rejects
// UPDATE/DELETE), so there is no upsert here — only AppendEvent.
type EventRow struct {
	JobID      string
	Event      string // the kind: ingested, claimed, started, finished, ...
	FromStatus string // "" for a job with no previous status (ingest)
	ToStatus   string // the status after the event, "" when none
	Actor      string // agentjob.Actor(): the worker id or "<bin>:<user>@<host>"
	Detail     []byte // jsonb; nil or empty is stored as {}
}

// AppendEvent adds one event to the ledger, inside the caller's transaction
// with the job write it belongs to. detail is raw JSON; an empty or invalid
// payload is stored as {} rather than failing the write — the event's kind
// is the record, the detail is a bonus.
func AppendEvent(ctx context.Context, q Querier, row EventRow) error {
	if row.JobID == "" || row.Event == "" {
		return fmt.Errorf("jobdb: AppendEvent: job_id and event are required")
	}
	detail := row.Detail
	if len(detail) == 0 || !json.Valid(detail) {
		detail = []byte("{}")
	}
	_, err := q.Exec(ctx, `
		INSERT INTO job_events (job_id, event, from_status, to_status, actor, detail)
		VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), $5, $6)`,
		row.JobID, row.Event, row.FromStatus, row.ToStatus, row.Actor, detail)
	if err != nil {
		return fmt.Errorf("jobdb: append event %s for job %s: %w", row.Event, row.JobID, err)
	}
	return nil
}
