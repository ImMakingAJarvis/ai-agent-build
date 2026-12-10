// ledger.go: the work ledger — the agent job store as the owner's view of
// what work exists and what became of it (ELR-69: Plane is a view, the job
// store is the source of truth). Three endpoints:
//
//   - GET /ledger            the full page: summary tiles, status bar,
//                            14-day chart, filter + paginated job table
//   - GET /html/ledger-summary  the tiles fragment (main page strip)
//   - GET /api/ledger        the same data as JSON
//
// The job list is cached 10s (Store.List walks every job directory).
package dashboard

import (
	"bytes"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// ledgerStatusOrder is the fixed display order for the status counts.
var ledgerStatusOrder = []string{
	agentjob.Running, agentjob.Claimed, agentjob.Waiting, agentjob.Ready,
	agentjob.Paused, agentjob.Parked, agentjob.Failed, agentjob.Skipped,
	agentjob.Done,
}

// ledgerDays is how many past days the completion chart covers.
const ledgerDays = 14

// ledgerCount is one status and how many jobs hold it.
type ledgerCount struct {
	Status string `json:"status"`
	Count  int    `json:"count"`
	Pct    int    `json:"pct"` // share of the total, for the distribution bar
	Class  string `json:"-"`   // CSS class
}

// ledgerDay is one day of the completion chart.
type ledgerDay struct {
	Day    string `json:"day"` // 2006-01-02 (UTC)
	Done   int    `json:"done"`
	Failed int    `json:"failed"`
}

// ledgerSummary is the headline numbers of the ledger.
type ledgerSummary struct {
	Total      int           `json:"total"`
	InFlight   int           `json:"in_flight"` // running + claimed
	Waiting    int           `json:"waiting"`
	Ready      int           `json:"ready"`
	Parked     int           `json:"parked"`
	DepBlocked int           `json:"dep_blocked"`
	Held       int           `json:"held"`
	Failed     int           `json:"failed"`
	Done       int           `json:"done"`
	Counts     []ledgerCount `json:"counts"`
	Days       []ledgerDay   `json:"days"`
	DayMax     int           `json:"day_max"` // tallest day, for chart scaling
}

// ledgerRow is one job in the ledger table.
type ledgerRow struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Status     string   `json:"status"`
	CSSClass   string   `json:"-"`
	Driver     string   `json:"driver,omitempty"`
	QueueClass string   `json:"class,omitempty"`
	Priority   int      `json:"priority"`
	CreatedAt  string   `json:"created_at,omitempty"`
	StartedAt  string   `json:"started_at,omitempty"`
	FinishedAt string   `json:"finished_at,omitempty"`
	Duration   string   `json:"duration,omitempty"`
	Model      string   `json:"model,omitempty"`
	PRURL      string   `json:"pr_url,omitempty"`
	Error      string   `json:"error,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Held       bool     `json:"held,omitempty"`
	DepBlock   string   `json:"dep_block,omitempty"`
	sortAt     time.Time
}

// ledgerPageData is the body of GET /ledger and GET /api/ledger.
type ledgerPageData struct {
	Summary ledgerSummary `json:"summary"`
	Filter  string        `json:"filter,omitempty"`
	Query   string        `json:"query,omitempty"`
	Items   []ledgerRow   `json:"items"`
	ListPage
}

// ledgerStatusClass maps a job status to its CSS class (shared by the
// tiles, the distribution bar and the table rows).
func ledgerStatusClass(status string) string {
	switch status {
	case agentjob.Running, agentjob.Claimed:
		return "pq-inflight"
	case agentjob.Waiting:
		return "pq-waiting"
	case agentjob.Ready:
		return "pq-ready"
	case agentjob.Paused:
		return "pq-paused"
	case agentjob.Parked:
		return "pq-parked"
	case agentjob.Failed:
		return "pq-failed"
	case agentjob.Skipped:
		return "pq-skipped"
	case agentjob.Done:
		return "pq-done"
	}
	return "pq-total"
}

// ledgerList returns the full job list, cached for 10s (the summary strip
// on the main page refreshes every 5s; Store.List is not free).
func (s *Server) ledgerList() ([]agentjob.Job, error) {
	s.listMu.Lock()
	if s.ledgerCache != nil && time.Since(s.ledgerAt) < 10*time.Second {
		jobs := s.ledgerCache
		s.listMu.Unlock()
		return jobs, nil
	}
	s.listMu.Unlock()
	st, err := s.openAgentJobStore()
	if err != nil {
		return nil, err
	}
	jobs, err := st.List()
	if err != nil {
		return nil, err
	}
	s.listMu.Lock()
	s.ledgerCache, s.ledgerAt = jobs, time.Now()
	s.listMu.Unlock()
	return jobs, nil
}

// computeLedgerSummary aggregates the job list into counts, the 14-day
// done/failed chart and the headline numbers.
func computeLedgerSummary(jobs []agentjob.Job) ledgerSummary {
	out := ledgerSummary{Total: len(jobs)}
	counts := make(map[string]int, len(ledgerStatusOrder))
	today := time.Now().UTC().Truncate(24 * time.Hour)
	for i := ledgerDays - 1; i >= 0; i-- {
		out.Days = append(out.Days, ledgerDay{Day: today.AddDate(0, 0, -i).Format("2006-01-02")})
	}
	dayIndex := make(map[string]int, len(out.Days))
	for i, d := range out.Days {
		dayIndex[d.Day] = i
	}

	for _, j := range jobs {
		counts[j.Status]++
		switch j.Status {
		case agentjob.Done:
			out.Done++
		case agentjob.Failed:
			out.Failed++
		case agentjob.Ready:
			out.Ready++
		case agentjob.Waiting:
			out.Waiting++
		case agentjob.Parked:
			out.Parked++
			if j.DepBlock != "" {
				out.DepBlocked++
			}
			if j.Held {
				out.Held++
			}
		case agentjob.Running, agentjob.Claimed:
			out.InFlight++
		}
		if t, err := time.Parse(time.RFC3339, j.FinishedAt); err == nil {
			if i, ok := dayIndex[t.UTC().Format("2006-01-02")]; ok {
				if j.Status == agentjob.Done {
					out.Days[i].Done++
				} else if j.Status == agentjob.Failed {
					out.Days[i].Failed++
				}
			}
		}
	}

	for _, st := range ledgerStatusOrder {
		if counts[st] == 0 {
			continue
		}
		pct := 0
		if out.Total > 0 {
			pct = counts[st] * 100 / out.Total
		}
		out.Counts = append(out.Counts, ledgerCount{
			Status: st, Count: counts[st], Pct: pct, Class: ledgerStatusClass(st),
		})
	}
	for _, d := range out.Days {
		if n := d.Done + d.Failed; n > out.DayMax {
			out.DayMax = n
		}
	}
	return out
}

// ledgerRowOf converts a stored job to a table row.
func ledgerRowOf(j agentjob.Job) ledgerRow {
	r := ledgerRow{
		ID:         j.ID,
		Title:      j.Title,
		Status:     j.Status,
		CSSClass:   ledgerStatusClass(j.Status),
		Driver:     j.Driver,
		QueueClass: agentjob.EffectiveClass(j.Class, j.Source),
		Priority:   j.Priority,
		CreatedAt:  queueTime(j.CreatedAt.UTC().Format(time.RFC3339)),
		StartedAt:  queueTime(j.StartedAt),
		FinishedAt: queueTime(j.FinishedAt),
		Duration:   j.Duration,
		Model:      j.Model,
		PRURL:      j.PRURL,
		Error:      j.Error,
		Tags:       j.Tags,
		Held:       j.Held,
		DepBlock:   j.DepBlock,
	}
	// Sort key: the most recent activity (finished > started > created).
	r.sortAt = j.CreatedAt
	if t, err := time.Parse(time.RFC3339, j.StartedAt); err == nil && t.After(r.sortAt) {
		r.sortAt = t
	}
	if t, err := time.Parse(time.RFC3339, j.FinishedAt); err == nil && t.After(r.sortAt) {
		r.sortAt = t
	}
	return r
}

// ledgerData builds the page/API payload: the summary over every job plus
// one filtered, paginated window of rows (newest activity first).
func (s *Server) ledgerData(r *http.Request) (ledgerPageData, error) {
	var data ledgerPageData
	jobs, err := s.ledgerList()
	if err != nil {
		return data, err
	}
	data.Summary = computeLedgerSummary(jobs)
	data.Filter = r.URL.Query().Get("status")
	data.Query = strings.TrimSpace(r.URL.Query().Get("q"))

	filter := data.Filter
	if filter != "" {
		known := false
		for _, st := range ledgerStatusOrder {
			if st == filter {
				known = true
				break
			}
		}
		if !known {
			filter = ""
			data.Filter = ""
		}
	}
	q := strings.ToLower(data.Query)

	rows := make([]ledgerRow, 0, len(jobs))
	for _, j := range jobs {
		if filter != "" && j.Status != filter {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(j.ID), q) &&
			!strings.Contains(strings.ToLower(j.Title), q) {
			continue
		}
		rows = append(rows, ledgerRowOf(j))
	}
	sort.SliceStable(rows, func(i, k int) bool {
		if !rows[i].sortAt.Equal(rows[k].sortAt) {
			return rows[i].sortAt.After(rows[k].sortAt)
		}
		return rows[i].ID < rows[k].ID
	})
	data.Items, data.ListPage = window(rows, parseOffset(r), listPageSize)
	return data, nil
}

// handleLedgerPage serves GET /ledger, the work ledger page.
func (s *Server) handleLedgerPage(w http.ResponseWriter, r *http.Request) {
	data, err := s.ledgerData(r)
	if err != nil {
		http.Error(w, "ledger: "+err.Error(), http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "ledger.html", data); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	buf.WriteTo(w)
}

// handleLedgerSummaryHTML renders the tiles fragment for the main page.
func (s *Server) handleLedgerSummaryHTML(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.ledgerList()
	if err != nil {
		http.Error(w, "ledger: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.renderSection(w, "ledger-tiles", computeLedgerSummary(jobs))
}

// handleLedgerAPI serves GET /api/ledger as JSON.
func (s *Server) handleLedgerAPI(w http.ResponseWriter, r *http.Request) {
	data, err := s.ledgerData(r)
	if err != nil {
		http.Error(w, "ledger: "+err.Error(), http.StatusInternalServerError)
		return
	}
	respondJSON(w, data)
}

// ledgerQueryURL rebuilds the current ledger URL with one query parameter
// changed (used by the filter form and the pagination links).
func ledgerQueryURL(filter, query string, offset int) string {
	var b strings.Builder
	b.WriteString("/ledger?")
	b.WriteString("status=" + filter)
	if query != "" {
		b.WriteString("&q=" + query)
	}
	if offset > 0 {
		b.WriteString("&offset=" + strconv.Itoa(offset))
	}
	return b.String()
}