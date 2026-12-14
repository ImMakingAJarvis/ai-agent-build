package users

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMissingFileDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	us, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(us) != 1 {
		t.Fatalf("got %d users, want 1 default", len(us))
	}
	u := us[0]
	if u.ID != DefaultOwner || u.Role != RoleOwner || u.Kind != KindHuman {
		t.Errorf("default user = %+v, want nathan/owner/human", u)
	}
	if u.Priority != priorityOwner {
		t.Errorf("default priority = %d, want %d", u.Priority, priorityOwner)
	}
	if u.Bot == nil {
		t.Error("default bot is nil, want an empty bot object")
	}
	// The default is not written; the file still does not exist.
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("Load wrote the file: %v", err)
	}
}

func TestLoadEmptyFileDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	us, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(us) != 1 || us[0].ID != DefaultOwner {
		t.Errorf("empty file = %+v, want the default owner", us)
	}
}

func TestAddGetRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	us, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	us, err = Add(us, User{
		ID:            "partner",
		DisplayName:   "Partner",
		Kind:          KindHuman,
		Role:          RoleMember,
		DiscordUserID: "424242424242424242",
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if got := us[1].Priority; got != priorityMember {
		t.Errorf("member priority = %d, want default %d", got, priorityMember)
	}
	if us[1].CreatedAt == "" {
		t.Error("Add did not set created_at")
	}
	if err := Save(path, us); err != nil {
		t.Fatalf("Save: %v", err)
	}
	again, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(again) != 2 {
		t.Fatalf("reloaded %d users, want 2", len(again))
	}
	u, ok := Get(again, "partner")
	if !ok {
		t.Fatal("Get(partner) after reload: not found")
	}
	if u.DisplayName != "Partner" || u.Role != RoleMember || u.Kind != KindHuman {
		t.Errorf("round trip lost fields: %+v", u)
	}
	if u.DiscordUserID != "424242424242424242" {
		t.Errorf("discord id = %q", u.DiscordUserID)
	}
	if _, ok := Get(again, "nobody"); ok {
		t.Error("Get(nobody) found a user")
	}
}

func TestAddDuplicateIDRefused(t *testing.T) {
	us := []User{DefaultUser()}
	if _, err := Add(us, User{ID: DefaultOwner, Kind: KindHuman, Role: RoleMember}); err == nil {
		t.Error("Add of a duplicate id succeeded")
	}
	if _, err := Add(us, User{ID: "nathan", Kind: KindHuman, Role: RoleMember}); err == nil {
		t.Error("Add of the default owner id succeeded")
	}
}

func TestAddDuplicateDiscordRefused(t *testing.T) {
	us, err := Add(nil, User{ID: "nathan", Kind: KindHuman, Role: RoleOwner, DiscordUserID: "111"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Add(us, User{ID: "partner", Kind: KindHuman, Role: RoleMember, DiscordUserID: "111"}); err == nil {
		t.Error("Add with a duplicate discord id succeeded")
	}
	// Empty discord ids do not collide.
	if _, err := Add(us, User{ID: "agent-one", Kind: KindAgent, Role: RoleMember}); err != nil {
		t.Errorf("Add without a discord id: %v", err)
	}
}

func TestAddValidation(t *testing.T) {
	for _, bad := range []User{
		{ID: "Nathan", Kind: KindHuman, Role: RoleMember},  // uppercase
		{ID: "1nathan", Kind: KindHuman, Role: RoleMember}, // must start with a letter
		{ID: "a", Kind: KindHuman, Role: RoleMember},       // too short
		{ID: "nathan!", Kind: KindHuman, Role: RoleMember},
		{ID: "ok-id", Kind: "robot", Role: RoleMember}, // bad kind
		{ID: "ok-id", Kind: KindHuman, Role: "admin"},  // bad role
	} {
		if _, err := Add(nil, bad); err == nil {
			t.Errorf("Add(%+v) succeeded, want refusal", bad)
		}
	}
}

func TestByDiscordID(t *testing.T) {
	us, err := Add(nil, User{ID: "nathan", Kind: KindHuman, Role: RoleOwner, DiscordUserID: "999"})
	if err != nil {
		t.Fatal(err)
	}
	us, err = Add(us, User{ID: "partner", Kind: KindHuman, Role: RoleMember, DiscordUserID: "4242"})
	if err != nil {
		t.Fatal(err)
	}
	u, ok := ByDiscordID(us, "4242")
	if !ok || u.ID != "partner" {
		t.Errorf("ByDiscordID(4242) = %+v, %v", u, ok)
	}
	if _, ok := ByDiscordID(us, "0000"); ok {
		t.Error("ByDiscordID found an unknown snowflake")
	}
	if _, ok := ByDiscordID(us, ""); ok {
		t.Error("ByDiscordID matched the empty id")
	}
}

func TestSaveRefusesOwnerCount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.json")
	// Zero owners.
	us := []User{{ID: "partner", Kind: KindHuman, Role: RoleMember, Priority: 50}}
	if err := Save(path, us); err == nil {
		t.Error("Save with zero owners succeeded")
	}
	// Two owners.
	us = []User{
		{ID: "nathan", Kind: KindHuman, Role: RoleOwner, Priority: 100},
		{ID: "other", Kind: KindHuman, Role: RoleOwner, Priority: 100},
	}
	if err := Save(path, us); err == nil {
		t.Error("Save with two owners succeeded")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("a refused Save wrote the file: %v", err)
	}
}

func TestUpdateImmutableFields(t *testing.T) {
	us, err := Add(nil, User{ID: "partner", DisplayName: "Partner", Kind: KindHuman, Role: RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	created := us[0].CreatedAt
	us, err = Update(us, "partner", func(u *User) {
		u.DisplayName = "P"
		u.ID = "hijacked"
		u.CreatedAt = "1999-01-01T00:00:00Z"
	})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := Get(us, "partner")
	if u.DisplayName != "P" {
		t.Errorf("display_name = %q, want the update to stick", u.DisplayName)
	}
	if u.ID != "partner" {
		t.Errorf("id changed to %q, must be immutable", u.ID)
	}
	if u.CreatedAt != created {
		t.Errorf("created_at changed to %q, must be immutable", u.CreatedAt)
	}
	if _, err := Update(us, "ghost", func(*User) {}); err == nil {
		t.Error("Update of an unknown id succeeded")
	}
}

func TestOwnerAndResolve(t *testing.T) {
	us := []User{{ID: "x", Role: RoleMember}}
	if got := Owner(us); got.ID != DefaultOwner {
		t.Errorf("Owner with no owner = %q, want the default", got.ID)
	}
	us = append(us, User{ID: "nathan", Role: RoleOwner})
	if got := Owner(us); got.ID != "nathan" {
		t.Errorf("Owner = %q", got.ID)
	}
	if got := Resolve(""); got != DefaultOwner {
		t.Errorf("Resolve(\"\") = %q", got)
	}
	if got := Resolve("partner"); got != "partner" {
		t.Errorf("Resolve(partner) = %q", got)
	}
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("JARVIS_USERS_FILE", "/tmp/other-users.json")
	if got := DefaultPath(); got != "/tmp/other-users.json" {
		t.Errorf("DefaultPath with env = %q", got)
	}
	t.Setenv("JARVIS_USERS_FILE", "")
	got := DefaultPath()
	want := filepath.Join(homeForTest(t), ".local", "share", "jarvis", "users.json")
	if got != want {
		t.Errorf("DefaultPath = %q, want %q", got, want)
	}
}

func homeForTest(t *testing.T) string {
	t.Helper()
	h, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	return h
}

// CanSee is the §6 privacy helper (docs/multi-user.md), added with mu-9:
// the owner role sees every record; a member sees only their own; an
// empty owner resolves to Nathan's.
func TestCanSeeTable(t *testing.T) {
	owner := User{ID: "nathan", Role: RoleOwner}
	member := User{ID: "partner", Role: RoleMember}
	other := User{ID: "friend", Role: RoleMember}
	cases := []struct {
		name   string
		viewer User
		owner  string
		want   bool
	}{
		{"owner sees nathan's", owner, "nathan", true},
		{"owner sees others'", owner, "partner", true},
		{"owner sees ownerless", owner, "", true},
		{"member sees own", member, "partner", true},
		{"member sees ownerless as nathan's only", member, "", false},
		{"member sees nathan's", member, "nathan", false},
		{"member never sees nathan.s records", member, "nathan", false},
		{"other member blocked", other, "partner", false},
		{"other member sees own", other, "friend", true},
	}
	for _, c := range cases {
		if got := CanSee(c.viewer, c.owner); got != c.want {
			t.Errorf("%s: CanSee(%q, %q) = %t, want %t", c.name, c.viewer.ID, c.owner, got, c.want)
		}
	}
}
