package main

// Card pf-8: the tenant order comes from the dashboard's settings file
// (settings.GPUPriority) — re-read when the file's mtime changes, the
// vc-4 default order when the file is missing or invalid (logged), and
// a Locked holder is never preempted by a lower-or-equal tenant while a
// higher one still wins (the game is always first).

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// writeSettingsFile saves a settings document carrying the given GPU
// priority order and returns the file's path.
func writeSettingsFile(t *testing.T, dir string, order []settings.GPUTenant) string {
	t.Helper()
	path := filepath.Join(dir, "settings.json")
	s := settings.Default()
	s.GPUPriority = order
	if err := settings.Save(path, s); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	return path
}

// withGPUPriority installs p as the process-wide priority list for the
// duration of the test.
func withGPUPriority(t *testing.T, p *gpuPriority) {
	t.Helper()
	old := setGPUPriority(p)
	t.Cleanup(func() { setGPUPriority(old) })
}

// warnLog is a logger capturing warnings (the fallback must be logged).
func warnLog(buf *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
}

func discardLog() *slog.Logger { return slog.New(slog.DiscardHandler) }

// order returns the six tenants in the given order, all unlocked.
func gpuOrder(names ...string) []settings.GPUTenant {
	out := make([]settings.GPUTenant, 0, len(names))
	for _, n := range names {
		out = append(out, settings.GPUTenant{Name: n})
	}
	return out
}

// TestGPUPriorityMissingFileDefaultOrder: the settings file is not
// there yet (fresh install) — the vc-4 default order stands and the
// fallback is logged.
func TestGPUPriorityMissingFileDefaultOrder(t *testing.T) {
	var buf bytes.Buffer
	path := filepath.Join(t.TempDir(), "settings.json") // never written
	withGPUPriority(t, newGPUPriority(path, warnLog(&buf)))

	want := map[string]int{
		TenantGame: 0, TenantVoice: 1, TenantPhoto: 2,
		TenantCapability: 3, TenantRound: 4, TenantChat: 5,
	}
	for name, rank := range want {
		if got := tenantRank(name); got != rank {
			t.Fatalf("rank(%s) = %d, want %d (the vc-4 default order)", name, got, rank)
		}
	}
	if !strings.Contains(buf.String(), "falling back to the vc-4 default order") {
		t.Fatalf("the missing file must be logged: %q", buf.String())
	}
}

// TestGPUPriorityInvalidFileFallsBack: a file that exists but cannot be
// used — unparseable, game not first, a tenant twice, a tenant missing —
// falls back to the default order, logged, and keeps retrying (a later
// valid write wins; covered by the reload test).
func TestGPUPriorityInvalidFileFallsBack(t *testing.T) {
	cases := map[string]func(t *testing.T, path string){
		"unparseable": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"game not first": func(t *testing.T, path string) {
			order := gpuOrder(TenantVoice, TenantGame, TenantPhoto, TenantCapability, TenantRound, TenantChat)
			writeSettingsFile(t, filepath.Dir(path), order)
		},
		"tenant twice": func(t *testing.T, path string) {
			order := gpuOrder(TenantGame, TenantVoice, TenantPhoto, TenantPhoto, TenantRound, TenantChat)
			writeSettingsFile(t, filepath.Dir(path), order)
		},
		"tenant missing": func(t *testing.T, path string) {
			order := gpuOrder(TenantGame, TenantVoice, TenantPhoto, TenantCapability, TenantRound)
			writeSettingsFile(t, filepath.Dir(path), order)
		},
		"unknown tenant": func(t *testing.T, path string) {
			order := gpuOrder(TenantGame, TenantVoice, TenantPhoto, TenantCapability, TenantRound, "streaming")
			writeSettingsFile(t, filepath.Dir(path), order)
		},
	}
	for name, write := range cases {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			write(t, path)
			withGPUPriority(t, newGPUPriority(path, warnLog(&buf)))
			if got := tenantRank(TenantGame); got != 0 {
				t.Fatalf("rank(game) = %d, want 0 (default order)", got)
			}
			if got := tenantRank(TenantPhoto); got != 2 {
				t.Fatalf("rank(photo) = %d, want 2 (default order)", got)
			}
			if !strings.Contains(buf.String(), "falling back to the vc-4 default order") {
				t.Fatalf("the invalid file must be logged: %q", buf.String())
			}
		})
	}
}

