// Package users is the multi-user store (plan card mu-2, contract in
// docs/multi-user.md §1): one JSON file listing every person or agent
// Jarvis serves. Records that carry an owner (jobs, chats, calls, GPU
// leases) refer to a user by its id; an empty owner means the default
// owner, "nathan", and is resolved with Resolve when read — old files are
// never rewritten.
package users

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	// DefaultOwner is the user id every empty owner resolves to.
	DefaultOwner = "nathan"

	// The kinds and roles a record may carry. Exactly one user has
	// role owner; Save refuses a list with zero or two.
	KindHuman = "human"
	KindAgent = "agent"

	RoleOwner  = "owner"
	RoleMember = "member"

	// Priority defaults by role (docs/multi-user.md §1). Exported: the
	// scheduler's neutral point and the settings page compare against them.
	PriorityOwner  = 100
	PriorityMember = 50

	// NeutralPriority is the fair scheduler's neutral point (mu-8,
	// docs/multi-user.md §5): the member default, so a member's jobs get
	// a bump of 0 and the owner's (100) get +50.
	NeutralPriority = PriorityMember
)

// idRe is the id rule from the design doc: a short slug, unique and
// immutable, the owner value everywhere.
var idRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}$`)

// Bot is the Discord application a user owns. Secret names the key in the
// secrets store (read with `jarvis-secrets get <secret>`); the token
// itself is never in users.json, never in the repo. ClientID is the
// application id (the "client id" of the invite URL) — public, safe to
// store here (mu-6).
type Bot struct {
	Name     string `json:"name"`
	Secret   string `json:"secret"`
	ClientID string `json:"client_id,omitempty"`
}

// User is one record of the store.
type User struct {
	ID            string `json:"id"`
	DisplayName   string `json:"display_name"`
	Kind          string `json:"kind"`
	Role          string `json:"role"`
	DiscordUserID string `json:"discord_user_id"`
	Bot           *Bot   `json:"bot"`
	Priority      int    `json:"priority"`
	CreatedAt     string `json:"created_at"`
	// Disabled retires a user (blocks login and bot start, keeps
	// history readable); there is no rm in v1.
	Disabled bool `json:"disabled,omitempty"`
}

// DefaultPath is the users.json location: $JARVIS_USERS_FILE when set,
// else ~/.local/share/jarvis/users.json.
func DefaultPath() string {
	if p := os.Getenv("JARVIS_USERS_FILE"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return filepath.Join(home, ".local", "share", "jarvis", "users.json")
}

// DefaultUser is the record Load returns when the file does not exist
// yet: Nathan, so a box with no users.json works exactly as before. The
// existing bot token is still read the old way until the record carries
// bot.secret.
func DefaultUser() User {
	return User{
		ID:          DefaultOwner,
		DisplayName: "Nathan",
		Kind:        KindHuman,
		Role:        RoleOwner,
		Bot:         &Bot{},
		Priority:    PriorityOwner,
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
	}
}

// Resolve maps an owner field read from any record to a user id: the
// empty owner is Nathan's. Every reader of an owner field calls this.
func Resolve(owner string) string {
	if owner == "" {
		return DefaultOwner
	}
	return owner
}

// CanSee is the single privacy helper of docs/multi-user.md §6: the owner
// role sees every record; a member sees and acts on only records whose
// (resolved) owner is them. Every list and detail handler at an
// authenticated edge (the dashboard) calls it; a detail request for
// another's record answers 404, not 403, so existence does not leak.
func CanSee(viewer User, owner string) bool {
	if viewer.Role == RoleOwner {
		return true
	}
	return Resolve(owner) == viewer.ID
}

// Load reads the store at path. A missing (or empty) file yields the
// single default owner; nothing is written. A file that exists but does
// not parse is an error, not a silent default.
func Load(path string) ([]User, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []User{DefaultUser()}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return []User{DefaultUser()}, nil
	}
	var us []User
	if err := json.Unmarshal(b, &us); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return us, nil
}

// Save writes the store to path as a JSON list, tmp + rename. It refuses
// a list with zero or two owners: exactly one owner is the invariant.
func Save(path string, us []User) error {
	n := 0
	for _, u := range us {
		if u.Role == RoleOwner {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("users: exactly one owner required, got %d", n)
	}
	b, err := json.MarshalIndent(us, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".users-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// Get returns the user with id.
func Get(us []User, id string) (User, bool) {
	for _, u := range us {
		if u.ID == id {
			return u, true
		}
	}
	return User{}, false
}

// ByDiscordID returns the user whose discord_user_id is did. An empty
// did matches nobody.
func ByDiscordID(us []User, did string) (User, bool) {
	if did == "" {
		return User{}, false
	}
	for _, u := range us {
		if u.DiscordUserID == did {
			return u, true
		}
	}
	return User{}, false
}

// Owner returns the user with role owner. A list without one (Save
// refuses to write it) falls back to the default owner.
func Owner(us []User) User {
	for _, u := range us {
		if u.Role == RoleOwner {
			return u
		}
	}
	return DefaultUser()
}

// Add appends u to the list. It refuses a duplicate id, a discord id
// another user already carries, an id that breaks the slug rule, or an
// unknown kind/role. created_at is set here; an unset priority gets its
// role default (100 owner, 50 member).
func Add(us []User, u User) ([]User, error) {
	if !idRe.MatchString(u.ID) {
		return nil, fmt.Errorf("users: id %q must match %s", u.ID, idRe)
	}
	if u.Kind != KindHuman && u.Kind != KindAgent {
		return nil, fmt.Errorf("users: kind %q must be %q or %q", u.Kind, KindHuman, KindAgent)
	}
	if u.Role != RoleOwner && u.Role != RoleMember {
		return nil, fmt.Errorf("users: role %q must be %q or %q", u.Role, RoleOwner, RoleMember)
	}
	for _, x := range us {
		if x.ID == u.ID {
			return nil, fmt.Errorf("users: id %q already exists", u.ID)
		}
		if u.DiscordUserID != "" && x.DiscordUserID == u.DiscordUserID {
			return nil, fmt.Errorf("users: discord id %s is already used by %q", u.DiscordUserID, x.ID)
		}
	}
	if u.Priority == 0 {
		if u.Role == RoleOwner {
			u.Priority = PriorityOwner
		} else {
			u.Priority = PriorityMember
		}
	}
	if u.CreatedAt == "" {
		u.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	out := make([]User, len(us), len(us)+1)
	copy(out, us)
	return append(out, u), nil
}

// Update applies fn to the user with id and returns the new list. The id
// and created_at are immutable: whatever fn does to them is undone.
func Update(us []User, id string, fn func(*User)) ([]User, error) {
	for i := range us {
		if us[i].ID != id {
			continue
		}
		created := us[i].CreatedAt
		u := us[i]
		fn(&u)
		u.ID = id
		u.CreatedAt = created
		out := make([]User, len(us))
		copy(out, us)
		out[i] = u
		return out, nil
	}
	return nil, fmt.Errorf("users: no user %q", id)
}

// UserOverride is a deployment-level override (mu-8, docs/multi-user.md
// §5), stored under users.<id> in settings.json (internal/settings). A
// nil field keeps the role default; a set one replaces it. Override ids
// need not exist in users.json — the two files are independent.
type UserOverride struct {
	Priority      *int  `json:"priority,omitempty"`
	CanPreemptGPU *bool `json:"can_preempt_gpu,omitempty"`
}

// Effective resolves a user id to its effective priority and GPU-preempt
// right (mu-8). Base = the record's priority (0 → the role default:
// owner 100, member 50); a settings override replaces the base.
// canPreempt defaults by role (owner true, member false) and an override
// replaces it. An unknown id resolves to (NeutralPriority, false) — it
// never preempts and carries no bump — so a corrupt or missing users
// file degrades to uniform behavior instead of failing the caller.
func Effective(id string, us []User, overrides map[string]UserOverride) (priority int, canPreempt bool) {
	u, ok := Get(us, id)
	if !ok {
		return NeutralPriority, false
	}
	priority = u.Priority
	if priority == 0 {
		if u.Role == RoleOwner {
			priority = PriorityOwner
		} else {
			priority = PriorityMember
		}
	}
	canPreempt = u.Role == RoleOwner
	if ov, has := overrides[id]; has {
		if ov.Priority != nil {
			priority = *ov.Priority
		}
		if ov.CanPreemptGPU != nil {
			canPreempt = *ov.CanPreemptGPU
		}
	}
	return priority, canPreempt
}
