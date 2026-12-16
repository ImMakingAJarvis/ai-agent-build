package agentjob

// Fair scheduling (mu-8, docs/multi-user.md §5): inside a class band the
// owner whose most recent started job is oldest goes first, then the
// effective priority (job priority + the owner's bump) desc, then age.
// These tests pin the order against the users/settings files the picker
// reads, and that a corrupt file degrades to the old order instead of
// failing List.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// fairEnv points the fair-order lookups at private temp files (never the
// shared per-process test data dir) and returns the store with the two
// paths. Every fairness test isolates its users.json and settings.json
// this way.
func fairEnv(t *testing.T) (*Store, string, string) {
	t.Helper()
	dir := t.TempDir()
	usersPath := filepath.Join(dir, "users.json")
	settingsPath := filepath.Join(dir, "settings.json")
	t.Setenv("JARVIS_USERS_FILE", usersPath)
	t.Setenv("SETTINGS_FILE", settingsPath)
	s, err := Open(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, usersPath, settingsPath
}

// writeFairUsers saves us to path (users.Save: exactly one owner).
func writeFairUsers(t *testing.T, path string, us ...users.User) {
	t.Helper()
	if err := users.Save(path, us); err != nil {
		t.Fatal(err)
	}
}

// fairJob ingests a ready job with an explicit created time.
func fairJob(t *testing.T, s *Store, id, owner, class string, priority int, created time.Time) {
	t.Helper()
	ingest(t, s, Spec{ID: id, Title: id, Owner: owner, Class: class, Priority: priority, CreatedAt: created})
}

// fairStarted ingests a job and marks it done with a StartedAt (the
// round-robin state).
func fairStarted(t *testing.T, s *Store, id, owner string, at time.Time) {
	t.Helper()
	fairJob(t, s, id, owner, "", 50, at.Add(-time.Hour))
	if err := s.SetStatus(id, State{Status: Done, StartedAt: at.UTC().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
}

// fairReady returns the ready jobs' ids in List order — the order `next`
// walks, with the finished markers out of the way.
func fairReady(t *testing.T, s *Store) []string {
	t.Helper()
	jobs, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, j := range jobs {
		if j.Status == Ready {
			out = append(out, j.ID)
		}
	}
	return out
}

func fairIDs(ids ...string) []string { return ids }

// TestFairRoundRobinTwoOwners: the owner started a job recently, partner's
// last start is older — partner's ready job runs first even though it
// was created later (the round-robin key beats age, and the equal
// priorities do not separate them).
func TestFairRoundRobinTwoOwners(t *testing.T) {
	s, usersPath, _ := fairEnv(t)
	writeFairUsers(t, usersPath,
		users.User{ID: users.DefaultOwner, DisplayName: "Nathan", Kind: users.KindHuman, Role: users.RoleOwner, Priority: 100},
		users.User{ID: "partner", DisplayName: "Partner", Kind: users.KindHuman, Role: users.RoleMember, Priority: 50},
	)
	now := time.Now()
	fairStarted(t, s, "n-done", users.DefaultOwner, now.Add(-time.Minute))      // the owner started recently
	fairStarted(t, s, "p-done", "partner", now.Add(-3*time.Hour))               // partner's last start is older
	fairJob(t, s, "n-ready", users.DefaultOwner, "", 50, now.Add(-2*time.Hour)) // created EARLY
	fairJob(t, s, "p-ready", "partner", "", 50, now.Add(-time.Hour))            // created later
	got := fairReady(t, s)
	want := fairIDs("p-ready", "n-ready")
	if len(got) != len(want) {
		t.Fatalf("ready = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ready = %v, want %v (the older last-start owner goes first)", got, want)
		}
	}
}

// TestFairLoneOwnerUnaffected: one owner only — the order stays priority
// desc, created asc, ID, exactly as before mu-8 (the owner's bump is
// uniform, so nothing reorders).
func TestFairLoneOwnerUnaffected(t *testing.T) {
	s, _, _ := fairEnv(t) // no users file: the default owner, bump uniform
	now := time.Now()
	fairJob(t, s, "b20-old", "", "", 20, now.Add(-2*time.Hour))
	fairJob(t, s, "a10", "", "", 10, now.Add(-3*time.Hour))
	fairJob(t, s, "bb", "", "", 20, now.Add(-time.Hour))
	fairJob(t, s, "aa", "", "", 20, now.Add(-time.Hour)) // ID tiebreak under bb
	got := fairReady(t, s)
	want := fairIDs("b20-old", "aa", "bb", "a10")
	if len(got) != len(want) {
		t.Fatalf("ready = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ready = %v, want %v", got, want)
		}
	}
}

// TestFairClassStillFirst: a background-class job of a never-started
// owner does NOT beat a fix-class job of a recently-started owner — the
// band rank is decided before the round-robin and the bump.
func TestFairClassStillFirst(t *testing.T) {
	s, usersPath, _ := fairEnv(t)
	writeFairUsers(t, usersPath,
		users.User{ID: users.DefaultOwner, DisplayName: "Nathan", Kind: users.KindHuman, Role: users.RoleOwner, Priority: 100},
		users.User{ID: "guest", DisplayName: "Guest", Kind: users.KindHuman, Role: users.RoleMember, Priority: 50},
	)
	now := time.Now()
	fairStarted(t, s, "n-done", users.DefaultOwner, now) // the owner started recently
	fairJob(t, s, "n-fix", users.DefaultOwner, ClassFix, 1, now.Add(-time.Hour))
	fairJob(t, s, "g-bg", "guest", ClassBackground, 100, now.Add(-2*time.Hour)) // never started
	got := fairReady(t, s)
	want := fairIDs("n-fix", "g-bg")
	if len(got) != len(want) {
		t.Fatalf("ready = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ready = %v, want %v (class first, bump never crosses bands)", got, want)
		}
	}
}

