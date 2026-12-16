package dashboard

// Round notes and the transcript sidecar link on the job page
// (plan-jobs-db-part2, cards runner-job-notes / runner-transcript-ref).
//
// The notes are the round's stored job-notes.md — the file the runner puts
// under the job when the round finishes (internal/runner.SaveRoundNotes),
// or the capped result-text fallback the runner stored when the round
// wrote no notes. The view renders what is stored, as-is: a note longer
// than the runner's cap (which should not happen) goes into a collapsible
// block instead of being truncated a second time here.
//
// The transcript link is built from jobs.transcript_ref (migration 0002),
// the path of the round's zstd sidecar. Only the path is shown — the
// dashboard never reads or serves transcript contents — and a NULL column
// (or no Postgres backend at all) renders nothing.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	jobrunner "github.com/ImMakingAJarvis/ai-agent-build/internal/runner"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// transcriptLooker resolves jobs.transcript_ref for one job. The pg
// implementation lives below; the tests install a stub. A nil looker on
// the Server means "no Postgres backend configured" and the page renders
// no transcript link.
type transcriptLooker interface {
	TranscriptRef(ctx context.Context, jobID string) (string, error)
}

// pgTranscripts reads the nullable jobs.transcript_ref column.
type pgTranscripts struct{ pool *pgxpool.Pool }

// TranscriptRef returns the stored path, or "" when the column is NULL or
// the job has no row (the file store is the source of truth for jobs; the
// pg mirror may simply not hold this id). A query failure is an error: the
// caller renders no link rather than failing the page.
func (p pgTranscripts) TranscriptRef(ctx context.Context, jobID string) (string, error) {
	var ref *string
	err := p.pool.QueryRow(ctx,
		`SELECT transcript_ref FROM jobs WHERE id = $1`, jobID).Scan(&ref)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("job page: transcript_ref lookup: %w", err)
	}
	if ref == nil {
		return "", nil
	}
	return *ref, nil
}

// openTranscriptLooker builds the looker from JARVIS_PG_DSN: the pool is
// opened when the variable names a DSN, and nil (transcript links off)
// when it does not or when the database is unreachable — a dead Postgres
// must never keep the dashboard from starting.
func openTranscriptLooker() transcriptLooker {
	dsn := os.Getenv("JARVIS_PG_DSN")
	if dsn == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := jobdb.Open(ctx, dsn)
	if err != nil {
		log.Printf("dashboard: JARVIS_PG_DSN set but the job database is unreachable — transcript links off: %v", err)
		return nil
	}
	return pgTranscripts{pool: pool}
}

// noteLoad is the job page's notes payload: the text to render, whether
// it is long enough to need the collapsible block, its line count (for
// the summary label), and whether it is the result-text fallback rather
// than a note the round wrote.
type noteLoad struct {
	Text     string
	Long     bool
	Lines    int
	Fallback bool
}

// loadJobNotes reads the round's stored job-notes.md from the job's files
// and falls back to the job record's result text when the round stored no
// notes (jobs from before the runner-job-notes card, or a failed store
// write). The fallback is capped at the runner's ResultFallbackMaxLines
// with the runner's marker — the same cap the write path uses — and the
// text is the already-scrubbed summary, so a secret pasted into a result
// never reaches the page.
func loadJobNotes(st *agentjob.Store, id, summary string) noteLoad {
	if data, err := st.ReadFile(id, jobrunner.JobNotesFileName); err == nil {
		if text := strings.TrimRight(string(data), "\n"); strings.TrimSpace(text) != "" {
			return note(text, false)
		}
	}
	text := strings.TrimRight(summary, "\n")
	if strings.TrimSpace(text) == "" {
		return noteLoad{}
	}
	capped, _ := jobrunner.TruncateLines(text, jobrunner.ResultFallbackMaxLines)
	return note(capped, true)
}

// note marks one rendered text: long (more than the runner's 40-line cap)
// notes render inside a collapsible block, verbatim.
func note(text string, fallback bool) noteLoad {
	lines := strings.Split(text, "\n")
	return noteLoad{
		Text:     text,
		Long:     len(lines) > jobrunner.JobNotesMaxLines,
		Lines:    len(lines),
		Fallback: fallback,
	}
}