// TestGPUPriorityReorderChangesWhoWins: the order is data, not a
// constant — a list with photo above voice flips who preempts whom.
func TestGPUPriorityReorderChangesWhoWins(t *testing.T) {
	order := gpuOrder(TenantGame, TenantPhoto, TenantVoice, TenantCapability, TenantRound, TenantChat)
	path := writeSettingsFile(t, t.TempDir(), order)
	withGPUPriority(t, newGPUPriority(path, discardLog()))

	if tenantRank(TenantPhoto) != 1 || tenantRank(TenantVoice) != 2 {
		t.Fatalf("ranks: photo=%d voice=%d, want 1 and 2 (the reordered list)",
			tenantRank(TenantPhoto), tenantRank(TenantVoice))
	}
	if !canPreemptWindow([]string{TenantVoice}, TenantPhoto) {
		t.Fatal("photo now outranks the call — photo preempts a voice window")
	}
	if canPreemptWindow([]string{TenantPhoto}, TenantVoice) {
		t.Fatal("the call is now below the photo window — it must not preempt it")
	}
}

// TestGPUPriorityReloadsOnMtimeChange: a saved reorder takes effect on
// the next rank lookup — no restart.
func TestGPUPriorityReloadsOnMtimeChange(t *testing.T) {
	dir := t.TempDir()
	path := writeSettingsFile(t, dir, gpuOrder(TenantGame, TenantVoice, TenantPhoto,
		TenantCapability, TenantRound, TenantChat))
	withGPUPriority(t, newGPUPriority(path, discardLog()))
	if tenantRank(TenantPhoto) != 2 {
		t.Fatalf("rank(photo) = %d before the reorder, want 2", tenantRank(TenantPhoto))
	}

	// Photo above voice, mtime forced forward so neither mtime nor size
	// can hide the change.
	writeSettingsFile(t, dir, gpuOrder(TenantGame, TenantPhoto, TenantVoice,
		TenantCapability, TenantRound, TenantChat))
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	if tenantRank(TenantPhoto) != 1 || tenantRank(TenantVoice) != 2 {
		t.Fatalf("the reordered list did not take effect: photo=%d voice=%d, want 1 and 2",
			tenantRank(TenantPhoto), tenantRank(TenantVoice))
	}
}

// TestGPUPriorityLockedHolderRefusesEqualRank: a locked holder gives the
// window to nobody at or below its rank — an equal-rank requester (an
// unrecognised tenant maps to the photo/capability tier, the safe middle)
// and a lower one are both refused, while a higher tenant and the
// holder's own tenant (recovery) still get through. An unlocked holder
// yields to an equal rank.
func TestGPUPriorityLockedHolderRefusesEqualRank(t *testing.T) {
	order := gpuOrder(TenantGame, TenantVoice, TenantPhoto, TenantCapability, TenantRound, TenantChat)
	order[2] = settings.GPUTenant{Name: TenantPhoto, Locked: true} // photo locked
	path := writeSettingsFile(t, t.TempDir(), order)
	withGPUPriority(t, newGPUPriority(path, discardLog()))

	if r := tenantRank("mystery"); r != tenantRank(TenantPhoto) {
		t.Fatalf("rank(mystery) = %d, want the locked photo's %d (the safe middle tier)",
			r, tenantRank(TenantPhoto))
	}
	if canPreemptWindow([]string{TenantPhoto}, "mystery") {
		t.Fatal("a locked holder must refuse an equal-rank request")
	}
	if canPreemptWindow([]string{TenantPhoto}, TenantRound) ||
		canPreemptWindow([]string{TenantPhoto}, TenantChat) {
		t.Fatal("a lower tenant never preempts, locked or not")
	}
	if !canPreemptWindow([]string{TenantPhoto}, TenantGame) ||
		!canPreemptWindow([]string{TenantPhoto}, TenantVoice) {
		t.Fatal("a higher tenant always preempts — the game is first")
	}
	if !canPreemptWindow([]string{TenantPhoto}, TenantPhoto) {
		t.Fatal("the holder's own tenant is recovery, not preemption")
	}

	// The same request against an UNLOCKED photo holder: equal rank yields.
	unlocked := gpuOrder(TenantGame, TenantVoice, TenantPhoto, TenantCapability, TenantRound, TenantChat)
	path2 := writeSettingsFile(t, t.TempDir(), unlocked)
	withGPUPriority(t, newGPUPriority(path2, discardLog()))
	if !canPreemptWindow([]string{TenantPhoto}, "mystery") {
		t.Fatal("an unlocked holder yields to an equal-rank request")
	}
}