// TestFairEffectivePriority: within a band the owner's bump counts — a
// member's priority-60 job loses to the owner's priority-20 job (20 +
// 50 = 70), even though 60 > 20 raw and the member's job was created
// earlier.
func TestFairEffectivePriority(t *testing.T) {
	s, usersPath, _ := fairEnv(t)
	writeFairUsers(t, usersPath,
		users.User{ID: users.DefaultOwner, DisplayName: "Nathan", Kind: users.KindHuman, Role: users.RoleOwner, Priority: 100},
		users.User{ID: "partner", DisplayName: "Partner", Kind: users.KindHuman, Role: users.RoleMember, Priority: 50},
	)
	now := time.Now()                                                     // both owners never started: the round-robin key ties
	fairJob(t, s, "p60", "partner", "", 60, now.Add(-2*time.Hour))        // created EARLIER
	fairJob(t, s, "n20", users.DefaultOwner, "", 20, now.Add(-time.Hour)) // effective 70
	got := fairReady(t, s)
	want := fairIDs("n20", "p60")
	if len(got) != len(want) {
		t.Fatalf("ready = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ready = %v, want %v (effective priority: 20+50 beats 60)", got, want)
		}
	}
}

// TestFairBumpNeverCrossesClass: a member's background job at priority
// 1000 does not outrun the owner's fix job at priority 1 (effective 51)
// — the band rank is decided before any bump.
func TestFairBumpNeverCrossesClass(t *testing.T) {
	s, usersPath, _ := fairEnv(t)
	writeFairUsers(t, usersPath,
		users.User{ID: users.DefaultOwner, DisplayName: "Nathan", Kind: users.KindHuman, Role: users.RoleOwner, Priority: 100},
		users.User{ID: "partner", DisplayName: "Partner", Kind: users.KindHuman, Role: users.RoleMember, Priority: 50},
	)
	now := time.Now()
	fairJob(t, s, "n-fix", users.DefaultOwner, ClassFix, 1, now.Add(-time.Hour))
	fairJob(t, s, "p1000-bg", "partner", ClassBackground, 1000, now.Add(-2*time.Hour))
	got := fairReady(t, s)
	want := fairIDs("n-fix", "p1000-bg")
	if len(got) != len(want) {
		t.Fatalf("ready = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ready = %v, want %v (a bump never crosses class bands)", got, want)
		}
	}
}

// TestFairNeverStartedOwnerFirst: an owner who never started a job (the
// zero time) sorts before an owner who started recently, at equal class
// and priority.
func TestFairNeverStartedOwnerFirst(t *testing.T) {
	s, usersPath, _ := fairEnv(t)
	writeFairUsers(t, usersPath,
		users.User{ID: users.DefaultOwner, DisplayName: "Nathan", Kind: users.KindHuman, Role: users.RoleOwner, Priority: 100},
		users.User{ID: "guest", DisplayName: "Guest", Kind: users.KindHuman, Role: users.RoleMember, Priority: 50},
	)
	now := time.Now()
	fairStarted(t, s, "n-done", users.DefaultOwner, now) // the owner started recently
	fairJob(t, s, "n-ready", users.DefaultOwner, "", 50, now.Add(-time.Hour))
	fairJob(t, s, "g-ready", "guest", "", 50, now.Add(-30*time.Minute))
	got := fairReady(t, s)
	want := fairIDs("g-ready", "n-ready")
	if len(got) != len(want) {
		t.Fatalf("ready = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ready = %v, want %v (never-started sorts first)", got, want)
		}
	}
}

// TestFairSettingsOverrideBump: a settings override on the member's
// priority (200 → bump +150) lifts the member's priority-1 job above the
// owner's priority-50 job (effective 100).
func TestFairSettingsOverrideBump(t *testing.T) {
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
	now := time.Now()                                                       // both never started: the round-robin key ties
	fairJob(t, s, "p1", "partner", "", 1, now.Add(-time.Hour))              // effective 151
	fairJob(t, s, "n50", users.DefaultOwner, "", 50, now.Add(-2*time.Hour)) // effective 100
	got := fairReady(t, s)
	want := fairIDs("p1", "n50")
	if len(got) != len(want) {
		t.Fatalf("ready = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ready = %v, want %v (the override lift the member above)", got, want)
		}
	}
}

// TestFairCorruptFilesNeverFailList: a corrupt users.json or settings.json
// degrades to no overrides and an empty user list — a uniform bump of 0,
// the pre-mu-8 order — and List never errors.
func TestFairCorruptFilesNeverFailList(t *testing.T) {
	s, usersPath, settingsPath := fairEnv(t)
	if err := os.WriteFile(usersPath, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	fairJob(t, s, "hi", users.DefaultOwner, "", 20, now.Add(-time.Hour))
	fairJob(t, s, "lo", users.DefaultOwner, "", 10, now.Add(-2*time.Hour))
	got := fairReady(t, s) // List inside: must not fail
	want := fairIDs("hi", "lo")
	if len(got) != len(want) {
		t.Fatalf("ready = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ready = %v, want %v (uniform bump: priority order stands)", got, want)
		}
	}
	// The corrupt files were not rewritten by the read.
	raw, err := os.ReadFile(usersPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "not json" {
		t.Fatalf("users.json was rewritten: %q", raw)
	}
	var back map[string]any
	_ = json.Unmarshal(raw, &back) // sanity: the file is still the corrupt one
}
