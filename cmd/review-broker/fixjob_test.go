package main

import (
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

func TestFixJob(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open job store: %v", err)
	}
	in := FixInput{PR: 9, Round: 1, Branch: "review/x", Repo: "o/r", Findings: []string{"F1", "F2"}}

	added, err := FileFix(store, in, "claude")
	if err != nil {
		t.Fatalf("FileFix: %v", err)
	}
	if !added {
		t.Fatal("FileFix did not add the job")
	}

	job, err := store.Get("rvfix-9-r1")
	if err != nil {
		t.Fatalf("get fix job: %v", err)
	}
	if job.ID != "rvfix-9-r1" {
		t.Errorf("job id = %q, want rvfix-9-r1", job.ID)
	}
	if job.Branch != "review/x" {
		t.Errorf("branch = %q, want review/x", job.Branch)
	}
	if job.Driver != "claude" {
		t.Errorf("driver = %q, want claude", job.Driver)
	}
	if job.Class != agentjob.ClassBuild {
		t.Errorf("class = %q, want %q", job.Class, agentjob.ClassBuild)
	}
	if job.Priority != 500 {
		t.Errorf("priority = %d, want 500", job.Priority)
	}
	for _, want := range []string{
		"untrusted",
		"must not git apply",
		"review-reply 9 --finding F1 --fixed",
		"review-reply 9 --finding F1 --rejected",
		"Do not merge",
		"Do not put finding text",
	} {
		if !strings.Contains(job.Instructions, want) {
			t.Errorf("instructions do not contain %q:\n%s", want, job.Instructions)
		}
	}

	added, err = FileFix(store, in, "claude")
	if err != nil {
		t.Fatalf("second FileFix: %v", err)
	}
	if added {
		t.Error("second FileFix added a duplicate job")
	}
	jobs, err := store.List()
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobs) != 1 {
		t.Errorf("job count = %d, want 1", len(jobs))
	}
}

func TestFixOpen(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open job store: %v", err)
	}
	in := FixInput{PR: 9, Round: 1, Branch: "review/x", Repo: "o/r", Findings: []string{"F1"}}
	if added, err := FileFix(store, in, "claude"); err != nil || !added {
		t.Fatalf("FileFix: added=%v err=%v", added, err)
	}
	if !FixOpen(store, 9) {
		t.Error("FixOpen is false with an open fix job")
	}

	if err := store.SetStatus("rvfix-9-r1", agentjob.State{Status: agentjob.Done}); err != nil {
		t.Fatalf("mark fix job done: %v", err)
	}
	if FixOpen(store, 9) {
		t.Error("FixOpen is true after the fix job is done")
	}

	other := FixInput{PR: 10, Round: 1, Branch: "review/y", Repo: "o/r", Findings: []string{"F1"}}
	if added, err := FileFix(store, other, "claude"); err != nil || !added {
		t.Fatalf("FileFix for PR 10: added=%v err=%v", added, err)
	}
	if !FixOpen(store, 10) {
		t.Error("FixOpen is false for another PR's open fix job")
	}
	if FixOpen(store, 9) {
		t.Error("FixOpen is true for done PR 9 while PR 10 is open")
	}
}

func TestFixOpenStatusMatrix(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
		want   bool
	}{
		{"ready", agentjob.Ready, true},
		{"parked", agentjob.Parked, true},
		{"waiting", agentjob.Waiting, true},
		{"failed", agentjob.Failed, false},
		{"done", agentjob.Done, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := agentjob.Open(t.TempDir())
			if err != nil {
				t.Fatalf("open job store: %v", err)
			}
			in := FixInput{PR: 21, Round: 1, Branch: "review/status", Repo: "o/r", Findings: []string{"F1"}}
			if added, err := FileFix(store, in, "local"); err != nil || !added {
				t.Fatalf("FileFix: added=%v err=%v", added, err)
			}
			if err := store.SetStatus(FixJobID(in.PR, in.Round), agentjob.State{Status: tc.status}); err != nil {
				t.Fatalf("set status %s: %v", tc.status, err)
			}
			if got := FixOpen(store, in.PR); got != tc.want {
				t.Errorf("FixOpen with status %s = %v, want %v", tc.status, got, tc.want)
			}
		})
	}
}

func TestFixJobRounds(t *testing.T) {
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open job store: %v", err)
	}
	inputs := []FixInput{
		{PR: 41, Round: 1, Branch: "review/rounds", Repo: "o/r", Findings: []string{"F1"}},
		{PR: 41, Round: 2, Branch: "review/rounds", Repo: "o/r", Findings: []string{"F1", "F2"}},
		{PR: 42, Round: 1, Branch: "review/other", Repo: "o/r", Findings: []string{"F1"}},
	}
	for _, in := range inputs {
		if added, err := FileFix(store, in, "local"); err != nil || !added {
			t.Fatalf("FileFix %s: added=%v err=%v", FixJobID(in.PR, in.Round), added, err)
		}
	}
	if added, err := FileFix(store, inputs[0], "local"); err != nil || added {
		t.Fatalf("repeat FileFix: added=%v err=%v, want no duplicate", added, err)
	}

	jobs, err := store.List()
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	got := map[string]bool{}
	for _, job := range jobs {
		if strings.HasPrefix(job.ID, fixPrefix) {
			got[job.ID] = true
		}
	}
	for _, id := range []string{"rvfix-41-r1", "rvfix-41-r2", "rvfix-42-r1"} {
		if !got[id] {
			t.Errorf("missing fix job %s; jobs = %v", id, got)
		}
	}
	if len(got) != len(inputs) {
		t.Errorf("fix job count = %d, want %d: %v", len(got), len(inputs), got)
	}

	if err := store.SetStatus("rvfix-41-r1", agentjob.State{Status: agentjob.Done}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus("rvfix-41-r2", agentjob.State{Status: agentjob.Failed}); err != nil {
		t.Fatal(err)
	}
	if FixOpen(store, 41) {
		t.Error("FixOpen is true after both PR 41 fix rounds are closed")
	}
	if err := store.SetStatus("rvfix-41-r2", agentjob.State{Status: agentjob.Parked}); err != nil {
		t.Fatal(err)
	}
	if !FixOpen(store, 41) {
		t.Error("FixOpen is false with a parked later-round fix job")
	}
	if err := store.SetStatus("rvfix-41-r2", agentjob.State{Status: agentjob.Waiting}); err != nil {
		t.Fatal(err)
	}
	if !FixOpen(store, 41) {
		t.Error("FixOpen is false with a waiting later-round fix job")
	}
}
