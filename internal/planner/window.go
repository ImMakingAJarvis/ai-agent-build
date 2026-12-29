// Package planner is the night planner (specs/planner.md): it decides when a
// planning window opens, drives the planner model through reading the repo,
// writing a design and filing small task cards, and rejects cards that are
// too vague to build from. cmd/planner wires it to the box.
package planner

import (
	"fmt"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/facts"
)

// Settings is DATA/schedule.json, which the dashboard writes.
type Settings struct {
	Enabled          bool   `json:"enabled"`
	NightStart       string `json:"night_start"` // HH:MM, box-local, before NightEnd
	NightEnd         string `json:"night_end"`
	MaxWindowMinutes int    `json:"max_window_minutes"`
	PlannerModel     string `json:"planner_model"`
}

// DefaultSettings applies when schedule.json is missing or broken.
func DefaultSettings() Settings {
	model, _ := facts.Default().Get("planner.default")
	return Settings{Enabled: true, NightStart: "01:00", NightEnd: "06:00", MaxWindowMinutes: 240, PlannerModel: model}
}

const (
	brainWait    = 30 * time.Minute // for a running brain round to finish
	engineWait   = 40 * time.Minute // for the model to load
	abandonRetry = 10 * time.Minute // after chat or another window came first
	chatQuiet    = 10 * time.Minute // a night or review window needs this long without chat
	maxUnhealthy = 12               // engine probes failed in a row (4 minutes); it restarts itself after a crash
	reviewReason = "reviews"
)

// Phases of a window.
const (
	Idle           = "idle"
	WaitingBrain   = "waiting_brain"
	Opening        = "opening"
	StartingEngine = "starting_engine"
	Running        = "running"
	Closing        = "closing"
)

// State is the controller's memory; it survives a restart.
type State struct {
	Phase            string    `json:"phase"`
	Reason           string    `json:"reason,omitempty"`  // night | button | reviews
	Serving          string    `json:"serving,omitempty"` // reviews | plans
	StartedAt        time.Time `json:"started_at,omitzero"`
	PhaseSince       time.Time `json:"phase_since,omitzero"`
	LastNightAttempt string    `json:"last_night_attempt,omitempty"` // YYYY-MM-DD
	NotBefore        time.Time `json:"not_before,omitzero"`
	ReviewNotBefore  time.Time `json:"review_not_before,omitzero"`
	PlansBefore      int       `json:"plans_before"`
	Outcome          string    `json:"outcome,omitempty"` // done | timeout | preempted | error
	Error            string    `json:"error,omitempty"`
	Note             string    `json:"note,omitempty"`
	unhealthy        int
}

// WindowInfo is what resourced says about the 4090's swap window.
type WindowInfo struct{ Open, Ours bool }

// Record is one line of DATA/history.jsonl.
type Record struct {
	Reason      string  `json:"reason"`
	StartedAt   string  `json:"started_at"`
	EndedAt     string  `json:"ended_at"`
	Minutes     float64 `json:"minutes"`
	PlansBefore int     `json:"plans_before"`
	PlansAfter  int     `json:"plans_after"`
	Outcome     string  `json:"outcome"`
	Error       string  `json:"error"`
}

// Box is everything the controller can see and do. A probe that fails must
// return an error (or true for ChatSince): it then reads as "not safe".
type Box interface {
	Now() time.Time
	Disabled() bool                // the kill switch file
	Pending() int                  // work waiting for the engine, the one in progress included
	Reviews() (ready, batch int)   // ready PRs from queue.json; batch opens a review window by itself
	ReviewCooldown() time.Duration // how long a cut-short review window suppresses another
	BrainRounds() (int, error)     // local rounds on the brain
	ChatSince(t time.Time) bool    // the owner wrote to Jarvis after t
	Window() (WindowInfo, error)   // the open swap window
	RunNow() bool                  // the button was pressed
	ConsumeRunNow()                //
	Hold(on bool)                  // the marker that keeps new rounds away and the window open
	OpenWindow(reason string, minutes int) error
	CloseWindow(reason string) error // returns when the brain is back; no-op when the window is not ours
	EngineReady() bool
	StartPlans()
	StopPlans() // returns when the running plan has stopped
	BrainHealthy() bool
	Notify(msg string)
	Record(Record)
}

// Controller opens a planning window once a night or on the button, and
// always gives the brain back.
type Controller struct {
	Box Box
	St  State
}

// Recover is called once at start: a window left open by a crash is closed
// before anything else.
func (c *Controller) Recover(s Settings) {
	switch c.St.Phase {
	case "", Idle:
		c.St.Phase = Idle
	case WaitingBrain:
		c.idle("")
	default:
		c.fail("the planner restarted during a window")
		c.close(s)
	}
}

