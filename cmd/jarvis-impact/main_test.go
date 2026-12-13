package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func sh(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t", "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func put(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestImpact(t *testing.T) {
	dir := t.TempDir()
	sh(t, dir, "init", "-q", "-b", "main")
	put(t, dir, "config/facts.yaml", "facts:\n  brain.model: {value: qwen4-35b-a3b}\n")
	put(t, dir, "specs/engine.md", "---\nid: engine\nbinaries: [cmd/engine]\nassumes: [brain.model]\n---\n\nbody\n")
	put(t, dir, "specs/other.md", "---\nid: other\nbinaries: [cmd/other]\n---\n\nbody\n")
	put(t, dir, "cmd/engine/main.go", "package main\n\nfunc OldHelper() string { return \"legacy-literal\" }\n")
	put(t, dir, "docs/readme.md", "mentions qwen4-35b-a3b and legacy-literal here\n")
	sh(t, dir, "add", "-A")
	sh(t, dir, "commit", "-q", "-m", "base")
	sh(t, dir, "checkout", "-q", "-b", "work")
	put(t, dir, "config/facts.yaml", "facts:\n  brain.model: {value: qwen5-big-model}\n")
	put(t, dir, "cmd/engine/main.go", "package main\n\nfunc NewHelper() string { return \"fresh\" }\n")
	sh(t, dir, "add", "-A")
	sh(t, dir, "commit", "-q", "-m", "change")

	var buf bytes.Buffer
	if err := run(&buf, dir, "main"); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	for _, want := range []string{
		"- engine (specs/engine.md): cmd/engine/main.go",
		"brain.model: [qwen4-35b-a3b] -> [qwen5-big-model]",
		"assumed by: engine",
		"docs/readme.md:1  [",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "other (specs/other.md)") {
		t.Errorf("unrelated spec listed:\n%s", got)
	}
	if !strings.Contains(got, "legacy-literal") {
		t.Errorf("removed literal not grepped:\n%s", got)
	}
}

func TestRemovedIgnoresReadded(t *testing.T) {
	diff := "--- a/x.go\n+++ b/x.go\n-func Keeper() { _ = \"stays-here\"; _ = \"goes-away\" }\n+func Keeper() { _ = \"stays-here\" }\n"
	got := removed(diff)
	if len(got) != 1 || got[0] != "goes-away" {
		t.Fatalf("got %v", got)
	}
}
