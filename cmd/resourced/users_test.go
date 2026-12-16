package main

// Cross-user GPU preemption (mu-8, docs/multi-user.md §5): the pure gate
// table, then the window-level behavior over REAL temp users.json +
// settings.json files through the production resolver.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// TestCanUserPreempt is the pure gate table: same owner always; otherwise
// the FROM user must carry can_preempt_gpu and its effective priority must
// be strictly above the TO user's — equal never preempts (FIFO).
func TestCanUserPreempt(t *testing.T) {
	type side struct {
		pri   int
		can   bool
		known bool // in the users file at all
	}
	lookup := func(m map[string]side) func(string) (int, bool) {
		return func(id string) (int, bool) {
			s, ok := m[id]
			if !ok || !s.known {
				// Unknown id: neutral, no preempt right.
				return users.NeutralPriority, false
			}
			return s.pri, s.can
		}
	}
	tests := []struct {
		name string
		from string
		to   string
		m    map[string]side
		want bool
	}{
		{"same owner", users.DefaultOwner, users.DefaultOwner, map[string]side{
			users.DefaultOwner: {pri: 100, can: true, known: true},
		}, true},
		{"same owner empty = default", "", users.DefaultOwner, map[string]side{
			users.DefaultOwner: {pri: 100, can: true, known: true},
		}, true},
		{"member vs owner", "partner", users.DefaultOwner, map[string]side{
			"partner":          {pri: 50, can: false, known: true},
			users.DefaultOwner: {pri: 100, can: true, known: true},
		}, false},
		{"owner vs member", users.DefaultOwner, "partner", map[string]side{
			"partner":          {pri: 50, can: false, known: true},
			users.DefaultOwner: {pri: 100, can: true, known: true},
		}, true},
		{"equal priority never preempts", users.DefaultOwner, "partner", map[string]side{
			"partner":          {pri: 50, can: true, known: true},
			users.DefaultOwner: {pri: 50, can: true, known: true},
		}, false},
		{"member override can_preempt + higher priority", "partner", users.DefaultOwner, map[string]side{
			"partner":          {pri: 150, can: true, known: true}, // override: 150, can_preempt_gpu
			users.DefaultOwner: {pri: 100, can: true, known: true},
		}, true},
		{"unknown from id does not preempt", "ghost", users.DefaultOwner, map[string]side{
			users.DefaultOwner: {pri: 50, can: false, known: true},
		}, false},
		{"unknown to id preempts when from is strictly higher", users.DefaultOwner, "ghost", map[string]side{
			users.DefaultOwner: {pri: 60, can: true, known: true}, // ghost resolves neutral (50)
		}, true},
		{"unknown to id at neutral does not preempt", users.DefaultOwner, "ghost", map[string]side{
			users.DefaultOwner: {pri: 50, can: true, known: true}, // equal to neutral: FIFO
		}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := canUserPreempt(tc.from, tc.to, lookup(tc.m)); got != tc.want {
				t.Fatalf("canUserPreempt(%q, %q) = %v, want %v", tc.from, tc.to, got, tc.want)
			}
		})
	}
}

// fairFiles writes a temp users.json (+ optional settings.json overrides)
// and points the resolver's env at them. Returns the users path.
func fairFiles(t *testing.T, us []users.User, st *settings.Settings) string {
	t.Helper()
	dir := t.TempDir()
	usersPath := filepath.Join(dir, "users.json")
	if err := users.Save(usersPath, us); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARVIS_USERS_FILE", usersPath)
	if st != nil {
		settingsPath := filepath.Join(dir, "settings.json")
		if err := settings.Save(settingsPath, *st); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SETTINGS_FILE", settingsPath)
	}
	return usersPath
}

func testUsers() []users.User {
	return []users.User{
		{ID: users.DefaultOwner, DisplayName: "Nathan", Kind: users.KindHuman, Role: users.RoleOwner, Priority: 100},
		{ID: "partner", DisplayName: "Partner", Kind: users.KindHuman, Role: users.RoleMember, Priority: 50},
	}
}