// Tick advances one step.
func (c *Controller) Tick(s Settings) {
	off := !s.Enabled || c.Box.Disabled()
	switch c.St.Phase {
	case WaitingBrain:
		c.waitBrain(s, off)
	case StartingEngine:
		c.startEngine(s, off)
	case Running:
		c.run(s, off)
	case Opening, Closing:
		c.close(s)
	default:
		c.wait(s, off)
	}
}

func (c *Controller) wait(s Settings, off bool) {
	c.St.Phase = Idle
	if off {
		c.St.Note = "Planning is off."
		return
	}
	c.St.Note = ""
	now, button := c.Box.Now(), c.Box.RunNow()
	pending := c.Box.Pending()
	ready, batch := c.Box.Reviews()
	if pending == 0 && ready == 0 {
		if button {
			c.Box.ConsumeRunNow()
			c.Box.Notify("planning: nothing to plan")
		}
		return
	}
	if now.Before(c.St.NotBefore) {
		c.St.Note = "Something else needed the box; trying again at " + c.St.NotBefore.Format("15:04") + "."
		return
	}
	reason := "button"
	if !button {
		if ready > 0 && batch > 0 && ready >= batch && !now.Before(c.St.ReviewNotBefore) {
			reason = reviewReason
		} else if InNight(s, now) && c.St.LastNightAttempt != now.Format(time.DateOnly) {
			reason = "night"
		} else {
			return
		}
	}
	c.St = State{Phase: WaitingBrain, Reason: reason, StartedAt: now, PhaseSince: now,
		PlansBefore: pending, LastNightAttempt: c.St.LastNightAttempt, ReviewNotBefore: c.St.ReviewNotBefore}
	c.Box.Hold(true)
	c.waitBrain(s, off)
}

func (c *Controller) waitBrain(s Settings, off bool) {
	now := c.Box.Now()
	if off {
		c.idle("Planning is off.")
		return
	}
	// A press of the button is a decision to stop chat; only a message sent
	// after it counts. Night and review windows need a quiet box first.
	since := c.St.StartedAt
	if c.St.Reason != "button" {
		since = now.Add(-chatQuiet)
	}
	w, err := c.Box.Window()
	switch {
	case c.Box.ChatSince(since):
		c.abandon("someone is chatting")
		return
	case err != nil:
		c.abandon("the swap window state is unreadable")
		return
	case w.Open:
		c.abandon("the 4090 is in use")
		return
	}
	n, err := c.Box.BrainRounds()
	if err != nil || n > 0 {
		c.St.Note = "Waiting for the brain round to finish."
		if now.Sub(c.St.PhaseSince) > brainWait {
			c.markNight(now)
			c.Box.ConsumeRunNow()
			c.Box.Notify("planning: gave up, the brain was busy for 30 minutes")
			c.idle("The brain was busy for 30 minutes.")
		}
		return
	}
	c.St.Note = ""
	c.Box.ConsumeRunNow()
	c.phase(Opening)
	if err := c.Box.OpenWindow("planning ("+c.St.Reason+")", s.MaxWindowMinutes); err != nil {
		c.fail("could not open the window: " + err.Error())
		c.close(s)
		return
	}
	c.phase(StartingEngine)
	c.St.Note = "Loading the planner."
}

func (c *Controller) startEngine(s Settings, off bool) {
	if c.interrupted(s, off) {
		return
	}
	if c.Box.EngineReady() {
		c.phase(Running)
		c.St.Note = ""
		ready, _ := c.Box.Reviews()
		if c.St.Reason != reviewReason && ready == 0 {
			c.St.Serving = "plans"
			c.Box.StartPlans()
		} else {
			c.St.Serving = reviewReason
		}
		return
	}
	if c.Box.Now().Sub(c.St.PhaseSince) > engineWait {
		c.fail("the planner engine did not load in 40 minutes")
		c.close(s)
	}
}

func (c *Controller) run(s Settings, off bool) {
	if c.interrupted(s, off) {
		return
	}
	if c.Box.EngineReady() {
		c.St.unhealthy = 0
	} else if c.St.unhealthy++; c.St.unhealthy >= maxUnhealthy {
		c.fail("the planner engine stopped answering")
		c.close(s)
		return
	}
	if c.St.Serving == reviewReason {
		ready, _ := c.Box.Reviews()
		if ready == 0 {
			if c.St.Reason == reviewReason {
				c.St.Outcome = "done"
				c.close(s)
			} else {
				c.St.Serving = "plans"
				c.Box.StartPlans()
			}
		}
		return
	}
	if c.Box.Pending() == 0 {
		c.St.Outcome = "done"
		c.close(s)
	}
}

