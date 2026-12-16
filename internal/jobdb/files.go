package jobdb

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// PutFile stores one coordination file (continuation.md, continuation.json,
// results.json, wake.json) for a job, replacing any previous body. The file
// store's WriteFile is atomic by temp+rename; this is the database's copy
// of the same bytes (card pgq-8 named these the files the store swaps when
// it moves to a database).
func PutFile(ctx context.Context, q Querier, jobID, name string, body []byte) error {
	if jobID == "" || name == "" {
		return errors.New("jobdb: PutFile: job_id and name are required")
	}
	_, err := q.Exec(ctx, `
		INSERT INTO job_files (job_id, name, body)
		VALUES ($1, $2, $3)
		ON CONFLICT (job_id, name) DO UPDATE
		SET body = EXCLUDED.body, updated_at = now()`,
		jobID, name, body)
	if err != nil {
		return fmt.Errorf("jobdb: put file %s of job %s: %w", name, jobID, err)
	}
	return nil
}

// GetFile returns one coordination file's body. A missing file answers
// (nil, nil) — the same answer the file store's ReadFile gives through
// os.ErrNotExist at the call site, without making every caller map the
// sentinel. (Reads from the database are the read-path cards; this exists
// so a dual-mode writer can verify what it wrote.)
func GetFile(ctx context.Context, q Querier, jobID, name string) ([]byte, error) {
	var body []byte
	err := q.QueryRow(ctx,
		`SELECT body FROM job_files WHERE job_id = $1 AND name = $2`,
		jobID, name).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("jobdb: get file %s of job %s: %w", name, jobID, err)
	}
	return body, nil
}

// FileRow is one coordination file of a job, as ListFiles returns it.
type FileRow struct {
	Name string
	Body []byte
}

// ListFiles returns every coordination file of a job, ordered by name. The
// db-mode mirror (card pgq-13) writes them back to the store's files after
// a committed transaction; a job with none answers an empty slice.
func ListFiles(ctx context.Context, q Querier, jobID string) ([]FileRow, error) {
	rows, err := q.Query(ctx,
		`SELECT name, body FROM job_files WHERE job_id = $1 ORDER BY name`, jobID)
	if err != nil {
		return nil, fmt.Errorf("jobdb: list files of job %s: %w", jobID, err)
	}
	defer rows.Close()
	var out []FileRow
	for rows.Next() {
		var f FileRow
		if err := rows.Scan(&f.Name, &f.Body); err != nil {
			return nil, fmt.Errorf("jobdb: list files of job %s: %w", jobID, err)
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("jobdb: list files of job %s: %w", jobID, err)
	}
	return out, nil
}
