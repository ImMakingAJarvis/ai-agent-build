package agentjob

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The finish gate (2026-12-14). A round that ends "done" used to be done
// on the bot's word: Spec.Acceptance (the card's check, filled by the
// planworker) was stored but never run, so rounds finished before really
// testing anything. Now finish runs the runnable part of the acceptance
// check in the job's worktree. A pass keeps the job done. A failure puts
// the job back in the queue with the output (acceptance.txt), so the next
// round starts from the failing check. MaxGateFails failures in a row fail
// the job, so a check that can never pass cannot loop forever.

// MaxGateFails is how many failed acceptance runs a job gets: on the
// MaxGateFails-th failure the job is failed instead of requeued.
const MaxGateFails = 2

// AcceptanceFile is the job-dir file holding the last gate run's report.
const AcceptanceFile = "acceptance.txt"

// gateCmdTimeout bounds one acceptance command.
const gateCmdTimeout = 10 * time.Minute

// gateOutputLimit is how much of one command's output the report keeps
// (the tail, where test failures are).
const gateOutputLimit = 4000

// acceptancePrefixes are the commands the gate runs: builds, tests,
// syntax checks and file checks. Card checks also carry prose and
// live-verify steps (curl to a deployed service, Playwright on the box)
// that cannot pass before a deploy; those are never run here.
var acceptancePrefixes = []string{
	"go test", "go vet", "go build", "gofmt -l",
	"python3 -m py_compile", "python3 -m pytest", "python3 scripts/test_",
	"bash -n", "sh -n", "shellcheck", "node --check",
	"test -s ", "test -f ", "test -x ", "test -d ",
}

// backtickRe matches an inline `code` span (not a ``` fence).
var backtickRe = regexp.MustCompile("`([^`\n]+)`")

// AcceptanceCommands extracts the runnable commands from acceptance
// checks: each inline `code` span that starts with an allowed prefix, or,
// when a check has no code spans, the whole check when it is one line
// starting with an allowed prefix. Order is kept, duplicates dropped.
func AcceptanceCommands(checks []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(c string) {
		c = strings.TrimSpace(c)
		if c == "" || seen[c] || !runnableCheck(c) {
			return
		}
		seen[c] = true
		out = append(out, c)
	}
	for _, chk := range checks {
		spans := backtickRe.FindAllStringSubmatch(chk, -1)
		if len(spans) == 0 {
			if t := strings.TrimSpace(chk); !strings.Contains(t, "\n") {
				add(t)
			}
			continue
		}
		for _, m := range spans {
			add(m[1])
		}
	}
	return out
}

func runnableCheck(c string) bool {
	// A placeholder (<id>, <n>) means the line is a template, not a command.
	if strings.ContainsAny(c, "<>") {
		return false
	}
	for _, p := range acceptancePrefixes {
		if strings.HasPrefix(c, p) || c == strings.TrimSpace(p) {
			return true
		}
	}
	return false
}

// CheckRunner runs one command in dir and reports whether it passed and
// its combined output.
type CheckRunner func(ctx context.Context, dir, cmd string) (bool, string)

// shellCheck is the default CheckRunner: bash -c in dir, with the Go
// toolchain on PATH (the agent's PATH may lack /usr/local/go/bin).
func shellCheck(ctx context.Context, dir, cmd string) (bool, string) {
	cctx, cancel := context.WithTimeout(ctx, gateCmdTimeout)
	defer cancel()
	c := exec.CommandContext(cctx, "bash", "-c", cmd)
	c.Dir = dir
	c.Env = append(os.Environ(), "PATH="+os.Getenv("PATH")+":/usr/local/go/bin")
	var buf bytes.Buffer
	c.Stdout, c.Stderr = &buf, &buf
	err := c.Run()
	out := buf.String()
	if cctx.Err() == context.DeadlineExceeded {
		return false, fmt.Sprintf("timed out after %s\n%s", gateCmdTimeout, out)
	}
	return err == nil, out
}

