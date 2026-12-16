package main

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// The jobs.transcript_ref wiring (plan runner-transcript-ref): the runner
// compresses each round's raw event stream to a .zst sidecar and hands the
// path to Runner.SetTranscriptRef; here that lands in the jobs.transcript_ref
// column through jobdb — but only when the pg backend is on (jobsBackend()).
// On the files backend (today's default) the setter is nil and the sidecar
// path is simply not stored; the pgq-9 mirror owns the dual-write when it
// lands and can replace this seam.
//
// The pool opens lazily, once per process, as the schema owner — the same
// DSN the `db` subcommands use. A failed open or write is logged and
// jobs.transcript_ref stays NULL: a transcript is never worth failing a
// round over.
var (
	trefOnce    sync.Once
	trefPool    *pgxpool.Pool
	trefPoolErr error
)

// transcriptRefSetter returns the Runner.SetTranscriptRef value for the
// current backend: nil unless the pg backend is on.
func transcriptRefSetter() func(jobID, ref string) {
	if jobsBackend() != "pg" {
		return nil
	}
	return setTranscriptRefPG
}

func setTranscriptRefPG(jobID, ref string) {
	trefOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		trefPool, trefPoolErr = openOwner(ctx)
	})
	if trefPoolErr != nil {
		log.Printf("jarvis-jobs: transcript_ref: open pool: %v", trefPoolErr)
		return
	}
	if trefPool == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := jobdb.SetTranscriptRef(ctx, trefPool, jobID, ref); err != nil {
		log.Printf("jarvis-jobs: transcript_ref %s: %v", jobID, err)
	}
}