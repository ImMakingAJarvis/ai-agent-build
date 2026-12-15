// db_mode_test.go — `jarvis-jobs db mode` (card jobs-show-list-json):
// all four modes are accepted now that the read path exists, `db`
// included; the setting round-trips through the store.
package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

func TestDBModePrints(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := cmdDB(s, []string{"mode"}, &buf); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	if !strings.Contains(got, "mode: files") {
		t.Errorf("db mode printed %q, want the current mode files", got)
	}
	if !strings.Contains(got, "source: default") {
		t.Errorf("db mode printed %q, want the source default", got)
	}
}

func TestDBModeAllowsDB(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	// The read path (agentjob-db-read-path) landed, so `db` is a
	// supported switch — this used to be the refused mode.
	if err := cmdDB(s, []string{"mode", "db"}, &buf); err != nil {
		t.Fatalf("db mode db refused: %v", err)
	}
	if got := s.Mode(); got != agentjob.ModeDB {
		t.Errorf("mode after switch = %q, want db", got)
	}
	if !strings.Contains(buf.String(), "files -> db") {
		t.Errorf("db mode db printed %q, want the files -> db transition", buf.String())
	}

	// The setting persists and reads back through the same seam.
	buf.Reset()
	if err := cmdDB(s, []string{"mode"}, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "mode: db") {
		t.Errorf("db mode after switch printed %q, want mode: db", buf.String())
	}
}

func TestDBModeRejectsUnknown(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := cmdDB(s, []string{"mode", "sqlite"}, &buf); err == nil {
		t.Fatal("db mode sqlite: want an error, got nil")
	}
	if err := cmdDB(s, []string{"wat"}, &buf); err == nil {
		t.Fatal("db wat: want an error, got nil")
	}
}