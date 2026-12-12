package dashboard

import (
	"net/http"
	"strconv"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// First-paint page size for unbounded dashboard lists.
const listPageSize = 25

// ListPage is one window over a larger on-disk list. History is not deleted.
type ListPage struct {
	Offset     int
	Limit      int
	Total      int
	Shown      int
	NextOffset int
	HasMore    bool
	Hidden     int
}

func parseOffset(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if n < 0 {
		return 0
	}
	return n
}

func window[T any](all []T, offset, limit int) (page []T, info ListPage) {
	if limit <= 0 {
		limit = listPageSize
	}
	if offset < 0 {
		offset = 0
	}
	total := len(all)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	page = all[offset:end]
	info = ListPage{
		Offset:     offset,
		Limit:      limit,
		Total:      total,
		Shown:      end,
		NextOffset: end,
		HasMore:    end < total,
		Hidden:     total - end,
	}
	return page, info
}

func slimAgentJob(j agentjob.Job) agentjob.Job {
	j.Instructions = ""
	j.Summary = ""
	return j
}

// JobCounts is the at-a-glance tally of the agent job store, shown above the
// recent-jobs table: the queue's live state in one row, so "how much work is
// waiting and how much is broken" does not need the Workers panel or the CLI.
type JobCounts struct {
	Ready   int `json:"ready"`
	Running int `json:"running"`
	Waiting int `json:"waiting"`
	Held    int `json:"held"` // parked + paused
	Failed  int `json:"failed"`
	Done    int `json:"done"`
	Skipped int `json:"skipped"`
}

// Total is the number of jobs the tally covers.
func (c JobCounts) Total() int {
	return c.Ready + c.Running + c.Waiting + c.Held + c.Failed + c.Done + c.Skipped
}

// countAgentJobs tallies the store by status.
func countAgentJobs(jobs []agentjob.Job) JobCounts {
	var c JobCounts
	for _, j := range jobs {
		switch j.Status {
		case agentjob.Ready:
			c.Ready++
		case agentjob.Running, agentjob.Claimed:
			c.Running++
		case agentjob.Waiting:
			c.Waiting++
		case agentjob.Parked, agentjob.Paused:
			c.Held++
		case agentjob.Failed:
			c.Failed++
		case agentjob.Done:
			c.Done++
		case agentjob.Skipped:
			c.Skipped++
		}
	}
	return c
}

func rankAgentStatus(status string) int {
	switch status {
	case agentjob.Running:
		return 0
	case agentjob.Claimed:
		return 1
	case agentjob.Waiting:
		// In flight, parked on external work — above the not-yet-started.
		return 2
	case agentjob.Ready:
		return 3
	case agentjob.Paused:
		return 4
	case agentjob.Failed:
		return 5
	default:
		return 6
	}
}

func orderAgentJobs(jobs []agentjob.Job) []agentjob.Job {
	out := make([]agentjob.Job, len(jobs))
	copy(out, jobs)
	for i := range out {
		out[i] = slimAgentJob(out[i])
	}
	// insertion sort is fine for a few hundred rows
	for i := 1; i < len(out); i++ {
		j := i
		for j > 0 && agentLess(out[j], out[j-1]) {
			out[j], out[j-1] = out[j-1], out[j]
			j--
		}
	}
	return out
}

func agentLess(a, b agentjob.Job) bool {
	ra, rb := rankAgentStatus(a.Status), rankAgentStatus(b.Status)
	if ra != rb {
		return ra < rb
	}
	if a.StartedAt != b.StartedAt {
		return a.StartedAt > b.StartedAt
	}
	return a.ID < b.ID
}
