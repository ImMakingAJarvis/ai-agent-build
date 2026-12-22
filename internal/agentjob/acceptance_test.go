package agentjob

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestAcceptanceCommands(t *testing.T) {
	checks := []string{
		"`go test ./internal/settings/ ./internal/dashboard/` with new tests: ...",
		"After deploy: `curl -s 127.0.0.1:8080/api/resources | head` and `go test ./specs/`",
		"`jarvis-board comment UIX-1 \"<what you saw>\"` and `test -s docs/oss/inventory.md`",
		"go vet ./internal/agentjob/",
		"Load the page and look at it.",
		"`go test ./specs/`", // duplicate
	}
	got := AcceptanceCommands(checks)
	want := []string{
		"go test ./internal/settings/ ./internal/dashboard/",
		"go test ./specs/",
		"test -s docs/oss/inventory.md",
		"go vet ./internal/agentjob/",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

// fakeChecks passes every command except those listed as failing, and
// records what ran.
type fakeChecks struct {
	fail map[string]bool
	ran  []string
}

func (f *fakeChecks) run(_ context.Context, _, cmd string) (bool, string) {
	f.ran = append(f.ran, cmd)
	if f.fail[cmd] {
		return false, "--- FAIL: TestX\nexpected 1, got 2"
	}
	return true, "ok"
}

// doneRound claims and finishes a job as a round that exited 0.
func doneRound(t *testing.T, s *Store, r *Runner, id, tree string) Job {
	t.Helper()
	if _, err := s.Claim(id, "r1", "local", 0); err != nil {
		t.Fatal(err)
	}
	j, _ := s.Get(id)
	j.Status = Running
	if err := s.SetStatus(id, j.State); err != nil {
		t.Fatal(err)
	}
	j, _ = s.Get(id)
	got, _ := r.finish(j, nil, "all done", nil, 0, tree)
	return got
}

func TestFinishGatePassKeepsDone(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "a", Title: "A", Acceptance: []string{"`go test ./x/`"}})
	f := &fakeChecks{}
	r := runner(t, s, "true")
	r.CheckRunner = f.run
	j := doneRound(t, s, r, "a", t.TempDir())
	if j.Status != Done {
		t.Fatalf("status %s, want done", j.Status)
	}
	if !reflect.DeepEqual(f.ran, []string{"go test ./x/"}) {
		t.Fatalf("ran %q", f.ran)
	}
	rep, _ := s.ReadFile("a", AcceptanceFile)
	if !strings.Contains(string(rep), "PASS") {
		t.Fatalf("report: %s", rep)
	}
}

func TestFinishGateFailRequeuesThenFails(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "a", Title: "A", Acceptance: []string{"`go test ./x/`"}})
	f := &fakeChecks{fail: map[string]bool{"go test ./x/": true}}
	r := runner(t, s, "true")
	r.CheckRunner = f.run
	tree := t.TempDir()

	j := doneRound(t, s, r, "a", tree)
	if j.Status != Ready || j.GateFails != 1 {
		t.Fatalf("first failure: status %s gate_fails %d, want ready 1", j.Status, j.GateFails)
	}
	rep, _ := s.ReadFile("a", AcceptanceFile)
	if !strings.Contains(string(rep), "expected 1, got 2") {
		t.Fatalf("report lacks the failure output: %s", rep)
	}
	// The next round's prompt starts from the failed check.
	p := r.Prompt(j, "local", "")
	if !strings.Contains(p, "THE ACCEPTANCE CHECK FAILED") || !strings.Contains(p, "expected 1, got 2") {
		t.Fatalf("prompt lacks the failure block:\n%s", p)
	}

	j = doneRound(t, s, r, "a", tree)
	if j.Status != Failed || j.GateFails != 2 || !strings.Contains(j.Error, "acceptance check failed") {
		t.Fatalf("second failure: status %s gate_fails %d err %q", j.Status, j.GateFails, j.Error)
	}
}

func TestFinishGateSkipsWithoutRunnableCheck(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "a", Title: "A", Acceptance: []string{"Open the page and look at it."}})
	f := &fakeChecks{}
	r := runner(t, s, "true")
	r.CheckRunner = f.run
	if j := doneRound(t, s, r, "a", t.TempDir()); j.Status != Done {
		t.Fatalf("status %s, want done", j.Status)
	}
	if len(f.ran) != 0 {
		t.Fatalf("ran %q, want nothing", f.ran)
	}
}

func TestFinishGateNoWorktreeIsNotRun(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "a", Title: "A", Acceptance: []string{"`go test ./x/`"}})
	f := &fakeChecks{fail: map[string]bool{"go test ./x/": true}}
	r := runner(t, s, "true")
	r.CheckRunner = f.run
	if j := doneRound(t, s, r, "a", ""); j.Status != Done {
		t.Fatalf("status %s, want done (no tree → gate not run)", j.Status)
	}
}

func TestPromptListsAcceptanceCommands(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "a", Title: "A", Instructions: "do it", Acceptance: []string{"`go test ./x/`"}})
	j, _ := s.Get("a")
	p := runner(t, s, "true").Prompt(j, "local", "")
	if !strings.Contains(p, "ACCEPTANCE GATE") || !strings.Contains(p, "- go test ./x/") {
		t.Fatalf("prompt lacks the gate block:\n%s", p)
	}
	if strings.Contains(p, "FAILED") {
		t.Fatalf("a fresh job must not show a failure block")
	}
}

func TestRunAcceptanceRealShell(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/f", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if g := RunAcceptance(context.Background(), dir, []string{"`test -s f`"}, nil); !g.Ran || !g.Passed {
		t.Fatalf("test -s f: %+v", g)
	}
	if g := RunAcceptance(context.Background(), dir, []string{"`test -s missing`"}, nil); g.Passed || g.Failed != "test -s missing" {
		t.Fatalf("test -s missing: %+v", g)
	}
}
