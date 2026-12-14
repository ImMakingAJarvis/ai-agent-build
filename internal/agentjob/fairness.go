// Fair scheduling (mu-8, docs/multi-user.md §5): inside a class band the
// owner whose most recent STARTED job is oldest goes first (owner
// round-robin), then the job's effective priority — Spec.Priority plus
// the owner's per-user bump (users.Effective − users.NeutralPriority, so
// a member at the default changes nothing and the owner at 100 gets
// +50) — desc, then age. Bumps never cross the band: the class rank is
// decided before any of this.
//
// The round-robin state is derived, not stored: last_started per owner is
// the max of State.StartedAt (RFC3339) over ALL of the owner's jobs, any
// class or status, so it survives restarts and needs no migration. The
// facts are recomputed per List() call (two tiny JSON files); a load
// failure falls back to an empty user list and no overrides — a uniform
// bump of 0 for everyone, which is the pre-mu-8 order, never an error.

package agentjob

import (
	"os"
	"path/filepath"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// fairnessFacts is the per-List() snapshot the fair order needs.
type fairnessFacts struct {
	// lastStarted is the owner → most recent StartedAt over ALL of the
	// owner's jobs, any class or status. An owner who never started a job
	// is absent: the zero time, which sorts before every real one.
	lastStarted map[string]time.Time
	// bump is the owner → effective-priority bump for the owners present
	// in the list (users.Effective − users.NeutralPriority).
	bump map[string]int
}

// fairnessFactsFor computes the fair-order facts for jobs. A users or
// settings load failure never propagates: the facts fall back to no
// overrides (users file corrupt → empty user list → every owner unknown
// → bump 0), so List keeps working in the old order.
func fairnessFactsFor(jobs []Job) fairnessFacts {
	f := fairnessFacts{
		lastStarted: make(map[string]time.Time, len(jobs)),
		bump:        make(map[string]int, len(jobs)),
	}
	us, uerr := users.Load(usersFilePath())
	if uerr != nil {
		us = nil
	}
	st, serr := settings.Load(settingsFilePath())
	if serr != nil {
		st = settings.Settings{} // Users nil: role defaults only
	}
	for _, j := range jobs {
		owner := users.Resolve(j.Owner)
		if j.State.StartedAt != "" {
			if t, err := time.Parse(time.RFC3339, j.State.StartedAt); err == nil {
				if cur, seen := f.lastStarted[owner]; !seen || t.After(cur) {
					f.lastStarted[owner] = t
				}
			}
		}
		if _, done := f.bump[owner]; !done {
			pri, _ := users.Effective(owner, us, st.Users)
			f.bump[owner] = pri - users.NeutralPriority
		}
	}
	return f
}

// usersFilePath is the users store the bump lookup reads:
// $JARVIS_USERS_FILE, else <data dir>/users.json. DataDir honors
// JARVIS_DATA_DIR and, inside a test binary, a private temp dir.
func usersFilePath() string {
	if p := os.Getenv("JARVIS_USERS_FILE"); p != "" {
		return p
	}
	return filepath.Join(DataDir(), "users.json")
}

// settingsFilePath is the settings document the per-user overrides live
// in (mu-8): $SETTINGS_FILE, else <data dir>/settings.json.
func settingsFilePath() string {
	if p := os.Getenv("SETTINGS_FILE"); p != "" {
		return p
	}
	return filepath.Join(DataDir(), "settings.json")
}
