// The Waiting page: GET /waiting lists every job that is not moving, says
// why in words, and offers the way out (POST /api/waiting/resolve). It
// also shows how full the local lane is, because a full lane is why ready
// jobs sit still.
package dashboard

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// waitingRow is one job on the page.
// deadShown is how many killed or failed jobs the page lists.
const deadShown = 25

type waitingRow struct {
	ID, Title, Status, Why, Since string
	Act                           bool // the Resolve buttons apply
	Dead                          bool // killed or failed: revive or investigate
}

type waitingSection struct {
	Title, Help string
	Rows        []waitingRow
	Bulk        bool // offer "requeue all" / "park all"
}

type waitingPage struct {
	Running, Cap, Ready int
	Full                bool
	Questions           []agentjob.Question
	Sections            []waitingSection
	Err                 string
}

func (s *Server) handleWaitingPage(w http.ResponseWriter, r *http.Request) {
	// Buffered like renderPage: a template that fails mid-render must
	// answer a clean 500, never a 200 with a truncated page (the
	// superfluous-WriteHeader log line, 2026-12-21).
	s.renderPage(w, "waiting.html", s.waitingPage(r, time.Now()))
}

func (s *Server) waitingPage(r *http.Request, now time.Time) waitingPage {
	page := waitingPage{}
	st, err := s.openAgentJobStore()
	if err != nil {
		page.Err = "job store: " + err.Error()
		return page
	}
	jobs, err := st.List()
	if err != nil {
		page.Err = "job store: " + err.Error()
		return page
	}
	// The lane numbers count every job; the rows only the viewer's own.
	rounds, err := st.LocalRounds()
	if err != nil {
		page.Err = "job store: " + err.Error()
		return page
	}
	page.Running = len(rounds)
	if page.Cap, err = st.LocalWorkers(0); err != nil {
		page.Err = "job store: " + err.Error()
		return page
	}
	page.Full = page.Running >= page.Cap

	if page.Questions, err = s.openQuestions(r, st); err != nil {
		page.Err = "questions: " + err.Error()
		return page
	}
	asking := make(map[string]bool, len(page.Questions))
	for _, q := range page.Questions {
		asking[q.Job] = true
	}

	status := make(map[string]string, len(jobs))
	for _, j := range jobs {
		status[j.ID] = j.Status
	}
	holding := make(map[string]bool, len(rounds))
	for _, j := range rounds {
		holding[j.ID] = true
	}
	busy := waitingSection{Title: "Using a local worker place",
		Help: "These are working. To stop one, open its job page."}
	idle := waitingSection{Title: "Claimed, not working", Bulk: true,
		Help: "loopd took these and is not working on them right now. They use no worker place."}
	waiting := waitingSection{Title: "Waiting on something",
		Help: "Requeue runs one now, without the results it was waiting for."}
	held := waitingSection{Title: "Parked or blocked",
		Help: "Out of the queue until someone acts."}
	for _, j := range s.filterAgentJobs(jobs, r) {
		if j.Status == agentjob.Ready {
			page.Ready++
		}
		row := waitingRow{ID: j.ID, Title: displayTitle(j.Title, j.ID), Status: j.Status,
			Act: agentjob.Resolvable(j)}
		switch {
		case asking[j.ID]: // shown at the top, with its question
		case holding[j.ID]:
			row.Why, row.Since, row.Act = "running on "+effectiveDriver(j), age(now, j.StartedAt, j.ClaimedAt), false
			busy.Rows = append(busy.Rows, row)
		case j.Status == agentjob.Claimed && j.RanWith == agentjob.DriverLoop:
			row.Why, row.Since = "waiting for loopd's next turn", age(now, j.ClaimedAt)
			idle.Rows = append(idle.Rows, row)
		case j.Status == agentjob.Waiting:
			row.Why, row.Since = waitReason(j, status, now), age(now, j.WaitingSince)
			waiting.Rows = append(waiting.Rows, row)
		case j.Status == agentjob.Parked:
			row.Why = parkReason(j)
			held.Rows = append(held.Rows, row)
		}
	}
	dead := waitingSection{Title: "Killed or failed",
		Help: "The most recent ones. Revive puts a job back in the queue."}
	all := s.filterAgentJobs(jobs, r)
	sort.SliceStable(all, func(a, b int) bool { return all[a].FinishedAt > all[b].FinishedAt })
	for _, j := range all {
		if !agentjob.Revivable(j) || len(dead.Rows) == deadShown {
			continue
		}
		why := j.Error
		if j.Status == agentjob.Skipped {
			why = "killed or skipped"
		}
		dead.Rows = append(dead.Rows, waitingRow{ID: j.ID, Title: displayTitle(j.Title, j.ID),
			Status: j.Status, Why: why, Since: age(now, j.FinishedAt), Dead: true})
	}
	page.Sections = []waitingSection{busy, idle, waiting, held, dead}
	return page
}

