package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// TestParkedClassify covers the reason categories the page counts. A parked
// job lands in exactly one, held beating dep-blocked (the owner's pull is the
// operative reason), and a job the park path left silent reads as "no reason
// recorded" rather than borrowing its summary as a reason.
func TestParkedClassify(t *testing.T) {
	base := agentjob.Job{State: agentjob.State{Status: agentjob.Parked}}

	cases := []struct {
		name   string
		job    agentjob.Job
		reason string
		detail string
	}{
		{"dep blocked", withDep(base, "j0-2:missing"), parkReasonDepBlock, "j0-2:missing"},
		{"held with reason", withHeld(base, "owner pulled it"), parkReasonHeld, "owner pulled it"},
		{"held no reason", withHeld(base, ""), parkReasonHeld, "pulled out of the queue, no reason given"},
		{"held beats dep", withHeld(withDep(base, "a:failed"), "no"), parkReasonHeld, "no"},
		{"nightly", withTag(base), parkReasonNightly, ""},
		{"plan child", func() agentjob.Job { j := base; j.ParentID = "p1"; return j }(), parkReasonPlan, ""},
		{"nothing recorded", base, parkReasonUnrecord, ""},
		{"summary is not a reason", func() agentjob.Job {
			j := base
			j.Summary = "raw\nstream  event {\"type\":\"x\"}"
			return j
		}(), parkReasonUnrecord, `last summary (not a reason): raw stream event {"type":"x"}`},
	}
	for _, tc := range cases {
		got, detail := parkedClassify(tc.job)
		if got != tc.reason {
			t.Errorf("%s: reason = %q, want %q", tc.name, got, tc.reason)
		}
		if tc.detail != "" && detail != tc.detail {
			t.Errorf("%s: detail = %q, want %q", tc.name, detail, tc.detail)
		}
	}
}

func withDep(j agentjob.Job, dep string) agentjob.Job { j.DepBlock = dep; return j }
func withHeld(j agentjob.Job, why string) agentjob.Job {
	j.Held, j.HeldReason = true, why
	return j
}
func withTag(j agentjob.Job) agentjob.Job { j.Tags = []string{agentjob.TagNightly}; return j }