// TestWindowGamePreemptsPartnerCall: a partner-member call in progress,
// the owner's game starts — over the real resolver (temp users.json), the
// game preempts: the goodbye carries the owner's display name, the call's
// GPU lease leaves the ledger, the game's window opens.
func TestWindowGamePreemptsPartnerCall(t *testing.T) {
	ctx := context.Background()
	fairFiles(t, testUsers(), nil)

	swap := &fakeSwap{}
	swap.openAsVoice()
	w := &world{}
	pub := &fakePub{}
	wc := newTestWindowController(t, swap, w, pub)
	_, _ = w.ledger.SetVoiceLease(17500, "partner") // the call's GPU lease
	wc.callEndGrace = time.Second
	wc.callEndPoll = 10 * time.Millisecond
	// The call is partner's (as recordVoiceOpen would have set it).
	wc.mu.Lock()
	wc.last.Owner = "partner"
	wc.mu.Unlock()
	// Production wiring: the real gate + the display-name hook.
	wc.userPreempt = userPreemptGate()
	wc.userDisplay = func(id string) string {
		if _, _, display, err := resolveUser(id); err == nil && display != "" {
			return display
		}
		return id
	}
	var notice string
	wc.endCall = func(_ context.Context, _, n string) error {
		notice = n
		swap.hangUpVoice()
		return nil
	}

	if err := wc.AcquireForGame(ctx, "steam game started", users.DefaultOwner); err != nil {
		t.Fatalf("AcquireForGame: %v", err)
	}
	if notice != "Nathan started a game; your call ended" {
		t.Fatalf("notice = %q, want the display name in the goodbye", notice)
	}
	if leases := w.ledger.ActiveLeases(); len(leases) != 0 {
		t.Fatalf("leases = %+v, want the call's GPU lease gone", leases)
	}
	if !swap.open || len(swap.forCaps) != 1 || swap.forCaps[0] != "game" {
		t.Fatalf("after the game: open=%v for=%v, want the game's window", swap.open, swap.forCaps)
	}
}

// TestWindowEqualPriorityNotPreempted: the call's owner and the game's
// owner sit at the same effective priority — the game WAITS: an error,
// the window untouched (still the call's), the call's lease still in the
// ledger, no goodbye sent. The keepalive retries (FIFO).
func TestWindowEqualPriorityNotPreempted(t *testing.T) {
	ctx := context.Background()
	// Both at 50: the owner's record priority overridden down.
	st := settings.Default()
	pri := 50
	st.Users = map[string]users.UserOverride{users.DefaultOwner: {Priority: &pri}}
	fairFiles(t, testUsers(), &st)

	swap := &fakeSwap{}
	swap.openAsVoice()
	w := &world{}
	pub := &fakePub{}
	wc := newTestWindowController(t, swap, w, pub)
	_, _ = w.ledger.SetVoiceLease(17500, "partner")
	wc.callEndGrace = time.Second
	wc.callEndPoll = 10 * time.Millisecond
	wc.mu.Lock()
	wc.last.Owner = "partner"
	wc.mu.Unlock()
	wc.userPreempt = userPreemptGate()
	goodbye := false
	wc.endCall = func(context.Context, string, string) error {
		goodbye = true
		return nil
	}

	err := wc.AcquireForGame(ctx, "steam game started", users.DefaultOwner)
	if err == nil {
		t.Fatal("AcquireForGame: want the equal-priority refusal, got nil")
	}
	if !errors.Is(err, ErrGamePreemptDenied) {
		t.Fatalf("err = %v, want the equal-or-lower-priority refusal", err)
	}
	if goodbye {
		t.Fatal("endCall was called — the call must keep the GPU")
	}
	if !swap.open || len(swap.forCaps) != 1 || swap.forCaps[0] != "voice" {
		t.Fatalf("window = open:%v for:%v, want the call's window untouched", swap.open, swap.forCaps)
	}
	if swap.openGameCalls != 0 {
		t.Fatalf("openGame called %d times, want 0 (the game waits)", swap.openGameCalls)
	}
	if leases := w.ledger.ActiveLeases(); len(leases) != 1 {
		t.Fatalf("leases = %+v, want the call's GPU lease kept", leases)
	}
}

