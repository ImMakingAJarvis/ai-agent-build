package main

// purge (card pgq-21) — files-mode behaviour: the e2e guard and the folder
// removal. The db-mode path (row + job_files + ledger event) needs a Postgres
// schema and is covered by jobdb's own tests; here the guard is what matters:
// an accidental `purge <real job>` must never delete anything.

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

func TestCmdPurgeGuardAndFiles(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)

	// A real job (no e2e tag) must be refused.
	if err := cmdAdd(s, []string{"-id", "real-job", "-title", "real"}, strings.NewReader("do it")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	err = cmdPurge(s, []string{"real-job"}, &buf)
	if err == nil || !strings.Contains(err.Error(), "not tagged e2e") {
		t.Fatalf("purge of an untagged job: want refusal, got %v", err)
	}
	if _, err := os.Stat(s.JobDir("real-job")); err != nil {
		t.Fatalf("refused purge must not touch the folder: %v", err)
	}

	// -force purges anything.
	if err := cmdPurge(s, []string{"-force", "real-job"}, &buf); err != nil {
		t.Fatalf("forced purge: %v", err)
	}
	if _, err := os.Stat(s.JobDir("real-job")); !os.IsNotExist(err) {
		t.Fatalf("folder still there after purge: %v", err)
	}

	// An e2e-tagged job purges without -force.
	if err := cmdAdd(s, []string{"-id", "e2e-1", "-title", "gate", "-tags", "e2e"}, strings.NewReader("stand-in")); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if err := cmdPurge(s, []string{"e2e-1"}, &buf); err != nil {
		t.Fatalf("e2e purge: %v", err)
	}
	if _, err := os.Stat(s.JobDir("e2e-1")); !os.IsNotExist(err) {
		t.Fatalf("e2e folder still there after purge: %v", err)
	}

	// A missing job is an error, not a silent success.
	if err := cmdPurge(s, []string{"no-such-job"}, &buf); err == nil {
		t.Fatal("purge of a missing job should fail")
	}
}