// interrupted closes the window when planning must stop now.
func (c *Controller) interrupted(s Settings, off bool) bool {
	w, err := c.Box.Window()
	switch {
	case off:
		c.St.Outcome, c.St.Error = "preempted", "planning was turned off"
	case err == nil && !w.Ours:
		c.St.Outcome, c.St.Error = "preempted", "a call, a game or a time limit took the window"
	case c.Box.ChatSince(c.St.StartedAt):
		c.St.Outcome, c.St.Error = "preempted", "a chat message came in"
	case c.Box.Now().Sub(c.St.StartedAt) > time.Duration(s.MaxWindowMinutes)*time.Minute:
		c.St.Outcome, c.St.Error = "timeout", ""
	default:
		return false
	}
	c.close(s)
	return true
}

// close always runs every step: stop planning, bring the brain back, check it.
func (c *Controller) close(s Settings) {
	c.phase(Closing)
	c.try("stop the plan", func() error { c.Box.StopPlans(); return nil })
	c.try("close the window", func() error { return c.Box.CloseWindow("planning " + c.St.Outcome) })
	// Dropped even when the close failed: resourced closes a window whose
	// marker is stale, and keeps retrying.
	c.try("drop the marker", func() error { c.Box.Hold(false); return nil })
	if w, err := c.Box.Window(); err != nil || !w.Open || w.Ours {
		if !c.Box.BrainHealthy() {
			c.fail("the brain is not healthy after the window")
			c.Box.Notify("planning: THE BRAIN IS NOT BACK after a planning window. resourced and the watchdog keep retrying.")
		}
	}
	now := c.Box.Now()
	if c.St.Outcome == "" {
		c.St.Outcome = "done"
	}
	c.St.Serving = ""
	if c.St.Reason == reviewReason && c.St.Outcome != "done" {
		c.St.ReviewNotBefore = now.Add(c.Box.ReviewCooldown())
	}
	r := Record{Reason: c.St.Reason, StartedAt: c.St.StartedAt.Format(time.RFC3339), EndedAt: now.Format(time.RFC3339),
		Minutes:     float64(int(now.Sub(c.St.StartedAt).Minutes()*10)) / 10,
		PlansBefore: c.St.PlansBefore, PlansAfter: c.Box.Pending(), Outcome: c.St.Outcome, Error: c.St.Error}
	c.Box.Record(r)
	msg := fmt.Sprintf("planning window %s after %.0f min: %d waiting before, %d after", r.Outcome, r.Minutes, r.PlansBefore, r.PlansAfter)
	if r.Error != "" {
		msg += " (" + r.Error + ")"
	}
	c.Box.Notify(msg)
	c.markNight(now)
	c.idle("")
}

func (c *Controller) try(what string, f func() error) {
	defer func() {
		if p := recover(); p != nil {
			c.fail(fmt.Sprintf("%s: %v", what, p))
		}
	}()
	if err := f(); err != nil {
		c.fail(what + ": " + err.Error())
	}
}

func (c *Controller) fail(msg string) {
	if c.St.Error != "" {
		msg = c.St.Error + "; " + msg
	}
	c.St.Outcome, c.St.Error = "error", msg
}

// abandon steps back without using up the night.
func (c *Controller) abandon(why string) {
	c.Box.Notify("planning put off for 10 minutes: " + why)
	c.idle("")
	c.St.NotBefore = c.Box.Now().Add(abandonRetry)
}

// markNight uses up tonight's one try; a button run never does.
func (c *Controller) markNight(now time.Time) {
	if c.St.Reason == "night" {
		c.St.LastNightAttempt = now.Format(time.DateOnly)
	}
}

func (c *Controller) idle(note string) {
	c.Box.Hold(false)
	c.St = State{Phase: Idle, LastNightAttempt: c.St.LastNightAttempt, ReviewNotBefore: c.St.ReviewNotBefore, Note: note}
}

func (c *Controller) phase(p string) { c.St.Phase, c.St.PhaseSince = p, c.Box.Now() }

// InNight reports whether now is inside [NightStart, NightEnd).
func InNight(s Settings, now time.Time) bool {
	hm := now.Format("15:04")
	return hm >= s.NightStart && hm < s.NightEnd
}

// NextNight is when the next night window may open; zero when planning is off
// or the schedule is unreadable.
func NextNight(s Settings, st State, now time.Time) time.Time {
	t, err := time.Parse("15:04", s.NightStart)
	if err != nil || !s.Enabled {
		return time.Time{}
	}
	tried := st.LastNightAttempt == now.Format(time.DateOnly)
	if InNight(s, now) && !tried {
		return now
	}
	next := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location())
	if !next.After(now) || tried {
		next = next.AddDate(0, 0, 1)
	}
	return next
}
