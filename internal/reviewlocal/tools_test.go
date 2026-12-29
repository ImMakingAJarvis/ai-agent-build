package reviewlocal

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func toolNames(tools []any) []string {
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		fn := t.(map[string]any)["function"].(map[string]any)
		names = append(names, fn["name"].(string))
	}
	return names
}

func callTool(r *Runner, name string, args map[string]any) (string, bool) {
	data, err := json.Marshal(args)
	if err != nil {
		panic(err)
	}
	return r.Call(context.Background(), name, string(data))
}

type gitInvocation struct {
	dir  string
	args []string
}

func TestTools(t *testing.T) {
	t.Run("fixed tool inventory", func(t *testing.T) {
		readOnly := toolNames(Tools(true))
		wantReadOnly := []string{"list_dir", "read_file", "search", "pr_diff", "run_gate"}
		if !reflect.DeepEqual(readOnly, wantReadOnly) {
			t.Fatalf("read-only tools = %v, want %v", readOnly, wantReadOnly)
		}
		writable := toolNames(Tools(false))
		wantWritable := []string{"list_dir", "read_file", "search", "pr_diff", "run_gate", "write_file", "git_commit"}
		if !reflect.DeepEqual(writable, wantWritable) {
			t.Fatalf("writable tools = %v, want %v", writable, wantWritable)
		}
	})

	t.Run("path escape", func(t *testing.T) {
		root := t.TempDir()
		r := &Runner{Worktree: root, ReadOnly: true}
		for _, tc := range []struct {
			name string
			args map[string]any
		}{
			{name: "read_file", args: map[string]any{"path": "../outside.txt"}},
			{name: "read_file", args: map[string]any{"path": ".git/config"}},
			{name: "read_file", args: map[string]any{"path": ".env"}},
			{name: "list_dir", args: map[string]any{"path": "/var/lib/jarvis"}},
		} {
			out, ok := callTool(r, tc.name, tc.args)
			if !ok || !strings.HasPrefix(out, "error:") || !strings.Contains(out, "worktree") {
				t.Errorf("%s %v = %q, ok=%v; want a worktree error", tc.name, tc.args, out, ok)
			}
		}
		writable := &Runner{Worktree: root}
		out, ok := callTool(writable, "write_file", map[string]any{"path": "../x", "content": "bad"})
		if !ok || !strings.HasPrefix(out, "error:") || !strings.Contains(out, "worktree") {
			t.Errorf("write_file ../x = %q, ok=%v; want a worktree error", out, ok)
		}
	})

	t.Run("read and search", func(t *testing.T) {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {}"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "sub", "helper.go"), []byte("package helper\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		r := &Runner{Worktree: root, ReadOnly: true}
		out, ok := callTool(r, "read_file", map[string]any{"path": "main.go"})
		if !ok || !strings.Contains(out, "main.go, lines 1-3 of 3") || !strings.Contains(out, "1\tpackage main") || !strings.Contains(out, "3\tfunc main() {}") {
			t.Errorf("read_file = %q, ok=%v", out, ok)
		}
		out, ok = callTool(r, "search", map[string]any{"pattern": "package main", "path": "main.go"})
		if !ok || !strings.Contains(out, "main.go:1: package main") {
			t.Errorf("search file = %q, ok=%v", out, ok)
		}
		out, ok = callTool(r, "search", map[string]any{"pattern": "package helper", "path": "."})
		if !ok || !strings.Contains(out, "sub/helper.go:1: package helper") {
			t.Errorf("search worktree = %q, ok=%v", out, ok)
		}
		out, ok = callTool(r, "search", map[string]any{"pattern": "absent", "path": "."})
		if !ok || out != "no matches" {
			t.Errorf("search without matches = %q, ok=%v", out, ok)
		}
	})

	t.Run("diff argv and empty output", func(t *testing.T) {
		root := t.TempDir()
		var calls []gitInvocation
		output := "diff output\n"
		r := &Runner{Worktree: root, Git: func(dir string, args ...string) (string, error) {
			calls = append(calls, gitInvocation{dir: dir, args: append([]string(nil), args...)})
			return output, nil
		}}
		if _, err := r.diff(""); err != nil {
			t.Fatal(err)
		}
		if _, err := r.diff("main.go"); err != nil {
			t.Fatal(err)
		}
		if len(calls) != 2 {
			t.Fatalf("git calls = %d, want 2", len(calls))
		}
		if !reflect.DeepEqual(calls[0].args, []string{"diff", "origin/main...HEAD"}) {
			t.Errorf("diff argv = %v", calls[0].args)
		}
		if !reflect.DeepEqual(calls[1].args, []string{"diff", "origin/main...HEAD", "--", "main.go"}) {
			t.Errorf("path diff argv = %v", calls[1].args)
		}
		output = " \n"
		out, err := r.diff("")
		if err != nil || out != "no changes against origin/main" {
			t.Errorf("empty diff = %q, err=%v", out, err)
		}
	})

	t.Run("gate", func(t *testing.T) {
		root := t.TempDir()
		r := &Runner{Worktree: root, Gate: func(dir string) GateResult {
			if dir != root {
				t.Errorf("gate dir = %q, want %q", dir, root)
			}
			return GateResult{Pass: true, Out: "ok"}
		}}
		out, err := r.gate()
		if err != nil || out != "gate passed\nok" {
			t.Errorf("passing gate = %q, err=%v", out, err)
		}
		r.Gate = func(string) GateResult { return GateResult{Pass: false, Step: "vet", Out: "vet output"} }
		out, err = r.gate()
		if err != nil || out != "gate failed at step vet\nvet output" {
			t.Errorf("failing gate = %q, err=%v", out, err)
		}
	})

	t.Run("write and read-only", func(t *testing.T) {
		root := t.TempDir()
		r := &Runner{Worktree: root}
		out, err := r.write("sub/new.txt", "hello")
		if err != nil || out != "wrote sub/new.txt (5 bytes)" {
			t.Errorf("write = %q, err=%v", out, err)
		}
		data, err := os.ReadFile(filepath.Join(root, "sub", "new.txt"))
		if err != nil || string(data) != "hello" {
			t.Errorf("written data = %q, err=%v", data, err)
		}
		readOnly := &Runner{Worktree: root, ReadOnly: true}
		if _, err := readOnly.write("x", "y"); err == nil || err.Error() != "this review is read-only; you cannot change files" {
			t.Errorf("read-only write error = %v", err)
		}
		if _, err := readOnly.commit("message"); err == nil || err.Error() != "this review is read-only; you cannot change files" {
			t.Errorf("read-only commit error = %v", err)
		}
	})

	t.Run("commit branch and argv", func(t *testing.T) {
		root := t.TempDir()
		var calls []gitInvocation
		branch := "feat/x"
		r := &Runner{Worktree: root, Git: func(dir string, args ...string) (string, error) {
			calls = append(calls, gitInvocation{dir: dir, args: append([]string(nil), args...)})
			if len(args) == 3 && args[0] == "rev-parse" {
				return branch + "\n", nil
			}
			if len(args) >= 2 && args[0] == "commit" {
				return "committed\n", nil
			}
			return "", nil
		}}
		out, err := r.commit("message")
		if err != nil || out != "committed\n" {
			t.Errorf("commit = %q, err=%v", out, err)
		}
		want := [][]string{{"rev-parse", "--abbrev-ref", "HEAD"}, {"add", "-A"}, {"commit", "-m", "message"}}
		if len(calls) != len(want) {
			t.Fatalf("commit git calls = %d, want %d", len(calls), len(want))
		}
		for i := range want {
			if !reflect.DeepEqual(calls[i].args, want[i]) {
				t.Errorf("commit argv %d = %v, want %v", i, calls[i].args, want[i])
			}
		}
		for _, refusedBranch := range []string{"main", "HEAD"} {
			calls = nil
			branch = refusedBranch
			_, err := r.commit("message")
			if err == nil || !strings.Contains(err.Error(), "refused") || !strings.Contains(err.Error(), refusedBranch) {
				t.Errorf("branch %s commit error = %v", refusedBranch, err)
			}
			if len(calls) != 1 || !reflect.DeepEqual(calls[0].args, []string{"rev-parse", "--abbrev-ref", "HEAD"}) {
				t.Errorf("branch %s ran unexpected git commands: %v", refusedBranch, calls)
			}
		}
		calls = nil
		if _, err := r.commit(" \t"); err == nil || err.Error() != "a commit message is required" {
			t.Errorf("empty message error = %v", err)
		}
		if len(calls) != 0 {
			t.Errorf("empty message ran git commands: %v", calls)
		}
	})
}
