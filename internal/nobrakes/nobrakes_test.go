package nobrakes

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	mr := miniredis.RunT(t)
	t.Cleanup(func() { mr.Close() })
	return NewFromClient(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
}

func TestGetAutoModeMissingKeyIsOff(t *testing.T) {
	s := newTestStore(t)
	v, err := s.GetAutoMode(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v != AutoModeOff {
		t.Fatalf("missing key = %q, want %q", v, AutoModeOff)
	}
	on, err := s.AutoModeOn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if on {
		t.Error("AutoModeOn with missing key = true, want false")
	}
}

func TestSetAutoModeRoundtrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.SetAutoMode(ctx, true); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetAutoMode(ctx); v != AutoModeOn {
		t.Fatalf("after on: %q", v)
	}
	on, _ := s.AutoModeOn(ctx)
	if !on {
		t.Error("AutoModeOn = false after SetAutoMode(true)")
	}
	if err := s.SetAutoMode(ctx, false); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetAutoMode(ctx); v != AutoModeOff {
		t.Fatalf("after off: %q", v)
	}
}

func TestGetAutoModeCorruptValueIsOff(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.client.Set(ctx, AutoModeKey, "banana", 0).Err(); err != nil {
		t.Fatal(err)
	}
	v, err := s.GetAutoMode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v != AutoModeOff {
		t.Fatalf("corrupt value = %q, want %q", v, AutoModeOff)
	}
}

func TestGetFullAutoMissingKeyIsOff(t *testing.T) {
	s := newTestStore(t)
	v, err := s.GetFullAuto(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v != AutoModeOff {
		t.Fatalf("missing key = %q, want %q", v, AutoModeOff)
	}
	on, err := s.FullAutoOn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if on {
		t.Error("FullAutoOn with missing key = true, want false")
	}
}

func TestSetFullAutoRoundtrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.SetFullAuto(ctx, true); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetFullAuto(ctx); v != AutoModeOn {
		t.Fatalf("after on: %q", v)
	}
	if on, _ := s.FullAutoOn(ctx); !on {
		t.Error("FullAutoOn = false after SetFullAuto(true)")
	}
	if err := s.SetFullAuto(ctx, false); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetFullAuto(ctx); v != AutoModeOff {
		t.Fatalf("after off: %q", v)
	}
	// The two switches are independent: full_auto must not read auto_mode.
	if err := s.SetAutoMode(ctx, true); err != nil {
		t.Fatal(err)
	}
	if on, _ := s.FullAutoOn(ctx); on {
		t.Error("FullAutoOn = true with only auto_mode on — flags must be independent")
	}
	if on, _ := s.AutoModeOn(ctx); !on {
		t.Error("AutoModeOn = false with SetAutoMode(true)")
	}
}

