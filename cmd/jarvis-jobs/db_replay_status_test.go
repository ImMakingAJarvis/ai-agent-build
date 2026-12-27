// db_replay_status_test.go — the spool lines of `jarvis-jobs db status`
// (card jobs-spool-cmd). Replay itself is tested in internal/agentjob.
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// spoolIn wires a fresh spool dir and spools n writes into it.
func spoolIn(t *testing.T, n int) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "jobdb-spool")
	t.Setenv(agentjob.EnvSpoolDir, dir)
	for i := 0; i < n; i++ {
		if err := agentjob.SpoolWrite(agentjob.SpooledWrite{
			JobID: "job" + string(rune('a'+i)),
			Op:    "finish",
		}); err != nil {
			t.Fatalf("spool write %d: %v", i, err)
		}
	}
	return dir
}

func TestDBStatusSpoolLine(t *testing.T) {
	dir := spoolIn(t, 2)
	// One quarantined file: counted separately, never as pending.
	if err := os.WriteFile(filepath.Join(dir, "old.bad"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := printSpool(&buf); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	for _, want := range []string{"2 write(s) waiting in " + dir, "oldest ", "1 quarantined"} {
		if !strings.Contains(got, want) {
			t.Errorf("spool lines %q lack %q", got, want)
		}
	}
}

func TestDBStatusSpoolEmpty(t *testing.T) {
	t.Setenv(agentjob.EnvSpoolDir, filepath.Join(t.TempDir(), "jobdb-spool"))
	var buf bytes.Buffer
	if err := printSpool(&buf); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); !strings.Contains(got, "empty") {
		t.Errorf("spool line %q, want the empty-spool line", got)
	}
}
