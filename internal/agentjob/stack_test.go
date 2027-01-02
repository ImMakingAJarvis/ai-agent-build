package agentjob

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDepBranchesOrderAndCycle(t *testing.T) {
	job := func(id, branch string, deps ...string) Job {
		return Job{Spec: Spec{ID: id, Branch: branch, DependsOn: deps}}
	}
	jobs := []Job{job("a", ""), job("b", "custom", "a", "c"), job("c", "", "b", "missing")}
	got := depBranches(job("x", "", "b", "a", "c"), jobs)
	if want := []string{"jarvis/a", "jarvis/c", "custom"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("depBranches = %v, want %v", got, want)
	}
}

func TestParseOpenPRsSkipsForks(t *testing.T) {
	m, err := parseOpenPRs([]byte(`[{"url":"u1","headRefName":"jarvis/a"},{"url":"u2","headRefName":"jarvis/b","isCrossRepository":true}]`))
	if err != nil || !reflect.DeepEqual(m, map[string]string{"jarvis/a": "u1"}) {
		t.Fatalf("open PRs = %v, %v", m, err)
	}
}

// stackRunner has a dependency "a" and a CLI that logs its arguments.
func stackRunner(t *testing.T, cliOut string, exit int) (*Runner, Job, string) {
	t.Helper()
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	t.Setenv("JARVIS_NO_TREES", "")
	t.Setenv("JARVIS_NO_STACK", "")
	s := newStore(t)
	ingestJob(t, s, "a")
	ingestJob(t, s, "b")
	dir := t.TempDir()
	args, out, cli := filepath.Join(dir, "args"), filepath.Join(dir, "out"), filepath.Join(dir, "cli")
	if err := os.WriteFile(out, []byte(cliOut), 0o644); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\necho \"$@\" > %q\ncat %q\nexit %d\n", args, out, exit)
	if err := os.WriteFile(cli, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: s, TreeSlug: "demo", TreeCLI: cli,
		OpenPRs: func(context.Context, string) (map[string]string, error) {
			return map[string]string{"jarvis/a": "https://x/pull/1", "other": "https://x/pull/2"}, nil
		}}
	return r, Job{Spec: Spec{ID: "j", DependsOn: []string{"a", "b"}}}, args
}

func TestStackTreeStacksOnlyOpenDependencies(t *testing.T) {
	r, j, args := stackRunner(t, "head abc123\nincluded jarvis/a\n", 0)
	note := r.stackTree(j, t.TempDir())
	b, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(b)); got != "stack demo j jarvis/a" {
		t.Errorf("CLI args = %q", got)
	}
	for _, want := range []string{"STACKED", "https://x/pull/1", "git diff abc123", "against main"} {
		if !strings.Contains(note, want) {
			t.Errorf("note lacks %q: %s", want, note)
		}
	}
	prompt := withRoundNote("RULES\n=== YOUR JOB THIS ROUND\ndo it", note)
	if strings.Index(prompt, "STACKED") > strings.Index(prompt, "=== YOUR JOB") {
		t.Error("the note must come before the job text")
	}
}

func TestStackTreeNamesMissingDependency(t *testing.T) {
	r, j, _ := stackRunner(t, "conflict jarvis/a\n", 0)
	note := r.stackTree(j, t.TempDir())
	if strings.Contains(note, "STACKED") || !strings.Contains(note, "git merge origin/jarvis/a") {
		t.Errorf("note = %q", note)
	}
}

func TestStackTreeFailsOpen(t *testing.T) {
	r, j, _ := stackRunner(t, "", 2) // an older CLI: unknown command
	if note := r.stackTree(j, t.TempDir()); note != "" {
		t.Errorf("CLI failure: note = %q", note)
	}
	r, j, args := stackRunner(t, "included jarvis/a\n", 0)
	r.OpenPRs = func(context.Context, string) (map[string]string, error) { return nil, errors.New("offline") }
	if note := r.stackTree(j, t.TempDir()); note != "" {
		t.Errorf("gh failure: note = %q", note)
	}
	r.OpenPRs = func(context.Context, string) (map[string]string, error) { return map[string]string{}, nil }
	t.Setenv("JARVIS_NO_STACK", "1")
	if note := r.stackTree(j, t.TempDir()); note != "" {
		t.Errorf("kill switch: note = %q", note)
	}
	if _, err := os.Stat(args); err == nil {
		t.Error("the CLI ran although there was nothing to stack")
	}
}
