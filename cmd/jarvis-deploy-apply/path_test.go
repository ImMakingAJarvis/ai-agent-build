package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestEnsureGoOnPath: with go missing from PATH (systemd-run's bare
// environment), the first goDirs entry holding a go binary is appended.
func TestEnsureGoOnPath(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := goDirs
	goDirs = []string{filepath.Join(dir, "missing"), dir}
	t.Cleanup(func() { goDirs = old })
	t.Setenv("PATH", t.TempDir())
	ensureGoOnPath()
	if p, err := exec.LookPath("go"); err != nil || filepath.Dir(p) != dir {
		t.Fatalf("LookPath(go) = %q, %v; want it in %s", p, err, dir)
	}
}
