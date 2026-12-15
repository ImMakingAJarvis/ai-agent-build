package errq

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Outcome results, as shown on the dashboard's Errors page.
const (
	OutcomeResumed   = "resumed"   // fix done, the source job is ready again
	OutcomeFailed    = "failed"    // fix failed or was skipped, the source job failed
	OutcomeTimedOut  = "timed out" // the wait ran out, the source job failed
	OutcomeEscalated = "escalated" // the fix failed; the next fixer rung took over
)

// Outcome is how one waiter of a fix job ended.
type Outcome struct {
	Job    string    `json:"job"`
	Result string    `json:"result"`
	Note   string    `json:"note,omitempty"`
	At     time.Time `json:"at"`
}

func (r *Record) addOutcome(job, result, note string) {
	r.Outcomes = append(r.Outcomes, Outcome{Job: job, Result: result, Note: note, At: time.Now().UTC()})
	noticeResolved(job, r.FixID, result, note)
}

// Notify sends one owner notice (Discord DM). The default runs
// `jarvis-discord notify`; it does nothing under `go test` so tests never
// message the owner. Tests of the notices replace it.
var Notify = func(msg string) {
	if testing.Testing() {
		return
	}
	_ = exec.Command("jarvis-discord", "notify", msg).Run()
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 120 {
		s = s[:120] + "…"
	}
	return s
}

// FixerName is the display name of a fixer driver ("opus" → "Opus").
func FixerName(driver string) string {
	if driver == "" {
		return "Local"
	}
	return strings.ToUpper(driver[:1]) + driver[1:]
}

// WaitText renders a wait in minutes: "2 h", "90 min".
func WaitText(min int) string {
	if min >= 60 && min%60 == 0 {
		return fmt.Sprintf("%d h", min/60)
	}
	return fmt.Sprintf("%d min", min)
}

// noticeReported tells the owner a report was filed.
func noticeReported(job, errText, fixID, driver string, minutes int, attached bool) {
	if attached {
		Notify(fmt.Sprintf("error in %s: %s — same error already being fixed (%s), %s waits up to %s",
			job, firstLine(errText), fixID, job, WaitText(minutes)))
		return
	}
	Notify(fmt.Sprintf("error in %s: %s — %s is on it (%s), %s waits up to %s",
		job, firstLine(errText), FixerName(driver), fixID, job, WaitText(minutes)))
}

// noticeResolved tells the owner how a waiting job ended.
func noticeResolved(job, fixID, result, note string) {
	switch result {
	case OutcomeResumed:
		Notify(fmt.Sprintf("error fixed (%s) — %s resumed", fixID, job))
	case OutcomeTimedOut:
		Notify(fmt.Sprintf("error fix %s timed out (%s) — %s failed", fixID, note, job))
	case OutcomeEscalated:
		Notify(fmt.Sprintf("error fix %s did not fix it — %s (%s still waits)", fixID, note, job))
	default:
		Notify(fmt.Sprintf("error fix %s failed: %s — %s failed", fixID, firstLine(note), job))
	}
}
