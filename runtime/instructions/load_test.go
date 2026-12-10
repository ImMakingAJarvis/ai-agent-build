package instructions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadReadsListedInOrder(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.md")
	b := filepath.Join(dir, "b.md")
	writeFile(t, a, "alpha body")
	writeFile(t, b, "beta body")

	got, err := Load([]string{a, b}, filepath.Join(dir, "nowhere"), nil)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	ia := strings.Index(got, "## "+a)
	ib := strings.Index(got, "## "+b)
	if ia < 0 || ib < 0 {
		t.Fatalf("Load = %q: want both file headers", got)
	}
	if ia > ib {
		t.Errorf("files not in listed order:\n%s", got)
	}
	if !strings.Contains(got, "alpha body") || !strings.Contains(got, "beta body") {
		t.Errorf("file content missing:\n%s", got)
	}
}

func TestLoadMissingListedFileErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.md")
	_, err := Load([]string{missing}, t.TempDir(), nil)
	if err == nil {
		t.Fatal("Load with a missing listed file: want error, got nil")
	}
	if !strings.Contains(err.Error(), "nope.md") {
		t.Errorf("error does not name the file: %v", err)
	}
}

func TestLoadRelativeListedFileFallsBackToWorkdir(t *testing.T) {
	// The cutover fallback: a repo-relative listed file the checkout
	// lacks is read from the task's worktree instead (the worktree is
	// cut from the deploy's base ref and carries it).
	workdir := t.TempDir()
	writeFile(t, filepath.Join(workdir, "relbrief.md"), "brief from worktree")
	got, err := Load([]string{"relbrief.md"}, workdir, nil)
	if err != nil {
		t.Fatalf("Load with a repo-relative listed file: %v", err)
	}
	if !strings.Contains(got, "brief from worktree") {
		t.Errorf("workdir fallback content missing:\n%s", got)
	}
	if !strings.Contains(got, "## "+filepath.Join(workdir, "relbrief.md")) {
		t.Errorf("fallback block header missing:\n%s", got)
	}
}

func TestLoadPicksUpClaudeAndAgentsMd(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "CLAUDE.md"), "claude rules")
	writeFile(t, filepath.Join(dir, "AGENTS.md"), "agents rules")

	got, err := Load(nil, dir, nil)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	for _, want := range []string{"claude rules", "agents rules"} {
		if !strings.Contains(got, want) {
			t.Errorf("workdir file %q missing:\n%s", want, got)
		}
	}
	// Neither file present in the workdir is not an error.
	if _, err := Load(nil, t.TempDir(), nil); err != nil {
		t.Errorf("Load with an empty workdir = %v, want nil", err)
	}
}

func TestLoadDedupesSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "brief.md")
	writeFile(t, real, "the brief")
	// CLAUDE.md is a symlink to the listed brief: it must not load twice.
	if err := os.Symlink(real, filepath.Join(dir, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}

	got, err := Load([]string{real}, dir, nil)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if n := strings.Count(got, "the brief"); n != 1 {
		t.Errorf("brief appears %d times, want 1:\n%s", n, got)
	}
}

func TestLoadCutsLargeFile(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.md")
	writeFile(t, big, strings.Repeat("x", maxFileBytes+100)+"\nENDMARKER")

	got, err := Load([]string{big}, dir, nil)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if strings.Contains(got, "ENDMARKER") {
		t.Error("file over 64 KiB was not cut")
	}
	if !strings.Contains(got, cutMarker) {
		t.Errorf("cut marker missing:\n%q", tail(got, 120))
	}
}

func TestLoadRedactsSecrets(t *testing.T) {
	dir := t.TempDir()
	brief := filepath.Join(dir, "brief.md")
	writeFile(t, brief, "key is sk-live-abcdef1234567890 ok")
	r := redact.New([]string{"sk-live-abcdef1234567890"})

	got, err := Load([]string{brief}, dir, r)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if strings.Contains(got, "sk-live-abcdef1234567890") {
		t.Errorf("secret survived the redactor:\n%s", got)
	}
	if !strings.Contains(got, "[redacted]") {
		t.Errorf("redaction placeholder missing:\n%s", got)
	}
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
