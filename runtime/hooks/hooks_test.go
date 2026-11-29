package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// settingsWith builds a Settings with the given groups under "PreToolUse".
func settingsWith(groups ...Group) Settings {
	return Settings{Hooks: map[string][]Group{"PreToolUse": groups}}
}

// oneGroup wraps commands in a single group with an empty matcher.
func oneGroup(cmds ...Command) Group {
	return Group{Hooks: cmds}
}

func TestLoadSettingsParsesEvents(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	write(t, path, `{
		"hooks": {
			"PreToolUse": [
				{ "matcher": "^Bash", "hooks": [ { "type": "command", "command": "echo a", "timeout": 5 } ] }
			],
			"Stop": [
				{ "matcher": "", "hooks": [ { "type": "command", "command": "echo b" } ] }
			]
		}
	}`)
	s, err := LoadSettings(path)
	if err != nil {
		t.Fatalf("LoadSettings = %v", err)
	}
	pre, ok := s.Hooks["PreToolUse"]
	if !ok || len(pre) != 1 {
		t.Fatalf("PreToolUse = %#v, want one group", s.Hooks)
	}
	if pre[0].Matcher != "^Bash" {
		t.Errorf("PreToolUse matcher = %q, want ^Bash", pre[0].Matcher)
	}
	if len(pre[0].Hooks) != 1 {
		t.Fatalf("PreToolUse commands = %#v, want one", pre[0].Hooks)
	}
	if c := pre[0].Hooks[0]; c.Type != "command" || c.Command != "echo a" || c.Timeout != 5 {
		t.Errorf("PreToolUse command = %#v, want {command echo a 5}", c)
	}
	stop, ok := s.Hooks["Stop"]
	if !ok || len(stop) != 1 || stop[0].Hooks[0].Command != "echo b" {
		t.Errorf("Stop = %#v, want one 'echo b' command", stop)
	}
}

func TestLoadSettingsMissingFileEmpty(t *testing.T) {
	s, err := LoadSettings(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil {
		t.Fatalf("LoadSettings(missing) = %v, want nil error", err)
	}
	if s.Hooks != nil {
		t.Errorf("missing file: Hooks = %#v, want nil", s.Hooks)
	}
}

func TestLoadSettingsBadJSONErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	write(t, path, `{ "hooks": `) // truncated: invalid JSON
	if _, err := LoadSettings(path); err == nil {
		t.Fatal("LoadSettings(bad JSON) = nil error, want error")
	}
}

func TestExit0Passes(t *testing.T) {
	r := &Runner{Settings: settingsWith(oneGroup(Command{Command: "true"})), Dir: t.TempDir()}
	res, err := r.Run(context.Background(), "PreToolUse", map[string]any{"tool_name": "Bash"})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	if res.Blocked {
		t.Errorf("exit 0: Blocked = true, want false")
	}
	if len(res.Outputs) != 0 {
		t.Errorf("exit 0: Outputs = %v, want empty", res.Outputs)
	}
}

func TestExit2BlocksWithStderrReason(t *testing.T) {
	r := &Runner{
		Settings: settingsWith(oneGroup(Command{Command: "echo 'stop: dangerous' >&2; exit 2"})),
		Dir:      t.TempDir(),
	}
	res, err := r.Run(context.Background(), "PreToolUse", map[string]any{"tool_name": "Bash"})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	if !res.Blocked {
		t.Fatalf("exit 2: Blocked = false, want true")
	}
	if res.Reason != "stop: dangerous" {
		t.Errorf("Reason = %q, want %q", res.Reason, "stop: dangerous")
	}
}

func TestOtherExitCodeDoesNotBlock(t *testing.T) {
	r := &Runner{
		Settings: settingsWith(oneGroup(Command{Command: "echo 'oops' >&2; exit 3"})),
		Dir:      t.TempDir(),
	}
	res, err := r.Run(context.Background(), "PreToolUse", map[string]any{"tool_name": "Bash"})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	if res.Blocked {
		t.Errorf("exit 3: Blocked = true, want false")
	}
	if len(res.Outputs) != 1 {
		t.Errorf("exit 3: Outputs = %v, want exactly one line", res.Outputs)
	}
}

func TestTimeoutDoesNotBlock(t *testing.T) {
	r := &Runner{
		Settings: settingsWith(oneGroup(Command{Command: "sleep 5", Timeout: 1})),
		Dir:      t.TempDir(),
	}
	// A 1s command timeout against a 5s sleep: the runner must give up well
	// before the sleep finishes and must not block.
	start := time.Now()
	res, err := r.Run(context.Background(), "PreToolUse", map[string]any{"tool_name": "Bash"})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	if res.Blocked {
		t.Errorf("timeout: Blocked = true, want false")
	}
	if len(res.Outputs) != 1 || !strings.Contains(res.Outputs[0], "timed out") {
		t.Errorf("timeout: Outputs = %v, want one timeout line", res.Outputs)
	}
	if elapsed >= 5*time.Second {
		t.Errorf("Run took %s; the 1s timeout should have bounded it", elapsed)
	}
}

