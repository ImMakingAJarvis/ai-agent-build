// Package hooks runs the .claude/settings.json hook commands a tool use
// triggers (card ELR-131, M4.9b). It loads the settings file and, for a given
// event, runs every matching command with sh -c and the payload as JSON on
// stdin, reporting whether any of them block the action. The contract matches
// the hooks Claude Code already runs: exit 2 blocks (stderr is the reason) and
// a {"decision":"block","reason":...} object on stdout blocks too.
package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Settings is the subset of .claude/settings.json this runner uses: a map
// from event name (e.g. "PreToolUse") to the groups that fire on it.
type Settings struct {
	Hooks map[string][]Group `json:"hooks"`
}

// Group is one matcher/command entry under an event.
type Group struct {
	Matcher string    `json:"matcher"`
	Hooks   []Command `json:"hooks"`
}

// Command is a single hook to run. Type mirrors the settings file; the runner
// executes every Command with sh -c. Timeout is in seconds; zero means the
// runner's DefaultTimeout applies.
type Command struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

// LoadSettings reads and parses the settings file at path. A missing file is
// not an error: it yields an empty Settings (no hooks). Any other read problem
// or invalid JSON is returned as an error.
func LoadSettings(path string) (Settings, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Settings{}, nil
		}
		return Settings{}, fmt.Errorf("hooks: read %s: %w", path, err)
	}
	var s Settings
	if err := json.Unmarshal(b, &s); err != nil {
		return Settings{}, fmt.Errorf("hooks: parse %s: %w", path, err)
	}
	return s, nil
}

// Runner runs the hooks in its Settings.
type Runner struct {
	Settings       Settings
	Dir            string
	Env            []string
	DefaultTimeout time.Duration
}

// Result is the outcome of Run. Blocked is true when any command asked to
// block; Reason carries the first block's reason (stderr for an exit-2
// command, the "reason" field for a JSON decision). Outputs holds one line per
// command that ended without a clean exit-0 (a non-2 exit code or a timeout)
// — those do not block.
type Result struct {
	Blocked bool
	Reason  string
	Outputs []string
}

// Run fires the hooks registered for event against payload.
//
// For each group in r.Settings.Hooks[event] whose Matcher is empty or a
// regular expression that matches the payload's tool_name, every command in
// the group is run as `sh -c <command>` in Dir with the payload encoded as JSON
// on stdin. A command that prints a {"decision":"block", ...} object on stdout
// blocks, using the JSON reason; otherwise exit 0 passes, exit 2 blocks with
// the command's stderr as the reason, and any other exit code or a timeout is
// recorded in Result.Outputs without blocking. A block does not stop the run:
// the remaining commands still run.
func (r *Runner) Run(ctx context.Context, event string, payload any) (Result, error) {
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return Result{}, fmt.Errorf("hooks: encode payload: %w", err)
	}
	// The matcher tests the payload's tool_name; recover it by round-tripping
	// the already-encoded payload through a small probe.
	var probe struct {
		ToolName string `json:"tool_name"`
	}
	toolName := ""
	if err := json.Unmarshal(payloadJSON, &probe); err == nil {
		toolName = probe.ToolName
	}

	var res Result
	for _, group := range r.Settings.Hooks[event] {
		if !matchTool(group.Matcher, toolName) {
			continue
		}
		for _, cmd := range group.Hooks {
			r.runCommand(&res, ctx, cmd, payloadJSON)
		}
	}
	return res, nil
}

// matchTool reports whether a group with matcher applies to toolName. An empty
// matcher matches every tool; any other matcher is tested as a regular
// expression, and one that does not compile matches nothing.
func matchTool(matcher, toolName string) bool {
	if matcher == "" {
		return true
	}
	ok, err := regexp.MatchString(matcher, toolName)
	if err != nil {
		return false
	}
	return ok
}

// commandTimeout resolves the effective timeout: the command's own Timeout
// (seconds) when positive, else the runner's DefaultTimeout.
func commandTimeout(cmdSec int, def time.Duration) time.Duration {
	if cmdSec > 0 {
		return time.Duration(cmdSec) * time.Second
	}
	return def
}

// parseDecision reports whether out is a hook decision — JSON with a non-empty
// "decision" field — and returns that decision and its reason.
func parseDecision(out []byte) (decision, reason string, ok bool) {
	var d struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &d); err != nil {
		return "", "", false
	}
	if d.Decision == "" {
		return "", "", false
	}
	return d.Decision, d.Reason, true
}

// runCommand runs one hook command and folds its outcome into res.
func (r *Runner) runCommand(res *Result, ctx context.Context, cmd Command, payloadJSON []byte) {
	timeout := commandTimeout(cmd.Timeout, r.DefaultTimeout)
	var runCtx context.Context
	var cancel context.CancelFunc
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
	} else {
		runCtx, cancel = context.WithCancel(ctx)
	}
	defer cancel()

	c := exec.Command("sh", "-c", cmd.Command)
	// sh -c wraps the real command, so a long grandchild (a sleep, a
	// subprocess) outlives a kill of sh and keeps the I/O pipes open, holding
	// Wait past the timeout. Run it in its own process group so the whole
	// tree can be killed.
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Dir = r.Dir
	c.Env = r.Env
	c.Stdin = bytes.NewReader(payloadJSON)
	var stdout, stderr bytes.Buffer
	c.Stdout = &stdout
	c.Stderr = &stderr

	if err := c.Start(); err != nil {
		res.Outputs = append(res.Outputs, fmt.Sprintf("command %q: %v", cmd.Command, err))
		return
	}
	// When runCtx is done (the command's timeout or the caller's cancellation),
	// kill the entire group so no child outlives the timeout. `done` closes as
	// soon as Wait returns, so a finished command is never signalled.
	done := make(chan struct{})
	go func() {
		select {
		case <-runCtx.Done():
			syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		case <-done:
		}
	}()

	err := c.Wait()
	close(done)

	// A block decision on stdout takes precedence over the exit code: it is
	// the explicit, structured signal, so it is honoured even on a clean exit.
	if decision, reason, ok := parseDecision(stdout.Bytes()); ok && decision == "block" {
		if !res.Blocked {
			res.Blocked = true
			res.Reason = reason
		}
		return
	}
	if err == nil {
		return // exit 0 and no block decision: pass
	}
	// A timeout is checked before the exit code: the process group is SIGKILLed
	// on the deadline, so a timeout also surfaces as a non-clean exit.
	if timeout > 0 && runCtx.Err() == context.DeadlineExceeded {
		res.Outputs = append(res.Outputs, fmt.Sprintf("command %q timed out after %s", cmd.Command, timeout))
		return
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		if exitErr.ExitCode() == 2 {
			if !res.Blocked {
				res.Blocked = true
				res.Reason = strings.TrimSpace(stderr.String())
			}
			return
		}
		res.Outputs = append(res.Outputs, fmt.Sprintf("command %q exited with code %d", cmd.Command, exitErr.ExitCode()))
		return
	}
	// The process could not be started at all: record it and keep going.
	res.Outputs = append(res.Outputs, fmt.Sprintf("command %q: %v", cmd.Command, err))
}