// waitReason says what a waiting job is waiting for.
// waitReason words what a waiting job is parked on and when it comes back:
// the blockers it named, the runtime's own wait reason, the yielding round's
// note, and its wake deadline.
//
// The deadline is the half that answers "will this ever move on its own?".
// Store.Yield always sets a future one (invariant 2) and the switchboard's
// timeout pass wakes the job when it passes, but a loopd park (wait_reason
// operation/child/approval/model/user) carries no deadline at all, and the
// timeout pass skips those by design — so a park with none persists until
// something else releases it. Saying so here is cheaper for the owner than
// discovering it from a job that never moves (review-bd2eea97 waited nine
// hours on an operation with no deadline and no recorded reason).
func waitReason(j agentjob.Job, status map[string]string, now time.Time) string {
	var on []string
	for _, id := range j.WaitOn {
		if st := status[id]; st != "" {
			id += " (" + st + ")"
		}
		on = append(on, id)
	}
	parts := make([]string, 0, 4)
	if len(on) > 0 {
		parts = append(parts, "waits for "+strings.Join(on, ", "))
	}
	if r := waitReasonWords(j.WaitReason); r != "" {
		parts = append(parts, r)
	}
	if note := strings.TrimSpace(j.WaitNote); note != "" {
		parts = append(parts, note)
	}
	dl := waitDeadlineWords(j, now)
	if len(parts) == 0 {
		// Nothing recorded at all — still worth saying whether the wait ends.
		parts = append(parts, "no reason recorded", dl)
	} else {
		parts = append(parts, dl)
	}
	return strings.Join(parts, ". ")
}

// waitReasonWords translates the runtime's wait_reason into the same plain
// words as the rest of the line. An unrecognised value is passed through
// rather than dropped, so a new reason shows up here before it is named.
func waitReasonWords(reason string) string {
	switch reason {
	case "":
		return ""
	case agentjob.WaitOperation:
		return "an operation from its last round"
	case agentjob.WaitApproval:
		return "the owner's approval"
	case agentjob.WaitModel:
		return "a suspended model"
	case agentjob.WaitChild:
		return "a child job"
	case agentjob.WaitUser:
		return "the owner's next message"
	default:
		return reason
	}
}

// waitDeadlineWords says when the job is due back. Past its deadline and
// still waiting means the switchboard has not woken it (its timeout pass is
// overdue or not running) — the same condition Store.StalledWaiting reports
// to the picker, shown here where the owner looks.
func waitDeadlineWords(j agentjob.Job, now time.Time) string {
	dl := j.WaitDeadline()
	if dl.IsZero() {
		return "no deadline: it will not time out on its own"
	}
	if d := now.Sub(dl); d >= 0 {
		return "deadline passed " + humanWaitDur(d) + " ago and it has not been woken"
	}
	return "due back in " + humanWaitDur(-now.Sub(dl))
}

// humanWaitDur renders a wait the way the page renders its ages (the same
// buckets as age): minutes under an hour, hours and minutes under two days,
// days above.
func humanWaitDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "under a minute"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func parkReason(j agentjob.Job) string {
	switch {
	case j.DepBlock != "":
		return "blocked by " + j.DepBlock
	case j.HeldReason != "":
		return "held: " + j.HeldReason
	case j.Error != "":
		return j.Error
	}
	return "parked"
}

// askedAgo labels an open question with how long it has been waiting for the
// owner. It is a duration, never a wall time, so no viewer's timezone can
// misread it; the page refreshes every 30s, so it does not go stale.
func askedAgo(stamp string) string {
	if s := age(time.Now(), stamp); s != "" {
		return s + " ago"
	}
	return "just now"
}

// age renders how long ago the first parsable stamp was ("" when none).
func age(now time.Time, stamps ...string) string {
	for _, v := range stamps {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			continue
		}
		d := now.Sub(t)
		switch {
		case d < time.Hour:
			return fmt.Sprintf("%dm", int(d.Minutes()))
		case d < 48*time.Hour:
			return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
		}
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
	return ""
}

// handleWaitingResolve applies one action to the listed jobs. The body
// must be JSON, which a cross-site form cannot send.
func (s *Server) handleWaitingResolve(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "want application/json", http.StatusUnsupportedMediaType)
		return
	}
	var req struct {
		Action string `json:"action"`
		Jobs   []struct {
			ID   string `json:"id"`
			From string `json:"from"`
		} `json:"jobs"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil || len(req.Jobs) == 0 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	st, err := s.openAgentJobStore()
	if err != nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	var failed []string
	for _, j := range req.Jobs {
		var err error
		if req.Action == "investigate" {
			_, err = st.Investigate(j.ID)
		} else {
			err = st.Resolve(j.ID, req.Action, j.From)
		}
		if err != nil {
			if errors.Is(err, agentjob.ErrChanged) {
				err = errors.New("it changed since the page loaded")
			}
			failed = append(failed, j.ID+": "+err.Error())
		}
	}
	code := http.StatusOK
	if len(failed) > 0 {
		code = http.StatusConflict
	}
	respondJSONStatus(w, map[string]any{"done": len(req.Jobs) - len(failed), "failed": failed}, code)
}