// TestGPUPriorityLockedVoiceStillYieldsToGame: the lock protects a
// holder from lower-or-equal tenants only — the game is always first.
func TestGPUPriorityLockedVoiceStillYieldsToGame(t *testing.T) {
	withGPUPriority(t, newGPUPriority("", nil)) // no file: the vc-4 default order
	if !tenantLocked(TenantVoice) {
		t.Fatal("the default order locks voice")
	}
	if !canPreemptWindow([]string{TenantVoice}, TenantGame) {
		t.Fatal("the game preempts even a locked call")
	}
	if canPreemptWindow([]string{TenantVoice}, TenantPhoto) {
		t.Fatal("a photo window is below the call — it never preempts it")
	}
}

// TestValidateGPUPriority pins the list validation resourced applies
// before trusting a file (the dashboard refuses the same shapes).
func TestValidateGPUPriority(t *testing.T) {
	good := gpuOrder(TenantGame, TenantVoice, TenantPhoto, TenantCapability, TenantRound, TenantChat)
	if _, err := validateGPUPriority(good); err != nil {
		t.Fatalf("the default order must validate: %v", err)
	}
	bad := map[string][]settings.GPUTenant{
		"five tenants": gpuOrder(TenantGame, TenantVoice, TenantPhoto, TenantCapability, TenantRound),
		"photo twice":  gpuOrder(TenantGame, TenantVoice, TenantPhoto, TenantPhoto, TenantRound, TenantChat),
		"voice first":  gpuOrder(TenantVoice, TenantGame, TenantPhoto, TenantCapability, TenantRound, TenantChat),
		"unknown name": gpuOrder(TenantGame, TenantVoice, TenantPhoto, TenantCapability, TenantRound, "streaming"),
		"empty name":   gpuOrder(TenantGame, TenantVoice, TenantPhoto, TenantCapability, TenantRound, "  "),
		"nil list":     nil,
	}
	for name, list := range bad {
		if _, err := validateGPUPriority(list); err == nil {
			t.Fatalf("%s: validation must refuse this list", name)
		}
	}
	// Names are normalised into the returned copy.
	mixed := gpuOrder(" Game ", "VOICE", TenantPhoto, TenantCapability, TenantRound, TenantChat)
	out, err := validateGPUPriority(mixed)
	if err != nil {
		t.Fatalf("mixed case must validate: %v", err)
	}
	if out[0].Name != TenantGame || out[1].Name != TenantVoice {
		t.Fatalf("normalised = %v, want game and voice lower-cased", out[:2])
	}
}

