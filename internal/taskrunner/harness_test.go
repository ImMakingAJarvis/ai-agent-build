package taskrunner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestClaudeArgs: the one-shot invocation shape — the card's model, no
// permission prompts, the prompt on stdin.
func TestClaudeArgs(t *testing.T) {
	got := strings.Join(claudeArgs("claude-fable-5-1"), " ")
	want := "--model claude-fable-5-1 --dangerously-skip-permissions -p"
	if got != want {
		t.Fatalf("claudeArgs = %q, want %q", got, want)
	}
}

// TestClaudeCLI: a fake claude binary receives the prompt on stdin and
// runs in the task dir.
func TestClaudeCLI(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\ncat > \"$PWD/got.md\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake claude: %v", err)
	}
	err := ClaudeCLI{Model: "claude-fable-5-1", Bin: bin, Timeout: time.Minute}.Run(
		context.Background(), dir, "the prompt", nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "got.md"))
	if err != nil {
		t.Fatalf("prompt file: %v", err)
	}
	if string(got) != "the prompt" {
		t.Fatalf("prompt on stdin = %q, want %q", got, "the prompt")
	}
}

// TestClaudeCLIError: a failing session surfaces the output, capped.
func TestClaudeCLIError(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho boom\nexit 3\n"), 0o755); err != nil {
		t.Fatalf("write fake claude: %v", err)
	}
	err := ClaudeCLI{Model: "claude-fable-5-1", Bin: bin, Timeout: time.Minute}.Run(
		context.Background(), dir, "p", nil)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("Run = %v, want an error carrying the output", err)
	}
	var unavail *CloudUnavailableError
	if errors.As(err, &unavail) {
		t.Fatalf("a generic failure must stay retryable, got %v", err)
	}
}

// TestClaudeCLIQuotaExhausted: a usage-limit session output classifies as
// a CloudUnavailableError — the runner Blocks the card on the first
// attempt instead of retrying an account-level lock (2026-12-15).
func TestClaudeCLIQuotaExhausted(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\necho 'API Error: 400 You have reached your specified API usage limits. You will regain access on 2027-01-01 at 00:00 UTC.'\nexit 1\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake claude: %v", err)
	}
	err := ClaudeCLI{Model: "claude-sonnet-5-5", Bin: bin, Timeout: time.Minute}.Run(
		context.Background(), dir, "p", nil)
	var unavail *CloudUnavailableError
	if !errors.As(err, &unavail) {
		t.Fatalf("Run = %v, want a *CloudUnavailableError", err)
	}
	if unavail.Model != "claude-sonnet-5-5" {
		t.Errorf("Model = %q, want claude-sonnet-5-5", unavail.Model)
	}
	if !strings.Contains(unavail.Reason, "usage limit") {
		t.Errorf("Reason = %q, want a usage-limit reason", unavail.Reason)
	}
}

// TestClaudeCLINoModel: a harness without a model is a wiring bug, not a
// session.
func TestClaudeCLINoModel(t *testing.T) {
	err := ClaudeCLI{Bin: "claude"}.Run(context.Background(), t.TempDir(), "p", nil)
	if err == nil || !strings.Contains(err.Error(), "no model") {
		t.Fatalf("Run = %v, want a no-model error", err)
	}
}
