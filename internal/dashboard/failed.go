// The Failed jobs page: GET /failed lists the jobs the agent store has in
// the failed status, newest first, with the evidence that survives the
// round. A failed round's state.json often carries only the exit status
// ("exit status 1") — the command that broke is in the round's own output
// tail, which the store writes next to it (output.txt, bounded by
// agentjob.Summary). This page reads that tail back so a failure can be
// triaged after the fact instead of only on the box.
//
// Read-only, and it renders what is already on disk: nothing here changes
// what the loop records (storing a stderr tail in state.json is a separate,
// larger change — see the improve-loop proposal for it).
package dashboard

import (
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

const (
	// failedShown caps the table: the store can hold hundreds of failed
	// jobs and each row costs one small file read.
	failedShown = 50
	// failedTailBytes is how much of the tail file is kept per row.
	failedTailBytes = 600
	// failedTailLines is how many of the kept bytes are shown.
	failedTailLines = 6
	// failedTailCap bounds a single read: output.txt is written bounded,
	// but the fallback path can hand us a job with no cap on it.
	failedTailCap = 64 << 10
)

// bareExitRe matches the error strings that say nothing on their own —
// the round's process just returned a code.
var bareExitRe = regexp.MustCompile(`^exit status \d+$`)

// failedJobRow is one failed job on the page.
type failedJobRow struct {
	ID         string
	Title      string
	Model      string
	Driver     string
	FinishedAt string
	Duration   string
	Error      string
	Tail       string
	HasTail    bool
	Cause      failedCause
	Age        string // "3d", "6w" — how long the failure has been sitting
}

// failedPage is the render data for GET /failed.
type failedPage struct {
	Rows  []failedJobRow
	Total int // failed jobs in the whole store (before the cap)
	Shown int
	Bare  int // failed jobs whose error is only "exit status N"
	// Recent24/Recent7 count failures finished in the last 24 h / 7 days:
	// the difference between 117 corpses and a loop that is failing now.
	Recent24 int
	Recent7  int
	Err      string

	// Causes is the triage summary: one entry per cause present in the whole
	// store (not just the shown rows), biggest first. Filter is the ?cause=
	// value in effect, empty when the page is unfiltered.
	Causes []failedCauseCount
	Filter string
	// Matched is how many failures carry the ?cause= filter (before the cap),
	// so a filtered page can say "0 of 117" instead of showing an empty table.
	Matched int
	// Stale is how many of the whole pile are older than failedStaleDays —
	// the pile is not one problem, it is this many rounds of the same problem.
	Stale     int
	StaleDays int
}

// failedStaleDays is the age at which a failure counts as "just sitting
// there" on the page's summary line. Nothing is retired automatically; the
// number only tells the reader which part of the pile is worth a decision.
const failedStaleDays = 30

// handleFailedPage renders the Failed jobs page.
func (s *Server) handleFailedPage(w http.ResponseWriter, r *http.Request) {
	page := s.failedPage(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "failed.html", page); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
	}
}

func (s *Server) failedPage(r *http.Request) failedPage {
	page := failedPage{}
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
	var failed []agentjob.Job
	// evidence is the tail per job id, read once: the summary counts and the
	// rows share it, and a failed pile of hundreds would otherwise pay for
	// every output.txt twice.
	evidence := map[string]string{}
	for _, j := range s.filterAgentJobs(jobs, r) {
		if j.Status != agentjob.Failed {
			continue
		}
		if bareExitRe.MatchString(strings.TrimSpace(j.Error)) {
			page.Bare++
		}
		failed = append(failed, j)
	}
	page.Total = len(failed)
	page.Recent24, page.Recent7 = recentFailures(failed)
	page.Causes, page.Stale = failedCauseTally(failed, st, evidence)
	sortFailedJobs(failed)

	page.Filter = strings.TrimSpace(r.URL.Query().Get("cause"))
	now := time.Now()
	page.StaleDays = failedStaleDays

	// A side-task that failed carries no title (spawn_task writes ""), and
	// the row would print a blank line under the id link; jobLabel names the
	// parent job whose tool call it was fixing.
	titles := jobTitles(jobs)
	for _, j := range failed {
		tail, hasTail := failedTail(st, j)
		evidence[j.ID] = tail
		cause := failedCauseOf(j.Error, tail)
		if page.Filter != "" && cause.ID != page.Filter {
			continue
		}
		page.Matched++
		if len(page.Rows) == failedShown {
			break
		}
		page.Rows = append(page.Rows, failedJobRow{
			ID:         j.ID,
			Title:      errorTextForDisplay(jobLabel(j, titles)),
			Model:      j.Model,
			Driver:     j.RanWith,
			FinishedAt: j.FinishedAt,
			Duration:   j.Duration,
			Error:      errorTextForDisplay(strings.TrimSpace(j.Error)),
			Tail:       errorTextForDisplay(tail),
			HasTail:    hasTail,
			Cause:      cause,
			Age:        failedAge(j.FinishedAt, now),
		})
	}
	page.Shown = len(page.Rows)
	return page
}