// TestWindowSameOwnerUnchanged: the call and the game belong to the same
// owner — the pre-mu-8 behavior: the gate allows it (same owner always),
// the goodbye goes out, the game takes the window.
func TestWindowSameOwnerUnchanged(t *testing.T) {
	ctx := context.Background()
	fairFiles(t, testUsers(), nil)

	swap := &fakeSwap{}
	swap.openAsVoice()
	w := &world{}
	pub := &fakePub{}
	wc := newTestWindowController(t, swap, w, pub)
	_, _ = w.ledger.SetVoiceLease(17500, users.DefaultOwner)
	wc.callEndGrace = time.Second
	wc.callEndPoll = 10 * time.Millisecond
	wc.mu.Lock()
	wc.last.Owner = users.DefaultOwner // the call is the owner's too
	wc.mu.Unlock()
	wc.userPreempt = userPreemptGate()
	goodbye := false
	wc.endCall = func(context.Context, string, string) error {
		goodbye = true
		swap.hangUpVoice()
		return nil
	}

	if err := wc.AcquireForGame(ctx, "steam game started", users.DefaultOwner); err != nil {
		t.Fatalf("AcquireForGame: %v", err)
	}
	if !goodbye {
		t.Fatal("endCall not called — a same-owner game preempts as before")
	}
	if !swap.open || swap.forCaps[0] != "game" {
		t.Fatalf("window = open:%v for:%v, want the game's window", swap.open, swap.forCaps)
	}
}

// TestWindowNilGateKeepsOldBehavior: with the gate not wired (tests, or a
// resourced without the mu-8 wiring), a game always preempts a call —
// the vc-4 behavior stands.
func TestWindowNilGateKeepsOldBehavior(t *testing.T) {
	ctx := context.Background()
	fairFiles(t, testUsers(), nil) // partner is a member: the gate would refuse

	swap := &fakeSwap{}
	swap.openAsVoice()
	w := &world{}
	pub := &fakePub{}
	wc := newTestWindowController(t, swap, w, pub)
	_, _ = w.ledger.SetVoiceLease(17500, "partner")
	wc.callEndGrace = time.Second
	wc.callEndPoll = 10 * time.Millisecond
	wc.mu.Lock()
	wc.last.Owner = "partner"
	wc.mu.Unlock()
	// wc.userPreempt stays nil.
	wc.endCall = func(context.Context, string, string) error {
		swap.hangUpVoice()
		return nil
	}

	if err := wc.AcquireForGame(ctx, "steam game started", "partner"); err != nil {
		t.Fatalf("AcquireForGame: %v", err)
	}
	if !swap.open || swap.forCaps[0] != "game" {
		t.Fatalf("window = open:%v for:%v, want the game's window", swap.open, swap.forCaps)
	}
}

// TestResolveUserRealFiles: the resolver over a real temp users.json +
// settings.json — effective priority, preempt right and display name for
// the owner, the member, and an unknown id.
func TestResolveUserRealFiles(t *testing.T) {
	st := settings.Default()
	can := true
	st.Users = map[string]users.UserOverride{"partner": {CanPreemptGPU: &can}}
	fairFiles(t, testUsers(), &st)

	pri, canP, display, err := resolveUser(users.DefaultOwner)
	if err != nil {
		t.Fatal(err)
	}
	if pri != 100 || !canP || display != "Nathan" {
		t.Fatalf("owner = (%d, %v, %q), want (100, true, Nathan)", pri, canP, display)
	}
	pri, canP, display, err = resolveUser("partner")
	if err != nil {
		t.Fatal(err)
	}
	if pri != 50 || !canP || display != "Partner" {
		t.Fatalf("partner = (%d, %v, %q), want (50, true via override, Partner)", pri, canP, display)
	}
	pri, canP, display, err = resolveUser("ghost")
	if err != nil {
		t.Fatal(err)
	}
	if pri != users.NeutralPriority || canP || display != "ghost" {
		t.Fatalf("ghost = (%d, %v, %q), want (neutral, false, id)", pri, canP, display)
	}
	// An empty owner resolves to the default owner.
	pri, _, _, err = resolveUser("")
	if err != nil {
		t.Fatal(err)
	}
	if pri != 100 {
		t.Fatalf("empty owner = %d, want the default owner's 100", pri)
	}
}

// TestResolveUserCorruptUsersFile: a corrupt users.json is an error (the
// caller degrades), not a panic or a silent default.
func TestResolveUserCorruptUsersFile(t *testing.T) {
	dir := t.TempDir()
	usersPath := filepath.Join(dir, "users.json")
	if err := os.WriteFile(usersPath, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARVIS_USERS_FILE", usersPath)
	if _, _, _, err := resolveUser(users.DefaultOwner); err == nil {
		t.Fatal("resolveUser: want an error on a corrupt users.json")
	}
}
