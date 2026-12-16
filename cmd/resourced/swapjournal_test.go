package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// blockingSwap is a SwapRunner whose OpenVoice blocks until released, so
// a test can look at the controller while a swap is in flight.
type blockingSwap struct {
	fakeSwap
	started chan struct{}
	release chan struct{}
}

func (b *blockingSwap) OpenVoice(ctx context.Context, reason, engine string, maintain time.Duration) error {
	close(b.started)
	<-b.release
	return b.fakeSwap.OpenVoice(ctx, reason, engine, maintain)
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// While `out --voice` runs, GET /state says swap.busy with the op and
// the journal file exists; once it returns, both are gone.
func TestSwapStatusBusyDuringSwap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "swap-inflight.json")
	b := &blockingSwap{started: make(chan struct{}), release: make(chan struct{})}
	w := &world{}
	wc := newTestWindowController(t, newJournaledSwap(b, path, quietLog()), w, nil)

	if st := wc.SwapStatus(); st.Busy {
		t.Fatalf("idle controller reports busy: %+v", st)
	}
	done := make(chan error, 1)
	go func() { done <- wc.AcquireForVoice(context.Background(), "voice call session", "nathan", 60) }()
	<-b.started

	st := wc.SwapStatus()
	if !st.Busy || st.Op != "out --voice" || st.Since.IsZero() {
		t.Fatalf("mid-swap status: %+v", st)
	}
	var e swapJournalEntry
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &e) != nil || e.Op != "out --voice" || e.PID != os.Getpid() {
		t.Fatalf("journal mid-swap: %v %s", err, raw)
	}
	svc := &service{ledger: w.ledger, window: wc}
	rec := httptest.NewRecorder()
	svc.handleState(rec, httptest.NewRequest("GET", "/state", nil))
	if !strings.Contains(rec.Body.String(), `"swap":{"busy":true,"op":"out --voice"`) {
		t.Fatalf("GET /state lacks swap.busy: %s", rec.Body.String())
	}

	close(b.release)
	if err := <-done; err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if st := wc.SwapStatus(); st.Busy || st.Op != "" {
		t.Fatalf("after swap: %+v", st)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("journal left after a finished swap: %v", err)
	}
}

// A failed swap is not an interrupted one: the journal is removed too.
func TestSwapJournalClearedOnFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "swap-inflight.json")
	f := &fakeSwap{failOpenVoice: os.ErrPermission}
	j := newJournaledSwap(f, path, quietLog())
	if err := j.OpenVoice(context.Background(), "x", "", time.Hour); err == nil {
		t.Fatal("want the inner error")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("journal left after a failed swap: %v", err)
	}
	if _, _, ok := j.InFlight(); ok {
		t.Fatal("in flight after return")
	}
}

// Incident 2026-12-14: resourced was killed mid `out --voice`. The next
// process finds the journal and runs `jarvis-swap in` before ticking.
func TestRecoverInterruptedSwapRunsIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "swap-inflight.json")
	os.WriteFile(path, []byte(`{"op":"out --voice","reason":"voice call session","pid":4242,"started_at":"2026-12-14T16:44:29Z"}`), 0o644)
	f := &fakeSwap{open: true, forCaps: []string{"voice"}, openedAt: time.Now()}
	wc := newTestWindowController(t, newJournaledSwap(f, path, quietLog()), &world{}, nil)

	ran, err := wc.recoverInterruptedSwap(context.Background())
	if !ran || err != nil {
		t.Fatalf("ran %v err %v", ran, err)
	}
	if f.closeCalls != 1 || !strings.Contains(f.lastClose, "out --voice") || f.open {
		t.Fatalf("want one `in` naming the interrupted op: calls %d reason %q open %v", f.closeCalls, f.lastClose, f.open)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("journal left after recovery: %v", err)
	}
	if wc.SwapStatus().Busy {
		t.Fatal("busy after recovery")
	}
	// A second start finds nothing to recover.
	if ran, _ := wc.recoverInterruptedSwap(context.Background()); ran || f.closeCalls != 1 {
		t.Fatalf("second recovery ran: %v calls %d", ran, f.closeCalls)
	}
}

// A clean start (no journal) touches nothing — not even an open window
// a game or a call legitimately holds.
func TestRecoverNoJournalIsNoop(t *testing.T) {
	f := &fakeSwap{open: true, forCaps: []string{"game"}, openedAt: time.Now()}
	wc := newTestWindowController(t, newJournaledSwap(f, filepath.Join(t.TempDir(), "none.json"), quietLog()), &world{}, nil)
	if ran, err := wc.recoverInterruptedSwap(context.Background()); ran || err != nil || f.closeCalls != 0 {
		t.Fatalf("ran %v err %v closes %d", ran, err, f.closeCalls)
	}
}

// A corrupt journal still means "something was running": recover.
func TestRecoverCorruptJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "swap-inflight.json")
	os.WriteFile(path, []byte(`{"op":`), 0o644)
	f := &fakeSwap{open: true, forCaps: []string{"voice"}}
	wc := newTestWindowController(t, newJournaledSwap(f, path, quietLog()), &world{}, nil)
	if ran, err := wc.recoverInterruptedSwap(context.Background()); !ran || err != nil || f.closeCalls != 1 {
		t.Fatalf("ran %v err %v closes %d", ran, err, f.closeCalls)
	}
}

// swapMu held by any swap section (e.g. the voice path's yield wait)
// reads busy even when no jarvis-swap runs at that instant.
func TestSwapStatusBusyWhileMutexHeld(t *testing.T) {
	wc := newTestWindowController(t, newJournaledSwap(&fakeSwap{}, "", quietLog()), &world{}, nil)
	unlock := wc.lockSwap()
	if !wc.SwapStatus().Busy {
		t.Fatal("not busy under swapMu")
	}
	unlock()
	if wc.SwapStatus().Busy {
		t.Fatal("busy after unlock")
	}
}

// A swap killed by a signal (systemd stopping the unit's cgroup) or cut
// by a cancelled context keeps its journal: the next start recovers it.
func TestSwapJournalKeptWhenInterrupted(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		cancel bool
	}{
		"signal":    {err: fmt.Errorf("%w: signal: terminated", errSwapKilled)},
		"cancelled": {err: errors.New("exit status 1"), cancel: true},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "swap-inflight.json")
			j := newJournaledSwap(&fakeSwap{failOpenVoice: c.err}, path, quietLog())
			ctx, cancel := context.WithCancel(context.Background())
			if c.cancel {
				cancel()
			}
			defer cancel()
			j.OpenVoice(ctx, "voice call session", "", time.Hour)
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("journal gone after an interrupted swap: %v", err)
			}
			if _, _, ok := j.InFlight(); ok {
				t.Fatal("still in flight in memory")
			}
		})
	}
}

// The real runner tags a child killed by a signal with errSwapKilled.
func TestShellRunnerTagsSignalKill(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "swap")
	os.WriteFile(script, []byte("#!/bin/sh\nkill -TERM $$\n"), 0o755)
	r := newShellSwapRunner(script, filepath.Join(dir, "state.json"), time.Minute, quietLog())
	err := r.Close(context.Background(), "x")
	if !errors.Is(err, errSwapKilled) {
		t.Fatalf("want errSwapKilled, got %v", err)
	}
	os.WriteFile(script, []byte("#!/bin/sh\nexit 3\n"), 0o755)
	if err := r.Close(context.Background(), "x"); err == nil || errors.Is(err, errSwapKilled) {
		t.Fatalf("a plain failure is not a kill: %v", err)
	}
}
