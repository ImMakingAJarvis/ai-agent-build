package taskrunner

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Harness edits files in a working directory according to a prompt. The
// production implementations are the loopd runtime task (LoopdHarness) and
// the cloud lane's ClaudeCLI; tests substitute a fake. The working
// directory is a git worktree the runner owns: the harness must not
// commit — the runner commits when the check passes.
type Harness interface {
	Run(ctx context.Context, dir string, prompt string, files []string) error
}

// ClaudeCLI runs a cloud model as a one-shot Claude Code session — the
// proven path of the agent-cloud lane (docs/work-board/NOTES.md), not a
// local-model endpoint: one `claude -p` invocation in the task worktree,
// the prompt on stdin, edits through Claude Code's own tools. The harness
// contract holds: it must not commit (the prompt says so); the runner
// commits when the check passes.
type ClaudeCLI struct {
	// Model is the registry id (claude-fable-5-1, claude-sonnet-5-5, …)
	// passed as --model.
	Model string
	// Bin is the claude executable; the default is "claude" on PATH.
	Bin string
	// Timeout bounds the whole session. Zero means DefaultClaudeTimeout.
	Timeout time.Duration
	// Log receives progress lines; nil is fine.
	Log *slog.Logger
}

// DefaultClaudeTimeout bounds one cloud session: split cards are minutes
// of work, the bound is a safety net for a wedged session.
const DefaultClaudeTimeout = 45 * time.Minute

// CloudUnavailableError is a harness failure that retrying cannot change:
// the cloud account has reached its API usage limit (the regain date is
// fixed) or its credentials were rejected. The runner Blocks the card on
// the first attempt instead of burning the remaining attempts on the same
// deterministic error (2026-12-15: a usage-limit card ran all three
// attempts against an account locked until 2027-01-01).
type CloudUnavailableError struct {
	// Model is the registry id passed to the claude CLI.
	Model string
	// Reason is the one-line classification of the CLI output.
	Reason string
}

func (e *CloudUnavailableError) Error() string {
	return fmt.Sprintf("claude: cloud model %s unavailable: %s", e.Model, e.Reason)
}

// cloudFailureNeedles are the lower-case substrings of claude CLI output
// that identify failures retrying cannot change, each with the reason the
// card comment carries. Deliberately conservative: only definitive
// account-state failures are listed — everything else stays a transient
// failure and is retried like before.
var cloudFailureNeedles = []struct{ needle, reason string }{
	{"api usage limits", "API usage limit reached — see the regain date in the session output"},
	{"regain access", "API usage limit reached — see the regain date in the session output"},
	{"invalid x-api-key", "API key rejected (invalid x-api-key)"},
	{"authentication_error", "authentication rejected by the API"},
	{"credit balance", "account credit balance insufficient"},
	{"insufficient_quota", "account quota exhausted"},
}

// classifyCloudFailure reports whether claude CLI output describes a
// failure retrying cannot change, and the reason for it.
func classifyCloudFailure(out string) (string, bool) {
	s := strings.ToLower(out)
	for _, f := range cloudFailureNeedles {
		if strings.Contains(s, f.needle) {
			return f.reason, true
		}
	}
	return "", false
}

// claudeArgs builds the one-shot invocation; factored out for tests.
func claudeArgs(model string) []string {
	return []string{"--model", model, "--dangerously-skip-permissions", "-p"}
}

func (c ClaudeCLI) Run(ctx context.Context, dir string, prompt string, files []string) error {
	if c.Model == "" {
		return fmt.Errorf("claude: no model")
	}
	bin := c.Bin
	if bin == "" {
		bin = "claude"
	}
	t := c.Timeout
	if t <= 0 {
		t = DefaultClaudeTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, t)
	defer cancel()

	// The prompt rides stdin (`claude -p < prompt.md`): the prompt is a
	// file by contract (plan page + notes + task), and argv is the wrong
	// place for it.
	scratch, err := os.MkdirTemp("", "taskrunner-claude-")
	if err != nil {
		return fmt.Errorf("claude: scratch dir: %w", err)
	}
	defer os.RemoveAll(scratch)
	msgFile := filepath.Join(scratch, "prompt.md")
	if err := os.WriteFile(msgFile, []byte(prompt), 0o644); err != nil {
		return fmt.Errorf("claude: prompt file: %w", err)
	}
	pf, err := os.Open(msgFile)
	if err != nil {
		return fmt.Errorf("claude: prompt file: %w", err)
	}
	defer pf.Close()

	cmd := exec.CommandContext(cctx, bin, claudeArgs(c.Model)...)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	cmd.Stdin = pf
	out, err := cmd.CombinedOutput()
	if c.Log != nil {
		c.Log.Info("claude session finished", "dir", dir, "model", c.Model, "err", err)
	}
	if err != nil {
		if cctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("claude: session timed out after %s", t)
		}
		if reason, ok := classifyCloudFailure(string(out)); ok {
			return &CloudUnavailableError{Model: c.Model, Reason: reason}
		}
		return fmt.Errorf("claude: %v: %s", err, tail(string(out), 2000))
	}
	return nil
}

// tail is the last n bytes of s (check output in comments is capped).
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}