// GateResult is one acceptance run.
type GateResult struct {
	Ran    bool   // false: nothing runnable, or no worktree
	Passed bool   // all commands passed (true when !Ran)
	Failed string // the first failing command
	Report string // the acceptance.txt text
}

// RunAcceptance runs the job's runnable acceptance commands in dir. When
// the worktree changed Go files and has a go.mod, `go build ./...` runs
// first. Nothing runnable, or no dir, is a pass with Ran false.
func RunAcceptance(ctx context.Context, dir string, checks []string, run CheckRunner) GateResult {
	cmds := AcceptanceCommands(checks)
	if len(cmds) == 0 {
		return GateResult{Passed: true, Report: "acceptance gate: nothing runnable in the acceptance check; not run\n"}
	}
	if dir == "" {
		return GateResult{Passed: true, Report: "acceptance gate: no worktree; not run\n"}
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return GateResult{Passed: true, Report: "acceptance gate: worktree " + dir + " missing; not run\n"}
	}
	if run == nil {
		run = shellCheck
	}
	if changedGo(dir) {
		cmds = append([]string{"go build ./..."}, cmds...)
	}
	res := GateResult{Ran: true, Passed: true}
	var b strings.Builder
	fmt.Fprintf(&b, "acceptance gate in %s\n", dir)
	for _, c := range cmds {
		ok, out := run(ctx, dir, c)
		word := "PASS"
		if !ok {
			word = "FAIL"
		}
		fmt.Fprintf(&b, "\n$ %s\n%s\n", c, word)
		if !ok {
			if len(out) > gateOutputLimit {
				out = "…" + out[len(out)-gateOutputLimit:]
			}
			b.WriteString(strings.TrimRight(out, "\n") + "\n")
			if res.Passed {
				res.Passed, res.Failed = false, c
			}
		}
	}
	res.Report = b.String()
	return res
}

// changedGo reports whether the worktree's branch or working tree touches
// .go files relative to origin/main, and the tree is a Go module. Any git
// error means "no" (the acceptance commands still run).
func changedGo(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		return false
	}
	var names []string
	for _, args := range [][]string{
		{"diff", "--name-only", "origin/main...HEAD"},
		{"diff", "--name-only", "HEAD"},
	} {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
		if err != nil {
			continue
		}
		names = append(names, strings.Split(string(out), "\n")...)
	}
	for _, n := range names {
		if strings.HasSuffix(strings.TrimSpace(n), ".go") {
			return true
		}
	}
	return false
}

// acceptancePromptBlock tells the round which commands decide "done", and,
// after a failed gate, what failed. "" when the job has no runnable check.
func (r *Runner) acceptancePromptBlock(j Job) string {
	cmds := AcceptanceCommands(j.Acceptance)
	if len(cmds) == 0 {
		return ""
	}
	var b strings.Builder
	if j.GateFails > 0 {
		report, _ := r.Store.ReadFile(j.ID, AcceptanceFile)
		fmt.Fprintf(&b, "\n=== YOUR LAST ROUND ENDED AS DONE, BUT THE ACCEPTANCE CHECK FAILED (failure %d of %d allowed) ===\n", j.GateFails, MaxGateFails)
		b.WriteString("The job was put back in the queue. Start from this failure: read it, fix the cause, and run the commands yourself before you finish.\n")
		if len(report) > 0 {
			b.WriteString(strings.TrimRight(string(report), "\n") + "\n")
		}
		b.WriteString("=== END OF THE FAILED CHECK ===\n")
	}
	b.WriteString("\nACCEPTANCE GATE: when this round ends, these commands run in your worktree, and the job is only done if every one passes")
	b.WriteString(" (plus `go build ./...` when you changed Go files). Run them yourself and read the output before you finish:\n")
	for _, c := range cmds {
		fmt.Fprintf(&b, "- %s\n", c)
	}
	return b.String()
}