// failedCauseTally counts the whole failed pile by cause and reports how much
// of it is older than failedStaleDays. The tails are read here (not in the row
// loop) because the counts must cover every failure, not just the shown ones.
func failedCauseTally(failed []agentjob.Job, st *agentjob.Store, evidence map[string]string) ([]failedCauseCount, int) {
	now := time.Now()
	byID := map[string]*failedCauseCount{}
	var order []string
	stale := 0
	for _, j := range failed {
		if t, ok := failedFinished(j); ok && now.Sub(t) > time.Duration(failedStaleDays)*24*time.Hour {
			stale++
		}
		tail, _ := failedTail(st, j)
		evidence[j.ID] = tail
		c := failedCauseOf(j.Error, tail)
		age := failedAge(j.FinishedAt, now)
		e, ok := byID[c.ID]
		if !ok {
			e = &failedCauseCount{failedCause: c}
			byID[c.ID] = e
			order = append(order, c.ID)
		}
		e.N++
		// The oldest failure in the bucket is the one a retirement pass would
		// hit first, so keep the largest age seen.
		if older(age, e.Oldest) {
			e.Oldest = age
		}
	}
	out := make([]failedCauseCount, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].N != out[b].N {
			return out[a].N > out[b].N
		}
		return out[a].Label < out[b].Label
	})
	return out, stale
}

// failedAge renders how long ago finishedAt was, coarse enough to read at a
// glance ("4h", "3d", "6w", "5mo"). Empty when the job never finished a round.
func failedAge(finishedAt string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, finishedAt)
	if err != nil {
		return ""
	}
	d := now.Sub(t)
	if d < 0 {
		return ""
	}
	switch {
	case d < time.Hour:
		return strconv.Itoa(max(int(d/time.Minute), 1)) + "m"
	case d < 24*time.Hour:
		return strconv.Itoa(max(int(d/time.Hour), 1)) + "h"
	case d < 14*24*time.Hour:
		return strconv.Itoa(max(int(d/time.Hour)/24, 1)) + "d"
	case d < 60*24*time.Hour:
		return strconv.Itoa(max(int(d/time.Hour)/24/7, 1)) + "w"
	default:
		return strconv.Itoa(max(int(d/time.Hour)/24/30, 1)) + "mo"
	}
}

// older reports whether a is an older age than b. "" (unknown) is never older.
func older(a, b string) bool {
	if a == "" {
		return false
	}
	if b == "" {
		return true
	}
	return ageSeconds(a) > ageSeconds(b)
}

// ageSeconds parses failedAge's output back to a duration, for ordering.
func ageSeconds(a string) int {
	if a == "" {
		return 0
	}
	n := 0
	for _, r := range a[:len(a)-1] {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	switch a[len(a)-1] {
	case 'm':
		return n * 60
	case 'h':
		return n * 3600
	case 'd':
		return n * 86400
	case 'w':
		return n * 7 * 86400
	case 'o':
		return n * 30 * 86400
	}
	return 0
}

// failedFinished parses a job's finish instant.
func failedFinished(j agentjob.Job) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, j.FinishedAt)
	return t, err == nil
}

// sortFailedJobs puts the newest failure first. A job with no FinishedAt
// (it never started a round) goes last; equal instants fall back to the id
// so the order is stable across reloads.
func sortFailedJobs(jobs []agentjob.Job) {
	key := finishedAt
	sort.SliceStable(jobs, func(a, b int) bool {
		ta, tb := key(jobs[a]), key(jobs[b])
		if !ta.Equal(tb) {
			if ta.IsZero() {
				return false
			}
			if tb.IsZero() {
				return true
			}
			return ta.After(tb)
		}
		return jobs[a].ID < jobs[b].ID
	})
}

// finishedAt parses a job's finished_at, returning the zero time for one
// that never finished or carries a shape this cannot read.
func finishedAt(j agentjob.Job) time.Time {
	t, err := time.Parse(time.RFC3339, j.FinishedAt)
	if err != nil {
		return time.Time{}
	}
	return t
}

// recentFailures counts failures finished within the last 24 h and 7 days,
// read against now. A job with no readable finished_at counts as neither.
func recentFailures(failed []agentjob.Job) (last24, last7 int) {
	now := time.Now()
	for _, j := range failed {
		t := finishedAt(j)
		if t.IsZero() {
			continue
		}
		if now.Sub(t) <= 24*time.Hour {
			last24++
		}
		if now.Sub(t) <= 7*24*time.Hour {
			last7++
		}
	}
	return last24, last7
}

// failedTail returns the last lines of the failed round's output. output.txt
// is the primary source — it is what the runner wrote when the round ended
// — and state.json's summary is the fallback for jobs recorded before
// output.txt existed. Returns ("", false) when neither holds anything.
func failedTail(st *agentjob.Store, j agentjob.Job) (string, bool) {
	if data, err := st.ReadFile(j.ID, "output.txt"); err == nil {
		if tail := tailLines(data); tail != "" {
			return tail, true
		}
	}
	if tail := tailLines([]byte(j.Summary)); tail != "" {
		return tail, true
	}
	return "", false
}

// tailLines keeps the last failedTailBytes of data, then the last
// failedTailLines non-empty lines of that.
func tailLines(data []byte) string {
	if len(data) > failedTailCap {
		data = data[len(data)-failedTailCap:]
	}
	if len(data) > failedTailBytes {
		data = data[len(data)-failedTailBytes:]
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) > failedTailLines {
		lines = lines[len(lines)-failedTailLines:]
	}
	return strings.Join(lines, "\n")
}
