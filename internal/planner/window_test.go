package planner

import (
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeBox struct {
	now       time.Time
	disabled  bool
	pending   int
	reviews   int
	batch     int
	cooldown  time.Duration
	rounds    int
	roundsErr error
	chatAt    time.Time
	win       WindowInfo
	button    bool
	hold      bool
	openErr   error
	closeErr  error
	ready     bool
	planning  bool
	stopPanic bool
	brainDown bool
	calls     []string
	notes     []string
	records   []Record
}

func (f *fakeBox) Now() time.Time                { return f.now }
func (f *fakeBox) Disabled() bool                { return f.disabled }
func (f *fakeBox) Pending() int                  { return f.pending }
func (f *fakeBox) Reviews() (int, int)           { return f.reviews, f.batch }
func (f *fakeBox) ReviewCooldown() time.Duration { return f.cooldown }
func (f *fakeBox) BrainRounds() (int, error)     { return f.rounds, f.roundsErr }
func (f *fakeBox) ChatSince(t time.Time) bool    { return f.chatAt.After(t) }
func (f *fakeBox) Window() (WindowInfo, error)   { return f.win, nil }
func (f *fakeBox) RunNow() bool                  { return f.button }
func (f *fakeBox) ConsumeRunNow()                { f.button = false }
func (f *fakeBox) Hold(on bool)                  { f.hold = on }
func (f *fakeBox) OpenWindow(string, int) error {
	f.calls = append(f.calls, "open")
	if f.openErr == nil {
		f.win = WindowInfo{true, true}
	}
	return f.openErr
}
func (f *fakeBox) CloseWindow(string) error {
	f.calls = append(f.calls, "close")
	if f.closeErr == nil && f.win.Ours {
		f.win = WindowInfo{}
	}
	return f.closeErr
}
func (f *fakeBox) EngineReady() bool { return f.ready }
func (f *fakeBox) StartPlans()       { f.planning = true }
func (f *fakeBox) StopPlans() {
	f.calls = append(f.calls, "stop")
	f.planning = false
	if f.stopPanic {
		panic("boom")
	}
}
func (f *fakeBox) BrainHealthy() bool { return !f.brainDown }
func (f *fakeBox) Notify(m string)    { f.notes = append(f.notes, m) }
func (f *fakeBox) Record(r Record)    { f.records = append(f.records, r) }

var night = time.Date(2026, 12, 23, 1, 5, 0, 0, time.UTC)

func newTest(now time.Time) (*Controller, *fakeBox) {
	f := &fakeBox{now: now, pending: 1, ready: true}
	return &Controller{Box: f}, f
}

func tick(c *Controller, f *fakeBox, n int) {
	for range n {
		c.Tick(DefaultSettings())
		f.now = f.now.Add(20 * time.Second)
	}
}

func TestNightRunsOncePerNight(t *testing.T) {
	c, f := newTest(night)
	tick(c, f, 2)
	if c.St.Phase != Running || !f.planning || !f.hold {
		t.Fatalf("phase %s planning %v hold %v", c.St.Phase, f.planning, f.hold)
	}
	f.pending = 0
	tick(c, f, 1)
	if c.St.Phase != Idle || f.win.Open || f.hold || len(f.records) != 1 || f.records[0].Outcome != "done" {
		t.Fatalf("not closed cleanly: %+v %+v", c.St, f.records)
	}
	f.pending = 1
	tick(c, f, 10)
	if len(f.records) != 1 || c.St.Phase != Idle {
		t.Fatal("a second window opened the same night")
	}
	f.now = night.AddDate(0, 0, 1)
	tick(c, f, 1)
	if c.St.Phase == Idle {
		t.Fatal("no window the next night")
	}
}

func TestDayNeedsTheButton(t *testing.T) {
	c, f := newTest(night.Add(12 * time.Hour))
	tick(c, f, 3)
	if len(f.calls) != 0 {
		t.Fatal("opened by day without the button")
	}
	f.button = true
	f.chatAt = f.now.Add(-time.Minute) // chatting before the press does not matter
	tick(c, f, 2)
	if c.St.Phase != Running || f.button {
		t.Fatalf("phase %s button %v", c.St.Phase, f.button)
	}
	f.pending = 0
	tick(c, f, 1)
	if c.St.LastNightAttempt != "" {
		t.Fatal("a button run used up the night")
	}
}

func TestButtonWithNothingToPlan(t *testing.T) {
	c, f := newTest(night)
	f.pending, f.button = 0, true
	tick(c, f, 1)
	if len(f.calls) != 0 || f.button || !strings.Contains(strings.Join(f.notes, ""), "nothing to plan") {
		t.Fatalf("calls %v button %v notes %v", f.calls, f.button, f.notes)
	}
}

func TestChatOrAnotherWindowPutsTheNightOff(t *testing.T) {
	for name, set := range map[string]func(*fakeBox){
		"chat":   func(f *fakeBox) { f.chatAt = f.now.Add(-time.Minute) },
		"window": func(f *fakeBox) { f.win = WindowInfo{Open: true} },
	} {
		t.Run(name, func(t *testing.T) {
			c, f := newTest(night)
			set(f)
			tick(c, f, 5)
			if len(f.calls) != 0 || c.St.LastNightAttempt != "" || f.hold || len(f.notes) != 1 {
				t.Fatalf("calls %v state %+v notes %v", f.calls, c.St, f.notes)
			}
			f.now, f.win = f.now.Add(15*time.Minute), WindowInfo{}
			tick(c, f, 1)
			if c.St.Phase != StartingEngine {
				t.Fatalf("no retry after 10 minutes: %s", c.St.Phase)
			}
		})
	}
}

func TestWaitsForTheBrainThenGivesUp(t *testing.T) {
	c, f := newTest(night)
	f.roundsErr = errors.New("probe timed out") // reads as busy
	tick(c, f, 5)
	if c.St.Phase != WaitingBrain || len(f.calls) != 0 {
		t.Fatalf("phase %s calls %v", c.St.Phase, f.calls)
	}
	f.now = f.now.Add(31 * time.Minute)
	tick(c, f, 2)
	if c.St.Phase != Idle || c.St.LastNightAttempt == "" || f.hold {
		t.Fatalf("%+v", c.St)
	}
}

func TestEveryInterruptionRestoresTheBrain(t *testing.T) {
	for name, tc := range map[string]struct {
		do   func(*fakeBox)
		want string
	}{
		"chat":     {func(f *fakeBox) { f.chatAt = f.now }, "preempted"},
		"voice":    {func(f *fakeBox) { f.win = WindowInfo{Open: true} }, "preempted"},
		"disabled": {func(f *fakeBox) { f.disabled = true }, "preempted"},
		"timeout":  {func(f *fakeBox) { f.now = f.now.Add(241 * time.Minute) }, "timeout"},
		"engine":   {func(f *fakeBox) { f.ready = false }, "error"},
	} {
		t.Run(name, func(t *testing.T) {
			c, f := newTest(night)
			tick(c, f, 2)
			tc.do(f)
			tick(c, f, maxUnhealthy)
			if len(f.records) != 1 || f.records[0].Outcome != tc.want || f.planning || f.hold {
				t.Fatalf("records %+v planning %v hold %v", f.records, f.planning, f.hold)
			}
			if got := strings.Join(f.calls, " "); got != "open stop close" {
				t.Fatalf("calls %q", got)
			}
		})
	}
}

func TestFailuresStillClose(t *testing.T) {
	c, f := newTest(night)
	f.openErr = errors.New("409")
	tick(c, f, 1)
	if c.St.Phase != Idle || f.records[0].Outcome != "error" || f.calls[len(f.calls)-1] != "close" {
		t.Fatalf("open failure: %+v %v", f.records, f.calls)
	}

	c, f = newTest(night)
	f.ready = false
	tick(c, f, 1)
	f.now = f.now.Add(41 * time.Minute)
	tick(c, f, 1)
	if f.win.Open || !strings.Contains(f.records[0].Error, "did not load") {
		t.Fatalf("engine load failure: %+v", f.records)
	}

	c, f = newTest(night)
	tick(c, f, 2)
	f.stopPanic, f.brainDown, f.pending = true, true, 0
	tick(c, f, 1)
	if f.win.Open || f.hold || !strings.Contains(strings.Join(f.notes, ""), "NOT BACK") {
		t.Fatalf("a failing step skipped the rest: %+v %v", f.win, f.notes)
	}
}

func TestRecoverClosesAWindowLeftOpen(t *testing.T) {
	c, f := newTest(night)
	c.St = State{Phase: Running, Reason: "night", StartedAt: night.Add(-time.Hour)}
	f.win = WindowInfo{true, true}
	c.Recover(DefaultSettings())
	if f.win.Open || c.St.Phase != Idle || c.St.LastNightAttempt == "" {
		t.Fatalf("%+v %+v", f.win, c.St)
	}
}

func TestReviewsOpenWindow(t *testing.T) {
	c, f := newTest(night.Add(12 * time.Hour))
	f.pending, f.reviews, f.batch, f.cooldown = 0, 9, 10, 60*time.Minute
	tick(c, f, 3)
	if len(f.calls) != 0 {
		t.Fatal("opened below the review batch")
	}
	f.reviews = 10
	tick(c, f, 2) // open the window, then start the engine
	if c.St.Phase != Running || c.St.Reason != reviewReason || c.St.Serving != reviewReason || f.planning {
		t.Fatalf("phase %s reason %s serving %s planning %v", c.St.Phase, c.St.Reason, c.St.Serving, f.planning)
	}
	f.reviews = 0
	tick(c, f, 1)
	if c.St.Phase != Idle || f.win.Open || len(f.records) != 1 || f.records[0].Outcome != "done" || f.planning {
		t.Fatalf("not closed cleanly: %+v %+v planning %v", c.St, f.records, f.planning)
	}
}

func TestReviewsAtNight(t *testing.T) {
	c, f := newTest(night)
	f.pending, f.reviews, f.batch = 0, 1, 10
	tick(c, f, 2)
	if c.St.Phase != Running || c.St.Reason != "night" || c.St.Serving != reviewReason || f.planning {
		t.Fatalf("phase %s reason %s serving %s planning %v", c.St.Phase, c.St.Reason, c.St.Serving, f.planning)
	}
	f.reviews = 0
	tick(c, f, 1)
	if c.St.Serving != "plans" || !f.planning {
		t.Fatalf("did not start plans after reviews drained: serving %s planning %v", c.St.Serving, f.planning)
	}
	f.pending = 0
	tick(c, f, 1)
	if c.St.Phase != Idle || len(f.records) != 1 || f.records[0].Outcome != "done" {
		t.Fatalf("not closed cleanly: %+v %+v", c.St, f.records)
	}
}

func TestReviewCooldown(t *testing.T) {
	c, f := newTest(night.Add(12 * time.Hour))
	f.pending, f.reviews, f.batch, f.cooldown = 0, 10, 10, 60*time.Minute
	tick(c, f, 2)
	if c.St.Phase != Running {
		t.Fatalf("phase %s", c.St.Phase)
	}
	f.chatAt = f.now
	tick(c, f, 1)
	if c.St.Phase != Idle || c.St.ReviewNotBefore.IsZero() || len(f.records) != 1 || f.records[0].Outcome != "preempted" {
		t.Fatalf("preemption did not set cooldown: %+v %+v", c.St, f.records)
	}
	calls := len(f.calls)
	tick(c, f, 3)
	if len(f.calls) != calls {
		t.Fatal("opened again during review cooldown")
	}
	f.now = f.now.Add(61 * time.Minute)
	tick(c, f, 1)
	if len(f.calls) == calls || c.St.Phase != StartingEngine || c.St.Reason != reviewReason {
		t.Fatalf("did not reopen after cooldown: phase %s calls %v", c.St.Phase, f.calls)
	}
}

func TestNextNight(t *testing.T) {
	s := DefaultSettings()
	noon := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	if got := NextNight(s, State{}, noon); got != time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC) {
		t.Fatal(got)
	}
	if got := NextNight(s, State{LastNightAttempt: "2026-12-23"}, night); got != time.Date(2026, 12, 24, 1, 0, 0, 0, time.UTC) {
		t.Fatal(got)
	}
}