func TestGetFullAutoCorruptValueIsOff(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.client.Set(ctx, FullAutoKey, "banana", 0).Err(); err != nil {
		t.Fatal(err)
	}
	v, err := s.GetFullAuto(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v != AutoModeOff {
		t.Fatalf("corrupt value = %q, want %q", v, AutoModeOff)
	}
}

// GetFullAutoStrict tells "the store says off" from "the store could not be
// read": a corrupt value is an error there, a missing key is still off.
func TestGetFullAutoStrictDistinguishesUnreadable(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	// A missing key: the store has never been set, full auto is off.
	if v, err := s.GetFullAutoStrict(ctx); err != nil || v != AutoModeOff {
		t.Fatalf("missing key = %q, %v; want off, nil", v, err)
	}
	if err := s.client.Set(ctx, FullAutoKey, "on", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if v, err := s.GetFullAutoStrict(ctx); err != nil || v != AutoModeOn {
		t.Fatalf("on = %q, %v", v, err)
	}
	// A corrupt value: not an answer.
	if err := s.client.Set(ctx, FullAutoKey, "banana", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if v, err := s.GetFullAutoStrict(ctx); err == nil {
		t.Fatalf("corrupt value = %q, nil; want an error", v)
	}
}

func TestFullAutoReviewerKey(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	// Missing key reads as "" — no reviewer stored.
	if v, err := s.GetFullAutoReviewer(ctx); err != nil || v != "" {
		t.Fatalf("missing key = %q, %v; want \"\", nil", v, err)
	}
	// Roundtrip: store, read back.
	if err := s.SetFullAutoReviewer(ctx, "sonnet"); err != nil {
		t.Fatal(err)
	}
	if v, err := s.GetFullAutoReviewer(ctx); err != nil || v != "sonnet" {
		t.Fatalf("after set = %q, %v; want \"sonnet\", nil", v, err)
	}
	// "" deletes the key: the flag itself is untouched.
	if err := s.SetFullAutoReviewer(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if v, err := s.GetFullAutoReviewer(ctx); err != nil || v != "" {
		t.Fatalf("after clear = %q, %v; want \"\", nil", v, err)
	}
	if on, _ := s.FullAutoOn(ctx); on {
		t.Error("FullAutoOn = true — clearing the reviewer must not touch the flag")
	}
}

func TestGetKeepGoingMissingKeyIsOff(t *testing.T) {
	s := newTestStore(t)
	v, err := s.GetKeepGoing(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v != AutoModeOff {
		t.Fatalf("missing key = %q, want %q", v, AutoModeOff)
	}
	on, err := s.KeepGoingOn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if on {
		t.Error("KeepGoingOn with missing key = true, want false")
	}
}

func TestSetKeepGoingRoundtrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.SetKeepGoing(ctx, true); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetKeepGoing(ctx); v != AutoModeOn {
		t.Fatalf("after on: %q", v)
	}
	if on, _ := s.KeepGoingOn(ctx); !on {
		t.Error("KeepGoingOn = false after SetKeepGoing(true)")
	}
	if err := s.SetKeepGoing(ctx, false); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetKeepGoing(ctx); v != AutoModeOff {
		t.Fatalf("after off: %q", v)
	}
	// The switch is independent of the execution flags: keep_going must
	// not read full_auto (and vice versa).
	if err := s.SetFullAuto(ctx, true); err != nil {
		t.Fatal(err)
	}
	if on, _ := s.KeepGoingOn(ctx); on {
		t.Error("KeepGoingOn = true with only full_auto on — flags must be independent")
	}
	if on, _ := s.FullAutoOn(ctx); !on {
		t.Error("FullAutoOn = false with SetFullAuto(true)")
	}
}

func TestGetKeepGoingCorruptValueIsOff(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.client.Set(ctx, KeepGoingKey, "banana", 0).Err(); err != nil {
		t.Fatal(err)
	}
	v, err := s.GetKeepGoing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v != AutoModeOff {
		t.Fatalf("corrupt value = %q, want %q", v, AutoModeOff)
	}
}

// TestPauseLeavesKeepGoingUntouched pins the design decision: Pause turns
// off the execution switches (auto_mode, full_auto) but never the failure
// modifier — keep_going is not an execution switch, and with both
// switches off there is no auto failure left for it to change.
func TestPauseLeavesKeepGoingUntouched(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.SetKeepGoing(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFullAuto(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := s.Pause(ctx); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetFullAuto(ctx); v != AutoModeOff {
		t.Fatalf("full_auto = %q after Pause, want off", v)
	}
	if v, _ := s.GetKeepGoing(ctx); v != AutoModeOn {
		t.Fatalf("keep_going = %q after Pause, want on (untouched)", v)
	}
}

func TestNightlyFlag(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if v, err := s.GetNightlyFlag(ctx); err != nil || v != "" {
		t.Fatalf("initial flag = %q, %v; want empty", v, err)
	}
	today := time.Date(2026, 11, 3, 23, 30, 0, 0, time.UTC)
	if due, err := s.NightlyDue(ctx, today); err != nil || !due {
		t.Fatalf("NightlyDue fresh = %v, %v; want true", due, err)
	}
	if err := s.SetNightlyFlag(ctx, "2026-11-03"); err != nil {
		t.Fatal(err)
	}
	// Same day, any time of day (UTC): no longer due — idempotent.
	for _, tt := range []time.Time{
		time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 11, 3, 23, 59, 59, 0, time.UTC),
	} {
		if due, err := s.NightlyDue(ctx, tt); err != nil || due {
			t.Fatalf("NightlyDue(%s) = %v, %v; want false", tt, due, err)
		}
	}
	// Next day is due again.
	if due, err := s.NightlyDue(ctx, time.Date(2026, 11, 4, 2, 0, 0, 0, time.UTC)); err != nil || !due {
		t.Fatalf("NightlyDue next day = %v, %v; want true", due, err)
	}
	// A local (non-UTC) now is normalized to UTC before comparing:
	// 02:30 in UTC+2 is 00:30 UTC the same day.
	if due, err := s.NightlyDue(ctx, time.Date(2026, 11, 3, 2, 30, 0, 0, time.FixedZone("UTC+2", 7200))); err != nil || due {
		t.Fatalf("NightlyDue non-UTC zone = %v, %v; want false (UTC date still 2026-11-03)", due, err)
	}
	// And a local time whose UTC date has already rolled over is due:
	// 23:00 in UTC-1 is 00:00 UTC on the 4th.
	if due, err := s.NightlyDue(ctx, time.Date(2026, 11, 3, 23, 0, 0, 0, time.FixedZone("UTC-1", -3600))); err != nil || !due {
		t.Fatalf("NightlyDue after UTC rollover = %v, %v; want true", due, err)
	}
}

func TestEnsureDefaultsIsIdempotent(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if err := s.EnsureDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.client.Get(ctx, AutoModeKey).Result(); v != AutoModeOff {
		t.Fatalf("auto_mode = %q", v)
	}
	if v, err := s.client.Get(ctx, NightlyFlagKey).Result(); err != nil || v != "" {
		t.Fatalf("nightly_flag = %q, %v", v, err)
	}
	if v, err := s.client.Get(ctx, FullAutoKey).Result(); err != nil || v != AutoModeOff {
		t.Fatalf("full_auto = %q, %v; want %q", v, err, AutoModeOff)
	}
	if v, err := s.client.Get(ctx, KeepGoingKey).Result(); err != nil || v != AutoModeOff {
		t.Fatalf("keep_going = %q, %v; want %q", v, err, AutoModeOff)
	}
	// Operator state must survive a second call.
	if err := s.SetAutoMode(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureDefaults(ctx); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetAutoMode(ctx); v != AutoModeOn {
		t.Fatalf("auto_mode clobbered to %q", v)
	}
}

func TestNewReturnsWorkingStore(t *testing.T) {
	// Regression: New() must hand back a live client — the success path
	// used to close it on the way out, so the first command failed with
	// "client is closed".
	mr := miniredis.RunT(t)
	t.Cleanup(func() { mr.Close() })
	s, err := New("redis://" + mr.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.SetAutoMode(ctx, true); err != nil {
		t.Fatalf("store from New() is unusable: %v", err)
	}
	if v, err := s.GetAutoMode(ctx); err != nil || v != AutoModeOn {
		t.Fatalf("auto_mode via New() = %q, %v; want on", v, err)
	}
}

func TestNewRejectsBadAddr(t *testing.T) {
	if _, err := New("not a url"); err == nil {
		t.Fatal("New(bad addr) = nil error")
	}
	if _, err := New("redis://127.0.0.1:1"); err == nil {
		t.Fatal("New(unreachable) = nil error")
	}
}
