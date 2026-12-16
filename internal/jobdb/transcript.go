package jobdb

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SetTranscriptRef writes the path of a round's compressed transcript
// sidecar (<job>-<round>.jsonl.zst, see internal/runner) into
// jobs.transcript_ref — the nullable column migration 0002 added.
//
// It is a plain UPDATE of one column (plus updated_at); the version column
// belongs to the document writers (pgq-7+) and is not touched here. An
// empty ref clears the column (NULL). A missing job row is an error, so the
// caller can log it — but a failed write never fails the round: the column
// stays NULL and the sidecar file remains on disk.
func SetTranscriptRef(ctx context.Context, pool *pgxpool.Pool, jobID, ref string) error {
	if jobID == "" {
		return fmt.Errorf("jobdb: set transcript_ref: empty job id")
	}
	var value any
	if ref != "" {
		value = ref
	}
	tag, err := pool.Exec(ctx,
		`UPDATE jobs SET transcript_ref = $2, updated_at = now() WHERE id = $1`,
		jobID, value)
	if err != nil {
		return fmt.Errorf("jobdb: set transcript_ref: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("jobdb: set transcript_ref: job %q not found", jobID)
	}
	return nil
}