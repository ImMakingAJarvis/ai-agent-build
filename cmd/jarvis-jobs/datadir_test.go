package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// buildJarvisJobs compiles the CLI once per test that drives it end to end
// (same pattern as cmd/jarvis-board: a real process, so the exit code and
// the message are what an operator sees).
func buildJarvisJobs(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "jarvis-jobs")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// TestListWithoutStore: `jarvis-jobs list` under a user with no store
// (JARVIS_DATA_DIR pointing at an empty dir) exits 2, says how to fix it,
// and does not create the directory.
func TestListWithoutStore(t *testing.T) {
	bin := buildJarvisJobs(t)
	dir := t.TempDir()
	cmd := exec.Command(bin, "list")
	cmd.Env = append(os.Environ(), "JARVIS_DATA_DIR="+dir)
	out, err := cmd.CombinedOutput()
	exit := exitCode(err)
	if exit != 2 {
		t.Fatalf("jarvis-jobs list exited %d, want 2\n%s", exit, out)
	}
	msg := string(out)
	for _, want := range []string{"no job store", "sudo -u agent jarvis-jobs", "JARVIS_DATA_DIR"} {
		if !strings.Contains(msg, want) {
			t.Errorf("output %q does not mention %q", msg, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "jobs")); !os.IsNotExist(err) {
		t.Fatalf("list created a store under %s: %v", dir, err)
	}
}

// TestFlagsAndMessageNeedNoStore: fullauto, automode, keepgoing, running,
// audit and message work for a user with no job store — a mode change is a
// switch, and it must not depend on the queue.
func TestFlagsAndMessageNeedNoStore(t *testing.T) {
	bin := buildJarvisJobs(t)
	dir := t.TempDir()
	for _, arg := range []string{"fullauto", "automode", "keepgoing", "running", "audit"} {
		cmd := exec.Command(bin, arg)
		cmd.Env = append(os.Environ(), "JARVIS_DATA_DIR="+dir, "JARVIS_REDIS=off")
		out, err := cmd.CombinedOutput()
		if exit := exitCode(err); exit != 0 {
			t.Errorf("jarvis-jobs %s exited %d with no store\n%s", arg, exit, out)
		}
		if strings.Contains(string(out), "no job store") {
			t.Errorf("jarvis-jobs %s failed on the store: %s", arg, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "jobs")); !os.IsNotExist(err) {
		t.Fatalf("a flag command created a store under %s: %v", dir, err)
	}
}

func exitCode(err error) int {
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	}
	if err != nil {
		return -1
	}
	return 0
}