func TestMatcherSelectsByToolName(t *testing.T) {
	dir := t.TempDir()
	r := &Runner{
		Settings: Settings{Hooks: map[string][]Group{"PreToolUse": {
			{Matcher: "^Bash$", Hooks: []Command{{Command: "touch " + filepath.Join(dir, "bash-ran")}}},
			{Matcher: "", Hooks: []Command{{Command: "touch " + filepath.Join(dir, "all-ran")}}},
		}}},
		Dir: dir,
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	reset := func() {
		os.Remove(filepath.Join(dir, "bash-ran"))
		os.Remove(filepath.Join(dir, "all-ran"))
	}

	reset()
	if _, err := r.Run(context.Background(), "PreToolUse", map[string]any{"tool_name": "Bash"}); err != nil {
		t.Fatalf("Run(Bash) = %v", err)
	}
	if !exists("bash-ran") || !exists("all-ran") {
		t.Errorf("tool Bash: bash-ran=%v all-ran=%v, want both", exists("bash-ran"), exists("all-ran"))
	}

	reset()
	if _, err := r.Run(context.Background(), "PreToolUse", map[string]any{"tool_name": "Read"}); err != nil {
		t.Fatalf("Run(Read) = %v", err)
	}
	if exists("bash-ran") {
		t.Errorf("tool Read: bash-ran ran, want it skipped (matcher ^Bash$)")
	}
	if !exists("all-ran") {
		t.Errorf("tool Read: all-ran did not run, want it (empty matcher matches all)")
	}
}

func TestPayloadArrivesAsJSONOnStdin(t *testing.T) {
	dir := t.TempDir()
	r := &Runner{Settings: settingsWith(oneGroup(Command{Command: "cat > captured.json"})), Dir: dir}
	payload := map[string]any{
		"tool_name":  "Bash",
		"tool_input": map[string]any{"command": "ls -la"},
	}
	if _, err := r.Run(context.Background(), "PreToolUse", payload); err != nil {
		t.Fatalf("Run = %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "captured.json"))
	if err != nil {
		t.Fatalf("hook did not capture stdin: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("captured stdin is not JSON: %v (%q)", err, b)
	}
	if got["tool_name"] != "Bash" {
		t.Errorf("tool_name = %v, want Bash (%s)", got["tool_name"], b)
	}
	ti, _ := got["tool_input"].(map[string]any)
	if ti == nil || ti["command"] != "ls -la" {
		t.Errorf("tool_input.command = %v, want \"ls -la\" (%s)", ti, b)
	}
}

func TestJSONDecisionBlock(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "decision.json"), `{"decision":"block","reason":"policy: no rm -rf"}`)
	r := &Runner{Settings: settingsWith(oneGroup(Command{Command: "cat decision.json"})), Dir: dir}
	res, err := r.Run(context.Background(), "PreToolUse", map[string]any{"tool_name": "Bash"})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	if !res.Blocked {
		t.Fatalf("JSON decision: Blocked = false, want true")
	}
	if res.Reason != "policy: no rm -rf" {
		t.Errorf("Reason = %q, want %q", res.Reason, "policy: no rm -rf")
	}
}

func TestAllCommandsRunAfterABlock(t *testing.T) {
	dir := t.TempDir()
	r := &Runner{
		Settings: settingsWith(oneGroup(
			Command{Command: "echo first-block >&2; exit 2"},
			Command{Command: "touch second-ran"},
		)),
		Dir: dir,
	}
	res, err := r.Run(context.Background(), "PreToolUse", map[string]any{"tool_name": "Bash"})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	if !res.Blocked {
		t.Fatalf("first command exit 2: Blocked = false, want true")
	}
	if res.Reason != "first-block" {
		t.Errorf("Reason = %q, want %q", res.Reason, "first-block")
	}
	if _, err := os.Stat(filepath.Join(dir, "second-ran")); err != nil {
		t.Errorf("second command did not run after the block: %v", err)
	}
}

func TestRunsInDir(t *testing.T) {
	dir := t.TempDir()
	r := &Runner{Settings: settingsWith(oneGroup(Command{Command: "touch here-marker"})), Dir: dir}
	if _, err := r.Run(context.Background(), "PreToolUse", map[string]any{"tool_name": "Bash"}); err != nil {
		t.Fatalf("Run = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "here-marker")); err != nil {
		t.Errorf("marker not created in Dir: %v", err)
	}
}
