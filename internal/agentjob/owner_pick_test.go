package agentjob

// Owner first, then epic (mu-8 × plan pq-2, PR #445): the picker takes
// turns between owners before it takes turns between epics, so a user
// with many live epics does not get a bigger share than a user with one.

import (
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// writeOwnersServed stamps settings/owners_served.json directly (claims in
// one second would tie at RFC3339 resolution).
func writeOwnersServed(t *testing.T, s *Store, served map[string]time.Time) {
	t.Helper()
	raw := map[string]string{}
	for o, ts := range served {
		raw[o] = ts.UTC().Format(time.RFC3339)
	}
	if err := s.writeSettings(s.ownersServedPath(), raw); err != nil {
		t.Fatal(err)
	}
}

func pickID(t *testing.T, s *Store) string {
	t.Helper()
	j, err := s.Next()
	if err != nil {
		t.Fatal(err)
	}
	if j == nil {
		return ""
	}
	return j.ID
}

// TestOwnerTurnBeatsEpicCount: the owner has three never-served epics,
// partner one. Epic round-robin alone would serve the owner's a-1 (List
// order); owner first serves partner, whose turn is older.
func TestOwnerTurnBeatsEpicCount(t *testing.T) {
	s, _, _ := fairEnv(t)
	now := time.Now().UTC()
	fairJob(t, s, "a-1", users.DefaultOwner, "", 50, now.Add(-4*time.Hour))
	fairJob(t, s, "b-1", users.DefaultOwner, "", 50, now.Add(-3*time.Hour))
	fairJob(t, s, "c-1", users.DefaultOwner, "", 50, now.Add(-2*time.Hour))
	fairJob(t, s, "p-1", "partner", "", 50, now.Add(-time.Hour))
	writeOwnersServed(t, s, map[string]time.Time{users.DefaultOwner: now.Add(-time.Minute), "partner": now.Add(-time.Hour)})
	if got := pickID(t, s); got != "p-1" {
		t.Fatalf("owner turn: want p-1, got %q", got)
	}
	// Partner just served: the owner's turn, and inside the owner's work the
	// epic round-robin still holds — a was served most recently, b least.
	writeOwnersServed(t, s, map[string]time.Time{users.DefaultOwner: now.Add(-time.Hour), "partner": now})
	writeServed(t, s, map[string]time.Time{"a": now, "b": now.Add(-2 * time.Hour), "c": now.Add(-time.Hour)})
	if got := pickID(t, s); got != "b-1" {
		t.Fatalf("epic round-robin inside owner: want b-1, got %q", got)
	}
}

// TestOwnerTurnUsesLastStart: with no claim clock, mu-8's derived clock
// (most recent started job) decides whose turn it is.
func TestOwnerTurnUsesLastStart(t *testing.T) {
	s, _, _ := fairEnv(t)
	now := time.Now().UTC()
	fairStarted(t, s, "n-old", users.DefaultOwner, now.Add(-time.Minute))
	fairStarted(t, s, "p-old", "partner", now.Add(-time.Hour))
	fairJob(t, s, "n-1", users.DefaultOwner, "", 90, now.Add(-2*time.Hour))
	fairJob(t, s, "p-1", "partner", "", 10, now.Add(-time.Hour))
	if got := pickID(t, s); got != "p-1" {
		t.Fatalf("derived owner clock: want p-1, got %q", got)
	}
}

// TestOwnerBumpDecidesTiedTurns: both owners never served — the per-user
// bump (settings override) decides, as in mu-8's List order.
func TestOwnerBumpDecidesTiedTurns(t *testing.T) {
	s, usersPath, settingsPath := fairEnv(t)
	writeFairUsers(t, usersPath,
		users.User{ID: users.DefaultOwner, DisplayName: "Nathan", Kind: users.KindHuman, Role: users.RoleOwner, Priority: 100},
		users.User{ID: "partner", DisplayName: "Partner", Kind: users.KindHuman, Role: users.RoleMember, Priority: 50},
	)
	st := settings.Default()
	pri := 200
	st.Users = map[string]users.UserOverride{"partner": {Priority: &pri}}
	if err := settings.Save(settingsPath, st); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	fairJob(t, s, "n-1", users.DefaultOwner, "", 50, now.Add(-2*time.Hour)) // effective 100
	fairJob(t, s, "p-1", "partner", "", 1, now.Add(-time.Hour))             // effective 151
	if got := pickID(t, s); got != "p-1" {
		t.Fatalf("bump on tied turns: want p-1, got %q", got)
	}
}

// TestOwnerTurnNeverCrossesBand: a fix for the owner who was just served
// still beats a build for the owner whose turn it is.
func TestOwnerTurnNeverCrossesBand(t *testing.T) {
	s, _, _ := fairEnv(t)
	now := time.Now().UTC()
	fairJob(t, s, "nfix-1", users.DefaultOwner, "fix", 1, now)
	fairJob(t, s, "pbuild-1", "partner", "build", 1000, now.Add(-time.Hour))
	writeOwnersServed(t, s, map[string]time.Time{users.DefaultOwner: now, "partner": now.Add(-time.Hour)})
	if got := pickID(t, s); got != "nfix-1" {
		t.Fatalf("band first: want nfix-1, got %q", got)
	}
}

// TestEpicCapCountsAllOwners: per_epic_parallel counts an epic's
// in-flight jobs across owners, so partner's E job waits while the owner has
// two E jobs running, and partner's other epic runs instead.
func TestEpicCapCountsAllOwners(t *testing.T) {
	s, _, _ := fairEnv(t)
	now := time.Now().UTC()
	ingest(t, s, Spec{ID: "E-1", Owner: users.DefaultOwner, Epic: "E", CreatedAt: now.Add(-5 * time.Hour)})
	ingest(t, s, Spec{ID: "E-2", Owner: users.DefaultOwner, Epic: "E", CreatedAt: now.Add(-4 * time.Hour)})
	ingest(t, s, Spec{ID: "E-3", Owner: "partner", Epic: "E", CreatedAt: now.Add(-3 * time.Hour)})
	ingest(t, s, Spec{ID: "q-1", Owner: "partner", CreatedAt: now.Add(-time.Hour)})
	for _, id := range []string{"E-1", "E-2"} {
		if _, err := s.Claim(id, "r", "local", 0); err != nil {
			t.Fatal(err)
		}
	}
	if got := pickID(t, s); got != "q-1" {
		t.Fatalf("epic cap across owners: want q-1, got %q", got)
	}
}

// TestClaimStampsOwnerClock: a claim writes the owner's turn clock.
func TestClaimStampsOwnerClock(t *testing.T) {
	s, _, _ := fairEnv(t)
	ingest(t, s, Spec{ID: "p-1", Owner: "partner"})
	ingest(t, s, Spec{ID: "n-1"}) // empty owner resolves to the default owner
	for _, id := range []string{"p-1", "n-1"} {
		if _, err := s.Claim(id, "r", "local", 0); err != nil {
			t.Fatal(err)
		}
	}
	m, err := s.OwnerServedTimes()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m["partner"]; !ok {
		t.Fatalf("owners_served = %v, want partner", m)
	}
	if _, ok := m[users.DefaultOwner]; !ok {
		t.Fatalf("owners_served = %v, want %s", m, users.DefaultOwner)
	}
}
