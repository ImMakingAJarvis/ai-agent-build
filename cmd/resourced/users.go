// Cross-user GPU preemption (mu-8, docs/multi-user.md §5): a game takes
// the 4090 from a call only when the GAME's owner may preempt the CALL's
// owner — the preemting user's effective priority (users.Effective, with
// the settings.json overrides) strictly above the called user's, and that
// user carries can_preempt_gpu (default: the owner yes, members no). Equal
// priority never preempts: the call keeps the GPU and the game waits (the
// keepalive retries, FIFO). Same owner is always allowed — the pre-mu-8
// behavior.
//
// The window controller holds the decision as an injectable hook
// (userPreempt); the production wiring below reads users.json and
// settings.json fresh on every check. A corrupt users file makes the
// resolver error — callers fall back to the default owner / the old
// behavior rather than failing the game.

package main

import (
	"os"
	"path/filepath"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// usersFilePath is the users store the preemption gate reads:
// $JARVIS_USERS_FILE, else $JARVIS_DATA_DIR/users.json, else the users
// package's default (~/.local/share/jarvis/users.json).
func usersFilePath() string {
	if p := os.Getenv("JARVIS_USERS_FILE"); p != "" {
		return p
	}
	if d := os.Getenv("JARVIS_DATA_DIR"); d != "" {
		return filepath.Join(d, "users.json")
	}
	return users.DefaultPath()
}

// resolveUser reads users.json + settings.json and returns the user's
// effective priority, GPU-preempt right and display name. A missing users
// file yields the default owner; a corrupt one is an error the caller
// degrades on.
func resolveUser(id string) (priority int, canPreempt bool, display string, err error) {
	us, err := users.Load(usersFilePath())
	if err != nil {
		return 0, false, "", err
	}
	st, serr := settings.Load(settingsFilePath())
	if serr != nil {
		st = settings.Settings{} // corrupt overrides: role defaults only
	}
	u, ok := users.Get(us, users.Resolve(id))
	if !ok {
		// Unknown id: neutral priority, no preempt right (Effective's
		// rule) — the display name falls back to the id itself.
		p, c := users.Effective(users.Resolve(id), us, st.Users)
		return p, c, users.Resolve(id), nil
	}
	p, c := users.Effective(u.ID, us, st.Users)
	display = u.DisplayName
	if display == "" {
		display = u.ID
	}
	return p, c, display, nil
}

// canUserPreempt is the mu-8 gate as a pure function: from may preempt to
// when they are the same user, or from carries can_preempt_gpu and its
// effective priority is strictly above to's. Equal priority never
// preempts (the call keeps the GPU, the game waits). lookup resolves an
// id to (priority, canPreempt); an id the lookup does not know resolves
// neutral (users.Effective's rule for unknown ids).
func canUserPreempt(from, to string, lookup func(id string) (int, bool)) bool {
	fromID, toID := users.Resolve(from), users.Resolve(to)
	if fromID == toID {
		return true // same owner: the pre-mu-8 behavior, unchanged
	}
	fromPri, fromCan := lookup(fromID)
	toPri, _ := lookup(toID)
	return fromCan && fromPri > toPri
}

// userPreemptGate wires the resolver into the window controller's
// userPreempt hook. The resolver's error (a corrupt users.json) degrades
// to "no cross-user preemption" — the safe direction: the call keeps the
// GPU and the game's keepalive retries.
func userPreemptGate() func(from, to string) bool {
	return func(from, to string) bool {
		lookup := func(id string) (int, bool) {
			p, can, _, err := resolveUser(id)
			if err != nil {
				// Corrupt store: neutral, no preempt right.
				return users.NeutralPriority, false
			}
			return p, can
		}
		return canUserPreempt(from, to, lookup)
	}
}
