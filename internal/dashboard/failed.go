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
	// failedCauseShown is how many cause rows the breakdown lists; the
	// rest are counted on one line underneath.
	failedCauseShown = 6
	// failedCauseLen caps one cause label, in runes.
	failedCauseLen = 96
)

// noErrorCause is the bucket for a failed job the store recorded no error
// for at all — a round that was killed before it wrote anything.
const noErrorCause = "no error recorded"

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
}

// failedCauseRow is one cause group in the breakdown: how many failures
// share it and when the newest one happened.
type failedCauseRow struct {
	Cause  string
	Count  int
	Newest string // RFC3339 of the newest finished_at in the group, may be ""
}

// failedPage is the render data for GET /failed.
type failedPage struct {
	Rows  []failedJobRow
	Total int // failed jobs in the whole store (before the cap)
	Shown int
	Bare  int // failed jobs whose error is only "exit status N"
	// Causes is the whole store grouped by recorded error, biggest first
	// (failedCauseShown rows, then MoreCauses/MoreJobs on one line).
	Causes     []failedCauseRow
	MoreCauses int // distinct causes past the shown rows
	MoreJobs   int // failed jobs those extra causes hold
	// Recent24/Recent7 count failures finished in the last 24 h / 7 days:
	// the difference between 117 corpses and a loop that is failing now.
	Recent24 int
	Recent7  int
	Err      string
}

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
	page.Causes, page.MoreCauses, page.MoreJobs = failedCauses(failed)
	page.Recent24, page.Recent7 = recentFailures(failed)
	sortFailedJobs(failed)

	for _, j := range failed {
		if len(page.Rows) == failedShown {
			break
		}
		row := failedJobRow{
			ID:         j.ID,
			Title:      j.Title,
			Model:      j.Model,
			Driver:     j.RanWith,
			FinishedAt: j.FinishedAt,
			Duration:   j.Duration,
			Error:      strings.TrimSpace(j.Error),
		}
		row.Tail, row.HasTail = failedTail(st, j)
		page.Rows = append(page.Rows, row)
	}
	page.Shown = len(page.Rows)
	return page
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

// failedCause buckets an error string into the line that names it: the
// first line, whitespace-collapsed and capped at failedCauseLen runes.
// Most of what the store records repeats across jobs ("exit status 1",
// "model gave 3 unusable replies in a row"), so grouping turns a hundred
// rows into a handful of causes. Only the recorded error is read — a bare
// exit status stays its own cause, because what explains it is the tail,
// which is per job and already on the row.
func failedCause(errText string) string {
	s := strings.TrimSpace(errText)
	if s == "" {
		return noErrorCause
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > failedCauseLen {
		s = string(r[:failedCauseLen-1]) + "…"
	}
	return s
}

// failedCauses groups failed jobs by cause, biggest group first. It
// returns the rows to show (at most failedCauseShown) plus how many
// distinct causes and jobs are left off them.
func failedCauses(failed []agentjob.Job) (rows []failedCauseRow, more int, moreJobs int) {
	type group struct {
		count  int
		newest time.Time
	}
	groups := map[string]*group{}
	for _, j := range failed {
		cause := failedCause(j.Error)
		g := groups[cause]
		if g == nil {
			g = &group{}
			groups[cause] = g
		}
		g.count++
		if t := finishedAt(j); t.After(g.newest) {
			g.newest = t
		}
	}
	for cause, g := range groups {
		row := failedCauseRow{Cause: cause, Count: g.count}
		if !g.newest.IsZero() {
			row.Newest = g.newest.Format(time.RFC3339)
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(a, b int) bool {
		if rows[a].Count != rows[b].Count {
			return rows[a].Count > rows[b].Count
		}
		if rows[a].Newest != rows[b].Newest {
			return rows[a].Newest > rows[b].Newest
		}
		return rows[a].Cause < rows[b].Cause
	})
	if len(rows) > failedCauseShown {
		for _, row := range rows[failedCauseShown:] {
			more++
			moreJobs += row.Count
		}
		rows = rows[:failedCauseShown]
	}
	return rows, more, moreJobs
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