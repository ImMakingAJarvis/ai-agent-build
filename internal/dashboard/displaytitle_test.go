package dashboard

import (
	"bytes"
	"strings"
	"testing"
	"text/template"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

func TestDisplayTitle(t *testing.T) {
	tests := []struct {
		name  string
		title string
		id    string
		want  string
	}{
		{"a title wins", "fix the loop", "job-1", "fix the loop"},
		{"an empty title shows the id", "", "loopctl-1-c1", "loopctl-1-c1"},
		{"a blank title shows the id", "   ", "loopctl-1-c1", "loopctl-1-c1"},
		{"no title and no id", "", "", untitled},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := displayTitle(tc.title, tc.id); got != tc.want {
				t.Errorf("displayTitle(%q, %q) = %q, want %q", tc.title, tc.id, got, tc.want)
			}
		})
	}
}

// TestJobLabel: the triage lists never print a blank label. A side-task
// (spawn_task writes "title": "") names the job it was spawned from; a
// side-task of a side-task stops at its immediate parent; a job with neither
// title nor parent falls back to its id.
func TestJobLabel(t *testing.T) {
	titled := agentjob.Job{Spec: agentjob.Spec{ID: "j1", Title: "fix the loop"}}
	child := agentjob.Job{Spec: agentjob.Spec{ID: "j1-c1"}}
	grandchild := agentjob.Job{Spec: agentjob.Spec{ID: "j1-c1-c2"}}
	orphan := agentjob.Job{Spec: agentjob.Spec{ID: "solo"}}
	titles := jobTitles([]agentjob.Job{titled, child, grandchild, orphan})
	child.ParentID = "j1"
	grandchild.ParentID = "j1-c1"

	tests := []struct {
		name string
		job  agentjob.Job
		want string
	}{
		{"a title wins", titled, "fix the loop"},
		{"side-task names its titled parent", child, "side-task of fix the loop"},
		{"one level only: an untitled parent shows its id", grandchild, "side-task of j1-c1"},
		{"a parent the store does not know shows its id", agentjob.Job{
			Spec: agentjob.Spec{ID: "ghost-c1", ParentID: "gone"},
		}, "side-task of gone"},
		{"no title and no parent shows the id", orphan, "solo"},
		{"nothing at all", agentjob.Job{}, untitled},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := jobLabel(tc.job, titles); got != tc.want {
				t.Errorf("jobLabel(%q) = %q, want %q", tc.job.ID, got, tc.want)
			}
		})
	}
}

// TestRecentJobsTitleColumn: the Recent Jobs table on the dashboard names
// each job, not only its id. A finished record carries the title the round
// wrote; a record written before the round finished — the running row — has
// none yet and falls back to the id, so the cell is never blank.
func TestRecentJobsTitleColumn(t *testing.T) {
	tmpl, err := template.New("jobs-section").Funcs(jobLogFuncs()).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	render := func(rec JobRecord) string {
		var out bytes.Buffer
		if err := tmpl.ExecuteTemplate(&out, "recent-job-row", rec); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	titled := render(JobRecord{ID: "job-1", Status: "completed", Title: "fix the flaky gate"})
	if !strings.Contains(titled, "fix the flaky gate") {
		t.Errorf("titled row missing its title:\n%s", titled)
	}
	if !strings.Contains(titled, `href="/jobs/job-1"`) {
		t.Errorf("title is not a link to the job log:\n%s", titled)
	}
	untitled := render(JobRecord{ID: "job-2", Status: "running"})
	if !strings.Contains(untitled, `class="job-title" title=""><a href="/jobs/job-2">job-2</a>`) {
		t.Errorf("a titleless record does not fall back to its id:\n%s", untitled)
	}

	// The header and the row must agree on the column count: the Title column
	// was added between ID and Owner, and the "load more" row spans them all.
	var whole bytes.Buffer
	page := RecentJobsPage{Items: []JobRecord{{ID: "job-1", Status: "completed", Title: "t"}}}
	page.Total = 1
	if err := tmpl.ExecuteTemplate(&whole, "jobs-section", page); err != nil {
		t.Fatalf("render jobs-section: %v", err)
	}
	head, row := strings.Count(whole.String(), "<th>"), strings.Count(titled, "<td")
	if head == 0 {
		t.Fatal("the section rendered no table header at all — the check proved nothing")
	}
	if head != row {
		t.Errorf("header has %d columns, a row renders %d", head, row)
	}
}