// TestAcquireForVoiceRefusedByReorderedWindow is the card's end-to-end
// case: the settings list puts photo (locked) above voice, so a call
// meeting a photo window is refused — the window is untouched and the
// error says the call degrades.
func TestAcquireForVoiceRefusedByReorderedWindow(t *testing.T) {
	ctx := context.Background()
	order := gpuOrder(TenantGame, TenantPhoto, TenantVoice, TenantCapability, TenantRound, TenantChat)
	order[1] = settings.GPUTenant{Name: TenantPhoto, Locked: true}
	path := writeSettingsFile(t, t.TempDir(), order)
	withGPUPriority(t, newGPUPriority(path, discardLog()))

	swap := &fakeSwap{}
	swap.mu.Lock()
	swap.open = true
	swap.forCaps = []string{TenantPhoto}
	swap.openedAt = time.Now()
	swap.mu.Unlock()
	wc := newTestWindowController(t, swap, &world{}, &fakePub{})

	err := wc.AcquireForVoice(ctx, "voice call session", "nathan", 0)
	if err == nil {
		t.Fatal("a photo window reordered above the call must refuse it")
	}
	if !strings.Contains(err.Error(), "degrades") {
		t.Fatalf("error = %q, want the degrade-to-the-LLM-path wording", err)
	}
	if swap.openVoiceCalls != 0 || swap.closeCalls != 0 {
		t.Fatalf("openVoice=%d closes=%d, want the window untouched", swap.openVoiceCalls, swap.closeCalls)
	}
	swap.mu.Lock()
	forCaps := append([]string(nil), swap.forCaps...)
	swap.mu.Unlock()
	if len(forCaps) != 1 || forCaps[0] != TenantPhoto {
		t.Fatalf("for = %v, want the photo window still held", forCaps)
	}
}

// TestVoiceDoesNotYieldToAnOutrankingRound: the round-yield ask follows
// the same order — a round the list puts above the call keeps the brain.
func TestVoiceDoesNotYieldToAnOutrankingRound(t *testing.T) {
	ctx := context.Background()
	order := gpuOrder(TenantGame, TenantRound, TenantVoice, TenantPhoto, TenantCapability, TenantChat)
	path := writeSettingsFile(t, t.TempDir(), order)
	withGPUPriority(t, newGPUPriority(path, discardLog()))

	rounds := []string{"chat-123"}
	swap := &fakeSwap{}
	swap.openVoiceGuard = func() bool { return len(rounds) > 0 }
	wc := newTestWindowController(t, swap, &world{}, &fakePub{})
	wc.signalDir = t.TempDir()
	wc.yieldTries = 2
	wc.yieldWait = time.Millisecond
	var asked []string
	wc.localRounds = func() []string { return append([]string(nil), rounds...) }
	wc.requestYield = func(rs []string, reason string) error {
		asked = append(asked, strings.Join(rs, ","))
		rounds = nil
		return nil
	}

	err := wc.AcquireForVoice(ctx, "voice call session", "nathan", 0)
	if err == nil {
		t.Fatal("a round reordered above the call keeps the brain — the open must fail")
	}
	if len(asked) != 0 {
		t.Fatalf("yield asks = %v, want none (the round outranks the call)", asked)
	}
	if swap.openVoiceCalls != 1 {
		t.Fatalf("openVoice = %d, want the single refused attempt", swap.openVoiceCalls)
	}
}

// TestSettingsFilePath: the settings file resolution the unit relies on
// (SETTINGS_FILE, else JARVIS_DATA_DIR, else the dashboard's data dir).
func TestSettingsFilePath(t *testing.T) {
	t.Setenv("SETTINGS_FILE", "")
	t.Setenv("JARVIS_DATA_DIR", "")
	if got := settingsFilePath(); !strings.HasSuffix(got, filepath.Join(".local", "share", "jarvis", "settings.json")) {
		t.Fatalf("default path = %q, want ~/.local/share/jarvis/settings.json", got)
	}
	t.Setenv("JARVIS_DATA_DIR", "/srv/jarvis-data")
	if got := settingsFilePath(); got != "/srv/jarvis-data/settings.json" {
		t.Fatalf("JARVIS_DATA_DIR path = %q", got)
	}
	t.Setenv("SETTINGS_FILE", "/etc/jarvis/settings.json")
	if got := settingsFilePath(); got != "/etc/jarvis/settings.json" {
		t.Fatalf("SETTINGS_FILE path = %q", got)
	}
}
