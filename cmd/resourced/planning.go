package main

// The planning window (specs/planner.md): the planner container asks for the
// 4090 at night or when the owner presses the button, and resourced swaps the
// brain for the planner engine. It is a tenant like the others — a voice call
// or a game takes the window from it (AcquireForVoice, AcquireForGame) — with
// one difference: resourced also closes it when the planner stops refreshing
// its marker, so a crashed planner cannot keep the brain off the card.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

const (
	// planningWindowTag marks the planner's window (jarvis-swap out --planning).
	planningWindowTag = "planning"
	// planningHoldFresh is how old the planner's marker may be; it writes one
	// every 20 s.
	planningHoldFresh = 2 * time.Minute
	// The longest window the dashboard's schedule form allows is 8 h.
	planningMaxMinutes     = 480
	planningDefaultMinutes = 240
	// planningPadMin is how long the watchdog's own deadline sits behind the
	// window's, as for voice calls.
	planningPadMin = 30
)

func clampPlanningMinutes(m int) int {
	if m <= 0 {
		return planningDefaultMinutes
	}
	return min(m, planningMaxMinutes)
}

// planningAlive reports whether the planner refreshed its marker recently.
func planningAlive(now time.Time) bool {
	p := os.Getenv("PLANNING_HOLD_FILE")
	if p == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		p = filepath.Join(home, ".local", "state", "jarvis", "planning-hold")
	}
	st, err := os.Stat(p)
	return err == nil && now.Sub(st.ModTime()) < planningHoldFresh
}

// AcquireForPlanning opens the planner's window. It waits for nothing and
// takes nothing from anyone: any open window or running local round refuses
// it, and the planner asks again later. It returns once the brain is out and
// the engine container has started; the planner waits for the model itself, so
// a call or a game is not blocked behind the load.
func (wc *windowController) AcquireForPlanning(ctx context.Context, reason string, minutes int) error {
	mins := clampPlanningMinutes(minutes)
	defer wc.lockSwap()()
	open, forCaps, _, err := wc.swap.State()
	if err != nil {
		return err
	}
	if open {
		if slices.Contains(forCaps, planningWindowTag) && !wc.brainUp(ctx) {
			return nil
		}
		return fmt.Errorf("a window is already open for %v", forCaps)
	}
	if rounds := wc.runningRounds(); len(rounds) > 0 {
		return fmt.Errorf("local round(s) %v are using the brain", rounds)
	}
	if !planningAlive(wc.now()) {
		return errors.New("the planner's marker is stale — the window would close at once")
	}
	if err := wc.swap.OpenPlanning(ctx, reason, time.Duration(mins+planningPadMin)*time.Minute); err != nil {
		return err
	}
	wc.mu.Lock()
	wc.planningUntil = wc.now().Add(time.Duration(mins) * time.Minute)
	wc.mu.Unlock()
	wc.opensTotal.WithLabelValues(planningWindowTag).Inc()
	wc.publish(ctx, queue.WindowEvent("opened", map[string]any{
		"for": []string{planningWindowTag}, "reason": reason, "trigger": planningWindowTag, "minutes": mins,
	}))
	return nil
}

// ReleaseFromPlanning closes the window only when it is the planner's.
func (wc *windowController) ReleaseFromPlanning(ctx context.Context, reason string) error {
	defer wc.lockSwap()()
	open, forCaps, _, err := wc.swap.State()
	if err != nil {
		return err
	}
	if !open || !slices.Contains(forCaps, planningWindowTag) {
		return nil
	}
	if err := wc.swap.Close(ctx, reason); err != nil {
		return err
	}
	wc.closesTotal.WithLabelValues(planningWindowTag).Inc()
	wc.publish(ctx, queue.WindowEvent("closed", map[string]any{"for": forCaps, "reason": reason}))
	now := wc.now()
	wc.mu.Lock()
	wc.planningUntil = time.Time{}
	wc.brainBackAt = now
	wc.last = windowInfo{BrainBackAt: now, Reason: "closed: " + reason, LastTick: now.UTC()}
	wc.mu.Unlock()
	return nil
}

// tickPlanning is the 30 s tick of an open planning window: hold it while the
// planner is alive and inside its time, else bring the brain back.
func (wc *windowController) tickPlanning(ctx context.Context, forCaps []string, openedAt time.Time) {
	now := wc.now()
	wc.mu.Lock()
	until := wc.planningUntil
	wc.mu.Unlock()
	reason := ""
	switch {
	case !planningAlive(now):
		reason = "the planner stopped responding"
	case !until.IsZero() && now.After(until):
		reason = "planning time limit reached"
	}
	if reason != "" {
		wc.log.Warn("window: closing the planning window", "reason", reason)
		if err := wc.ReleaseFromPlanning(ctx, reason); err != nil {
			wc.log.Error("window: planning close failed — retrying next tick", "err", err)
		}
		return
	}
	wc.mu.Lock()
	wc.last = windowInfo{Open: true, For: forCaps, OpenedAt: openedAt,
		Reason: "held for the planner", LastTick: now.UTC()}
	wc.mu.Unlock()
	wc.openGauge.Set(1)
	if !openedAt.IsZero() {
		wc.ageGauge.Set(now.Sub(openedAt).Seconds())
	}
}

// handleWindowPlanningPost is POST /window/planning {"reason","minutes"}: 200
// when the window is open, 409 when something else has the brain or the card.
func (s *service) handleWindowPlanningPost(w http.ResponseWriter, r *http.Request) {
	if s.window == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "window controller disabled (no capability catalog)"})
		return
	}
	var req struct {
		Reason  string `json:"reason"`
		Minutes int    `json:"minutes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad JSON body: " + err.Error()})
		return
	}
	if req.Reason == "" {
		req.Reason = "planning"
	}
	// Not the request's context: a planner that hangs up must not kill
	// jarvis-swap half-way.
	if err := s.window.AcquireForPlanning(context.WithoutCancel(r.Context()), req.Reason, req.Minutes); err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"open": true, "minutes": clampPlanningMinutes(req.Minutes)})
}

// handleWindowPlanningDelete is DELETE /window/planning: the plans are done.
// It answers when the brain is back; another tenant's window is left alone.
func (s *service) handleWindowPlanningDelete(w http.ResponseWriter, r *http.Request) {
	if s.window == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "window controller disabled (no capability catalog)"})
		return
	}
	reason := r.Header.Get("X-Reason")
	if reason == "" {
		reason = "planning done"
	}
	if err := s.window.ReleaseFromPlanning(context.WithoutCancel(r.Context()), reason); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"open": false})
}