// TestParkedPageOverStore drives the page over a real store: two parked jobs
// (one dep-blocked, one silent) and one running job that must not appear.
func TestParkedPageOverStore(t *testing.T) {
	srv, _ := newImprovementsServer(t)
	st := jobStore(t, srv)
	seed := func(id, title string, age time.Duration, state agentjob.State) {
		t.Helper()
		sp := agentjob.Spec{ID: id, Title: title, Instructions: "x",
			CreatedAt: time.Now().Add(-age).UTC(), Owner: agentjob.DefaultOwner}
		if _, err := st.Ingest(sp); err != nil {
			t.Fatalf("ingest %s: %v", id, err)
		}
		if err := st.SetStatus(id, state); err != nil {
			t.Fatalf("state %s: %v", id, err)
		}
	}
	// A dep-blocked job is seeded the way the sweep leaves it: a real
	// dependency that is skipped. SetStatus runs SweepDeps, which would
	// clear a DepBlock pointing at nothing.
	if _, err := st.Ingest(agentjob.Spec{ID: "p-root", Title: "root", Instructions: "x",
		Owner: agentjob.DefaultOwner}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("p-root", agentjob.State{Status: agentjob.Skipped}); err != nil {
		t.Fatal(err)
	}
	sp := agentjob.Spec{ID: "p-blocked", Title: "blocked one", Instructions: "x",
		CreatedAt: time.Now().Add(-40 * 24 * time.Hour).UTC(), Owner: agentjob.DefaultOwner,
		DependsOn: []string{"p-root"}}
	if _, err := st.Ingest(sp); err != nil {
		t.Fatal(err)
	}
	// Ready, not Parked: the sweep is what parks it and writes the DepBlock.
	if err := st.SetStatus("p-blocked", agentjob.State{Status: agentjob.Ready}); err != nil {
		t.Fatal(err)
	}
	seed("p-silent", "silent one", 2*time.Hour, agentjob.State{Status: agentjob.Parked})
	seed("r-live", "running one", 0, agentjob.State{Status: agentjob.Running})

	page := srv.parkedPage(httptest.NewRequest("GET", "/parked", nil))
	if page.Err != "" {
		t.Fatalf("page error: %s", page.Err)
	}
	if page.Total != 2 {
		t.Fatalf("Total = %d, want 2", page.Total)
	}
	if page.ByReason[parkReasonDepBlock] != 1 || page.ByReason[parkReasonUnrecord] != 1 {
		t.Fatalf("ByReason = %v", page.ByReason)
	}
	if page.NoReason != 1 || page.AgeBuckets[2] != 1 {
		t.Fatalf("NoReason = %d, AgeBuckets = %v", page.NoReason, page.AgeBuckets)
	}
	// Oldest first: the 40-day-old blocked job leads.
	if len(page.Rows) != 2 || page.Rows[0].ID != "p-blocked" {
		t.Fatalf("rows = %+v", page.Rows)
	}

	w := httptest.NewRecorder()
	srv.handleParkedPage(w, httptest.NewRequest("GET", "/parked", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{"Parked jobs", "p-blocked", "p-silent", "no reason recorded", "/jobs/p-blocked"} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(body, "r-live") {
		t.Error("page listed a running job")
	}
}

// TestHeldCountSplitsParked covers the queue tally: the merged "held" number
// is still there for the total, and parked/paused are counted apart.
func TestHeldCountSplitsParked(t *testing.T) {
	c := countAgentJobs([]agentjob.Job{
		{State: agentjob.State{Status: agentjob.Parked}},
		{State: agentjob.State{Status: agentjob.Parked}},
		{State: agentjob.State{Status: agentjob.Paused}},
		{State: agentjob.State{Status: agentjob.Ready}},
	})
	if c.Held != 3 || c.Parked != 2 || c.Paused != 1 {
		t.Fatalf("held=%d parked=%d paused=%d", c.Held, c.Parked, c.Paused)
	}
	if c.Total() != 4 {
		t.Fatalf("Total = %d, want 4 (held must not double count)", c.Total())
	}
}
// TestParkedPageLabelsUntitledSideTask: a side-task parked with its parent
// carries no title, and the row must not print a blank line under the id
// link — it names the parent job instead.
func TestParkedPageLabelsUntitledSideTask(t *testing.T) {
	srv, _ := newImprovementsServer(t)
	st := jobStore(t, srv)
	if _, err := st.Ingest(agentjob.Spec{ID: "side-parent", Title: "the parent job",
		Instructions: "x", Owner: agentjob.DefaultOwner}); err != nil {
		t.Fatal(err)
	}
	// spawn_task's shape: the brief, no title, and the parent it came from.
	if _, err := st.Ingest(agentjob.Spec{ID: "side-child", Instructions: "Fix side-task.",
		ParentID: "side-parent", Owner: agentjob.DefaultOwner}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStatus("side-child", agentjob.State{Status: agentjob.Parked}); err != nil {
		t.Fatal(err)
	}

	page := srv.parkedPage(httptest.NewRequest("GET", "/parked", nil))
	if page.Err != "" {
		t.Fatalf("page error: %s", page.Err)
	}
	if len(page.Rows) != 1 {
		t.Fatalf("rows = %+v, want just the side-task", page.Rows)
	}
	if got, want := page.Rows[0].Title, "side-task of the parent job"; got != want {
		t.Errorf("Title = %q, want %q", got, want)
	}

	w := httptest.NewRecorder()
	srv.handleParkedPage(w, httptest.NewRequest("GET", "/parked", nil))
	if !strings.Contains(w.Body.String(), "side-task of the parent job") {
		t.Errorf("parked page missing the side-task label:\n%s", w.Body.String())
	}
}
