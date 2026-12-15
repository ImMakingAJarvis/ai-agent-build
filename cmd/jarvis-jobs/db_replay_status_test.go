// db_replay_status_test.go — `jarvis-jobs db replay` and `db status`
// (card jobs-spool-cmd): the spool line counts pending writes and names
// the oldest one; replay applies the spool and surfaces a dead database
// through the stable unreachable-postgres error (failErr prints exactly
// one line and exits 1 — tested here at the error level).
package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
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
			Event: "finished",
		}); err != nil {
			t.Fatalf("spool write %d: %v", i, err)
		}
	}
	return dir
}

func TestDBStatusSpoolLine(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := spoolIn(t, 2)
	// One quarantined file: counted separately, never as pending.
	if err := os.WriteFile(filepath.Join(dir, "old.bad"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := cmdDBStatus(s, &buf); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	if !strings.Contains(got, "mode: files") {
		t.Errorf("db status printed %q, want the mode line", got)
	}
	if !strings.Contains(got, "spool: 2 write(s) waiting in "+dir) {
		t.Errorf("db status printed %q, want the pending count and dir", got)
	}
	if !strings.Contains(got, "oldest ") {
		t.Errorf("db status printed %q, want the oldest write's age", got)
	}
	if !strings.Contains(got, "1 quarantined") {
		t.Errorf("db status printed %q, want the .bad count", got)
	}
}

func TestDBStatusSpoolEmpty(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(agentjob.EnvSpoolDir, filepath.Join(t.TempDir(), "jobdb-spool"))
	var buf bytes.Buffer
	if err := cmdDBStatus(s, &buf); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); !strings.Contains(got, "spool: empty") {
		t.Errorf("db status printed %q, want the empty-spool line", got)
	}
}

func TestDBReplayEmptySpool(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(agentjob.EnvSpoolDir, filepath.Join(t.TempDir(), "jobdb-spool"))
	t.Setenv("JARVIS_PG_DSN", "") // must not be needed: nothing to replay
	var buf bytes.Buffer
	if err := cmdDBReplay(s, nil, &buf); err != nil {
		t.Fatalf("db replay with an empty spool: %v", err)
	}
	if got := buf.String(); !strings.Contains(got, "replayed: 0") {
		t.Errorf("db replay printed %q, want replayed: 0", got)
	}
}

func TestDBReplayUnreachableDB(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	spoolIn(t, 1)
	// Port 1 on loopback: refused. The error must carry
	// jobdb.UnreachableError so failErr prints the stable one-line
	// contract instead of an empty result.
	t.Setenv("JARVIS_PG_DSN", "postgres://jarvis@127.0.0.1:1/jarvis?sslmode=disable")
	err = cmdDBReplay(s, nil, &buf0{})
	var unreach *jobdb.UnreachableError
	if !errors.As(err, &unreach) {
		t.Fatalf("db replay error = %v, want an *jobdb.UnreachableError inside", err)
	}
	if !strings.HasPrefix(unreach.Error(), "jobdb: cannot reach postgres at ") {
		t.Errorf("unreachable line = %q, want the stable contract", unreach.Error())
	}
}

// buf0 is an io.Writer that discards (the replay error path writes
// nothing on failure).
type buf0 struct{}

func (buf0) Write(p []byte) (int, error) { return len(p), nil }

func TestSpoolStatsIgnoresHiddenAndDirs(t *testing.T) {
	dir := spoolIn(t, 1)
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".spool-tmp"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	pending, oldest, bad, err := spoolStats(dir)
	if err != nil {
		t.Fatal(err)
	}
	if pending != 1 || bad != 0 {
		t.Errorf("spoolStats = (%d, %v, %d), want (1, oldest, 0)", pending, oldest, bad)
	}
	if oldest.IsZero() || time.Since(oldest) > time.Minute {
		t.Errorf("oldest = %v, want the file just spooled", oldest)
	}
}