package reviewround

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

const testVerdict = `{"verdict":"approve","summary":"Looks good.","comments":[]}`

func writeTestFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeTestVerdict(t *testing.T, dir string, content []byte) {
	t.Helper()
	writeTestFile(t, filepath.Join(dir, "verdict.json"), content)
}

func writeTestProposal(t *testing.T, dir, rel string, content []byte) {
	t.Helper()
	writeTestFile(t, filepath.Join(dir, "files", filepath.FromSlash(rel)), content)
}

func TestOutbox(t *testing.T) {
	t.Run("changed file is kept and patched", func(t *testing.T) {
		dir := t.TempDir()
		writeTestVerdict(t, dir, []byte(testVerdict))
		writeTestProposal(t, dir, "internal/x/y.go", []byte("package x\n"))
		out, err := ReadOutbox(dir, []string{"internal/x/y.go"})
		if err != nil {
			t.Fatal(err)
		}
		if out.Verdict.Verdict != "approve" || len(out.Files) != 1 {
			t.Fatalf("verdict/files = %+v/%d", out.Verdict, len(out.Files))
		}
		patch := ProposalPatch(nil, out.Files)
		want := "=== internal/x/y.go\npackage x\n"
		if string(patch) != want {
			t.Fatalf("patch = %q, want %q", patch, want)
		}
	})

	t.Run("test sibling is kept", func(t *testing.T) {
		dir := t.TempDir()
		writeTestVerdict(t, dir, []byte(testVerdict))
		writeTestProposal(t, dir, "internal/x/y_test.go", []byte("package x\n"))
		out, err := ReadOutbox(dir, []string{"internal/x/y.go"})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Files) != 1 || out.Files["internal/x/y_test.go"] == nil {
			t.Fatalf("files = %+v", out.Files)
		}
	})

	t.Run("symlink drops all proposals", func(t *testing.T) {
		dir := t.TempDir()
		writeTestVerdict(t, dir, []byte(testVerdict))
		target := filepath.Join(dir, "target.go")
		writeTestFile(t, target, []byte("package x\n"))
		link := filepath.Join(dir, "files", "internal", "x", "y.go")
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		out, err := ReadOutbox(dir, []string{"internal/x/y.go"})
		if err != nil {
			t.Fatal(err)
		}
		if out.Files != nil || len(out.Dropped) == 0 || out.Verdict.Verdict != "approve" {
			t.Fatalf("files/dropped/verdict = %+v/%d/%q", out.Files, len(out.Dropped), out.Verdict.Verdict)
		}
	})

	t.Run("files/../evil.go is dropped", func(t *testing.T) {
		if !unsafeProposalPath("../evil.go") {
			t.Fatal("parent-relative path was not rejected")
		}
		dir := t.TempDir()
		writeTestVerdict(t, dir, []byte(testVerdict))
		// WalkDir cannot see outside files; exercise the same guard with a
		// literal .. in a proposed relative path.
		writeTestProposal(t, dir, "..evil.go", []byte("package evil\n"))
		out, err := ReadOutbox(dir, []string{"..evil.go"})
		if err != nil {
			t.Fatal(err)
		}
		if out.Files != nil || len(out.Dropped) == 0 {
			t.Fatalf("files/dropped = %+v/%d", out.Files, len(out.Dropped))
		}
	})

	t.Run("file outside changed list is dropped", func(t *testing.T) {
		dir := t.TempDir()
		writeTestVerdict(t, dir, []byte(testVerdict))
		writeTestProposal(t, dir, "other/z.go", []byte("package z\n"))
		out, err := ReadOutbox(dir, []string{"internal/x/y.go"})
		if err != nil {
			t.Fatal(err)
		}
		if out.Files != nil || len(out.Dropped) == 0 {
			t.Fatalf("files/dropped = %+v/%d", out.Files, len(out.Dropped))
		}
	})

	t.Run("more than MaxFiles is dropped", func(t *testing.T) {
		dir := t.TempDir()
		writeTestVerdict(t, dir, []byte(testVerdict))
		changed := make([]string, MaxFiles+1)
		for i := range changed {
			rel := "internal/x/f.go"
			if i > 0 {
				rel = "internal/x/f" + string(rune('a'+i-1)) + ".go"
			}
			changed[i] = rel
			writeTestProposal(t, dir, rel, []byte("package x\n"))
		}
		out, err := ReadOutbox(dir, changed)
		if err != nil {
			t.Fatal(err)
		}
		if out.Files != nil || len(out.Dropped) == 0 {
			t.Fatalf("files/dropped = %+v/%d", out.Files, len(out.Dropped))
		}
	})

	t.Run("oversize total is dropped", func(t *testing.T) {
		dir := t.TempDir()
		writeTestVerdict(t, dir, []byte(testVerdict))
		writeTestProposal(t, dir, "internal/x/y.go", bytes.Repeat([]byte("x"), 257<<10))
		out, err := ReadOutbox(dir, []string{"internal/x/y.go"})
		if err != nil {
			t.Fatal(err)
		}
		if out.Files != nil || len(out.Dropped) == 0 {
			t.Fatalf("files/dropped = %+v/%d", out.Files, len(out.Dropped))
		}
	})

	t.Run("oversize verdict returns an error", func(t *testing.T) {
		dir := t.TempDir()
		writeTestVerdict(t, dir, bytes.Repeat([]byte("x"), 65<<10))
		_, err := ReadOutbox(dir, nil)
		if err == nil {
			t.Fatal("ReadOutbox returned no error")
		}
	})

	t.Run("symlink verdict returns an error", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "target.json")
		writeTestFile(t, target, []byte(testVerdict))
		if err := os.Symlink(target, filepath.Join(dir, "verdict.json")); err != nil {
			t.Fatal(err)
		}
		_, err := ReadOutbox(dir, nil)
		if err == nil {
			t.Fatal("ReadOutbox returned no error")
		}
	})
}
