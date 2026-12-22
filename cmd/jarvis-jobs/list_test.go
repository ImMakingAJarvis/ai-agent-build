package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

func seedJobs(t *testing.T, s *agentjob.Store, id, status string) {
	t.Helper()
	if err := cmdAdd(s, []string{"-id", id, "-title", "T " + id}, strings.NewReader("do it")); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus(id, agentjob.State{Status: status}); err != nil {
		t.Fatal(err)
	}
}

func TestCmdListFilterAndSummary(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedJobs(t, s, "a", agentjob.Ready)
	seedJobs(t, s, "b", agentjob.Failed)
	seedJobs(t, s, "c", agentjob.Done)

	var all bytes.Buffer
	if err := cmdList(s, nil, &all); err != nil {
		t.Fatal(err)
	}
	got := all.String()
	for _, id := range []string{"a", "b", "c"} {
		if !strings.Contains(got, id) {
			t.Errorf("unfiltered list missing %s:\n%s", id, got)
		}
	}
	if !strings.Contains(got, "# 3 jobs: 1 ready, 1 done, 1 failed") {
		t.Errorf("unfiltered summary wrong:\n%s", got)
	}

	var failed bytes.Buffer
	if err := cmdList(s, []string{"failed"}, &failed); err != nil {
		t.Fatal(err)
	}
	got = failed.String()
	if !strings.Contains(got, "failed     b") {
		t.Errorf("failed filter did not show b:\n%s", got)
	}
	if strings.Contains(got, " a ") || strings.Contains(got, " c ") {
		t.Errorf("failed filter leaked other jobs:\n%s", got)
	}
	// The summary still reports the unfiltered totals.
	if !strings.Contains(got, "# 3 jobs:") {
		t.Errorf("filtered summary lost totals:\n%s", got)
	}

	var none bytes.Buffer
	if err := cmdList(s, []string{"paused"}, &none); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(none.String(), "# 3 jobs:") {
		t.Errorf("empty filter result should keep summary:\n%s", none.String())
	}
}

// TestCmdListDepBlockedFilter covers the virtual dep-blocked status: the
// summary counts parked jobs the dependency sweep left out of the queue with
// DepBlock set, and `list dep-blocked` used to print no rows for that number.
func TestCmdListDepBlockedFilter(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedJobs(t, s, "plain-parked", agentjob.Parked)
	seedJobs(t, s, "ready", agentjob.Ready)
	// A job waiting on a dependency the sweep knows is dead: SweepDeps (run
	// by cmdList itself) parks it with DepBlock set.
	seedJobs(t, s, "root", agentjob.Failed)
	if err := cmdAdd(s, []string{"-id", "dep-parked", "-title", "T dep-parked",
		"-depends", "root"}, strings.NewReader("do it")); err != nil {
		t.Fatal(err)
	}

	var dep bytes.Buffer
	if err := cmdList(s, []string{"dep-blocked"}, &dep); err != nil {
		t.Fatal(err)
	}
	got := dep.String()
	if !strings.Contains(got, "dep-parked") || !strings.Contains(got, "[dep-blocked: root:") {
		t.Errorf("dep-blocked filter missed the blocked job:\n%s", got)
	}
	// Only the row lines are checked: the summary line legitimately
	// repeats other status names and the blocking root's id.
	for _, line := range strings.Split(strings.TrimRight(got, "\n"), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		for _, id := range []string{"plain-parked", "ready", "root "} {
			if strings.Contains(line, id) {
				t.Errorf("dep-blocked filter leaked %s:\n%s", id, got)
			}
		}
	}
	// The summary is unchanged and agrees with the rows.
	if !strings.Contains(got, "1 dep-blocked") {
		t.Errorf("summary lost the dep-blocked total:\n%s", got)
	}

	// A parked filter still shows every parked job, blocked or not.
	var parked bytes.Buffer
	if err := cmdList(s, []string{"parked"}, &parked); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"dep-parked", "plain-parked"} {
		if !strings.Contains(parked.String(), id) {
			t.Errorf("parked filter missing %s:\n%s", id, parked.String())
		}
	}

	// A store with nothing blocked: the filter prints only the summary.
	e, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	seedJobs(t, e, "solo", agentjob.Ready)
	var empty bytes.Buffer
	if err := cmdList(e, []string{"dep-blocked"}, &empty); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(strings.TrimRight(empty.String(), "\n"), "\n"); lines != 0 {
		t.Errorf("dep-blocked filter printed rows for an unblocked store:\n%s", empty.String())
	}
}

// TestCmdListStateFlag covers `list -state STATUS`: the flag form of the
// status filter (the positional `list failed` stays working), the pair
// that disagrees, and the unknown status that used to print an empty list
// and exit 0 — indistinguishable from "nothing is failed" while triaging a
// failed pile.
func TestCmdListStateFlag(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedJobs(t, s, "a", agentjob.Ready)
	seedJobs(t, s, "b", agentjob.Failed)
	seedJobs(t, s, "c", agentjob.Done)

	var st bytes.Buffer
	if err := cmdList(s, []string{"-state", "failed"}, &st); err != nil {
		t.Fatal(err)
	}
	if got := st.String(); !strings.Contains(got, "failed     b") ||
		strings.Contains(got, " a ") || strings.Contains(got, " c ") {
		t.Errorf("-state failed did not filter to b:\n%s", got)
	}

	// Every accepted state is accepted, and the positional form still works
	// for the same state.
	for _, state := range listStates() {
		var buf bytes.Buffer
		if err := cmdList(s, []string{"-state", state}, &buf); err != nil {
			t.Errorf("-state %s rejected: %v", state, err)
		}
		pos := bytes.Buffer{}
		if err := cmdList(s, []string{state}, &pos); err != nil {
			t.Errorf("positional %s rejected: %v", state, err)
		}
		if buf.String() != pos.String() {
			t.Errorf("-state %s and positional %s disagree:\n%s\n---\n%s", state, state, buf.String(), pos.String())
		}
	}

	// The two forms combined when they agree; an error when they do not.
	var both bytes.Buffer
	if err := cmdList(s, []string{"-state", "done", "done"}, &both); err != nil {
		t.Errorf("agreeing -state and positional rejected: %v", err)
	}
	if err := cmdList(s, []string{"-state", "done", "failed"}, &bytes.Buffer{}); err == nil {
		t.Error("disagreeing -state and positional should fail")
	}

	// An unknown state names the accepted ones instead of printing nothing.
	errBuf := bytes.Buffer{}
	err = cmdList(s, []string{"-state", "faild"}, &errBuf)
	if err == nil {
		t.Fatalf("unknown state accepted:\n%s", errBuf.String())
	}
	if !strings.Contains(err.Error(), "faild") || !strings.Contains(err.Error(), "failed") {
		t.Errorf("error should name the bad state and the valid list: %v", err)
	}
	if errBuf.Len() != 0 {
		t.Errorf("unknown state printed rows before failing:\n%s", errBuf.String())
	}

	// -state composes with -owner.
	var combo bytes.Buffer
	if err := cmdList(s, []string{"-state", "failed", "-owner", "someone-else"}, &combo); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "c"} {
		if strings.Contains(combo.String(), " "+id+" ") {
			t.Errorf("-owner leak, %s shown:\n%s", id, combo.String())
		}
	}
}
