// The Parked jobs page: GET /parked lists every job the agent store has in
// the parked status, with the reason it is out of the active queue.
//
// Why the page exists: the queue's live tally folded parked and paused into
// one "held" number with no link, so the largest non-done bucket in the
// store (256 jobs on 2026-12-21) was invisible — you could see the count and
// nothing else without dropping to `jarvis-jobs list parked`, which prints no
// reasons either. Triage of that pile had to be done by hand over the store
// directory (notes/ideas/parked-triage.md, 2026-11-23, and the 2026-12-21
// improve round), and a third of the pile carries no reason at all: the park
// path did not record one. This page makes both facts readable on the box:
// the reason column, and an explicit "no reason recorded" bucket.
//
// Read-only, and it renders what is already on disk. Moving jobs out of the
// pile (retirement pass, refill rule) is a queue-behaviour change and lives
// in the improve proposal, not here.
package dashboard

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

const (
	// parkedShown caps the table: the pile is in the hundreds and each row
	// is one already-loaded job record.
	parkedShown = 100
)

// Park-reason categories, in the order the page counts them. A parked job
// lands in exactly one — the first match wins, so a held job whose dependency
// is also broken reads as held (the owner's pull is the operative reason).
const (
	parkReasonDepBlock = "dep-blocked"
	parkReasonHeld     = "held"
	parkReasonNightly  = "nightly"
	parkReasonPlan     = "plan"
	parkReasonUnrecord = "no reason recorded"
)

// parkedJobRow is one parked job on the page.
type parkedJobRow struct {
	ID         string
	Title      string
	Source     string
	Driver     string
	Class      string
	Created    string // RFC3339 UTC, for the viewer-side timezone render
	Age        string // "12d", "3h" — how long it has been parked-ish
	Reason     string // one of the parkReason* constants
	Detail     string // the recorded reason text (dep id, held reason, summary line)
	DependsOn  int    // length of Spec.DependsOn, 0 when the job stands alone
	Owner      string
	HasSummary bool
}

// parkedPage is the render data for GET /parked.
type parkedPage struct {
	Rows      []parkedJobRow
	Total     int            // parked jobs in the whole store (before the cap)
	Shown     int
	ByReason  map[string]int // reason -> count, whole store
	AgeBuckets [3]int         // <=7d, 8-30d, >30d, whole store
	NoReason  int            // rows whose reason is parkReasonUnrecord
	Err       string
}

// parkedClassify classifies one parked job. The order matters and mirrors how
// the store itself parks: the owner's pull (Held) comes first because
// SweepDeps never moves a held job, so a held job carrying a stale dep_block
// is still waiting on the owner; then the dependency sweep (DepBlock); then
// the two self-clearing kinds — a nightly-tagged job and a plan child parked
// behind its parent.
func parkedClassify(j agentjob.Job) (reason, detail string) {
	if j.Held {
		if r := strings.TrimSpace(j.HeldReason); r != "" {
			return parkReasonHeld, r
		}
		return parkReasonHeld, "pulled out of the queue, no reason given"
	}
	if j.DepBlock != "" {
		return parkReasonDepBlock, j.DepBlock
	}
	if j.HasTag(agentjob.TagNightly) {
		return parkReasonNightly, "nightly-tagged — the nightly gate enqueues it when auto mode is on"
	}
	if j.ParentID != "" || j.RootID != "" {
		return parkReasonPlan, "plan child — parked with its parent"
	}
	if d := strings.TrimSpace(j.WaitReason); d != "" {
		return parkReasonPlan, "wait reason: " + d
	}
	// Nothing recorded. The summary is the last thing the parking round
	// wrote and is often a raw event dump, so it is shown truncated and
	// marked as not-a-reason rather than presented as one.
	if s := strings.TrimSpace(j.Summary); s != "" {
		return parkReasonUnrecord, "last summary (not a reason): " + clipOneLine(s, 160)
	}
	return parkReasonUnrecord, ""
}

// clipOneLine collapses a string to a single line of at most n runes.
func clipOneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// handleParkedPage renders the Parked jobs page.
func (s *Server) handleParkedPage(w http.ResponseWriter, r *http.Request) {
	page := s.parkedPage(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "parked.html", page); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
	}
}

func (s *Server) parkedPage(r *http.Request) parkedPage {
	page := parkedPage{ByReason: map[string]int{}}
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
	now := time.Now().UTC()
	var parked []agentjob.Job
	for _, j := range s.filterAgentJobs(jobs, r) {
		if j.Status != agentjob.Parked {
			continue
		}
		reason, _ := parkedClassify(j)
		page.ByReason[reason]++
		if reason == parkReasonUnrecord {
			page.NoReason++
		}
		aged := now.Sub(j.CreatedAt)
		switch {
		case aged <= 7*24*time.Hour:
			page.AgeBuckets[0]++
		case aged <= 30*24*time.Hour:
			page.AgeBuckets[1]++
		default:
			page.AgeBuckets[2]++
		}
		parked = append(parked, j)
	}
	page.Total = len(parked)
	// Oldest first: the point of the page is to see what has been sitting
	// longest, and a pile nobody retires grows at the top.
	sort.SliceStable(parked, func(a, b int) bool {
		ta, tb := parked[a].CreatedAt, parked[b].CreatedAt
		if !ta.Equal(tb) {
			return ta.Before(tb)
		}
		return parked[a].ID < parked[b].ID
	})

	// Side-tasks parked with their parent carry no title of their own, and
	// the row would print a blank line under the id link; jobLabel names the
	// parent instead. The titles come from the list already loaded above.
	titles := jobTitles(jobs)
	for _, j := range parked {
		if len(page.Rows) == parkedShown {
			break
		}
		reason, detail := parkedClassify(j)
		created := j.CreatedAt.UTC().Format(time.RFC3339)
		row := parkedJobRow{
			ID:        j.ID,
			Title:     jobLabel(j, titles),
			Source:    j.Source,
			Driver:    j.Driver,
			Class:     j.Class,
			Created:   created,
			Age:       humanAge(created, now),
			Reason:    reason,
			Detail:    detail,
			DependsOn: len(j.DependsOn),
			Owner:     j.Owner,
		}
		row.HasSummary = strings.TrimSpace(j.Summary) != ""
		page.Rows = append(page.Rows, row)
	}
	page.Shown = len(page.Rows)
	return page
}