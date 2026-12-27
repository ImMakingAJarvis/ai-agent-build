// pool.go — the lazy pgxpool for the job store's database write path.
//
// The pool is created on the first write that needs it, never at package
// init and never at Store open, so files mode works with no database
// present. The pool is cached on the Store; subsequent writes reuse it.
// On first use the schema is checked via jobdb.Require; a schema that is
// too old refuses the write (the error is swallowed in files/dual mode
// and logged to jobdb-errors.log).
package agentjob

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
)

// minSchemaVersion is the minimum schema version the dual-write path
// needs. Bump when a migration adds a table or column this code uses.
const minSchemaVersion = 1

// poolState holds the lazily-created pool and a one-time init guard.
type poolState struct {
	mu     sync.Mutex
	pool   *pgxpool.Pool
	inited bool
	err    error // sticky: once the pool fails to open, it stays failed
}

// PoolFor returns the store's pgxpool, creating it on first call. The
// pool is opened from $JARVIS_PG_DSN (or the infra-resolved DSN). On
// first use the schema is checked via jobdb.Require; a schema that is
// behind returns an error and the pool is not cached.
//
// Files mode never calls this, so a store with no database works fine.
func PoolFor(s *Store) (*pgxpool.Pool, error) {
	if s.ps == nil {
		return nil, fmt.Errorf("agentjob: pool state not initialised")
	}
	s.ps.mu.Lock()
	defer s.ps.mu.Unlock()

	if s.ps.pool != nil {
		return s.ps.pool, nil
	}
	if s.ps.inited && !classify(s.ps.err) {
		// A hard failure (no DSN, bad DSN, schema behind) stays sticky:
		// re-dialling would fail the same way forever. A connection
		// failure is NOT sticky — the settle-write retry loop (and
		// `jarvis-jobs db replay`) re-dials on every attempt, because the
		// database may come back inside the retry window.
		return nil, s.ps.err
	}
	s.ps.inited = true

	dsn := os.Getenv("JARVIS_PG_DSN")
	if dsn == "" {
		s.ps.err = fmt.Errorf("agentjob: JARVIS_PG_DSN is not set")
		return nil, s.ps.err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := jobdb.Open(ctx, dsn)
	if err != nil {
		s.ps.err = fmt.Errorf("agentjob: open pool: %w", err)
		return nil, s.ps.err
	}

	// Check the schema is at least minSchemaVersion.
	if err := jobdb.Require(ctx, pool, minSchemaVersion); err != nil {
		pool.Close()
		s.ps.err = fmt.Errorf("agentjob: schema check: %w", err)
		return nil, s.ps.err
	}

	s.ps.pool = pool
	return pool, nil
}

// AffinityFor returns the routing affinity string for a job, formatted
// as "<pool>.<affinity>". The pool is the job's pool column (default
// "default"); the affinity is derived from the job's tags and driver.
func AffinityFor(job Job) string {
	pool := "default"
	affinity := "box" // default: runs on this box

	// A job tagged photo needs the swap window — it runs in the brain's
	// photo window, which is a different affinity.
	if job.HasTag(TagPhoto) {
		affinity = "photo"
	}

	// An igpu-direct job runs on the iGPU helper.
	if job.HasTag(TagIGPUDirect) {
		affinity = "igpu"
	}

	// A review job runs on the reviewer's driver.
	if job.HasTag(TagReview) || job.HasTag(TagReviewFix) {
		affinity = "review"
	}

	return pool + "." + affinity
}