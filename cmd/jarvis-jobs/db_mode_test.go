package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// openModeStore returns a store over a fresh temp dir with the backend-mode
// environment variable cleared, so a mode inherited from the shell cannot
// decide the outcome of a test.
func openModeStore(t *testing.T) *agentjob.Store {
	t.Helper()
	t.Setenv(agentjob.EnvJobsBackend, "")
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func runDBMode(t *testing.T, s *agentjob.Store, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := cmdDBMode(s, args, &out)
	return out.String(), err
}

// writeModeFile writes the settings file directly, the way the dashboard or
// a hand edit would, without going through SetMode.
func writeModeFile(t *testing.T, s *agentjob.Store, mode string) {
	t.Helper()
	p := filepath.Join(s.Dir(), "settings", "jobs_backend.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(mode)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDBMode(t *testing.T) {
	t.Run("default when nothing is set", func(t *testing.T) {
		s := openModeStore(t)
		got, err := runDBMode(t, s)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, "mode: files") {
			t.Errorf("want mode files, got:\n%s", got)
		}
		if !strings.Contains(got, "source: default") {
			t.Errorf("want source default, got:\n%s", got)
		}
	})

	t.Run("source is the file", func(t *testing.T) {
		s := openModeStore(t)
		writeModeFile(t, s, "db")

		got, err := runDBMode(t, s)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, "mode: db") {
			t.Errorf("want mode db, got:\n%s", got)
		}
		want := "source: file " + filepath.Join(s.Dir(), "settings", "jobs_backend.json")
		if !strings.Contains(got, want) {
			t.Errorf("want %q, got:\n%s", want, got)
		}
	})

	t.Run("env overrides the file", func(t *testing.T) {
		s := openModeStore(t)
		writeModeFile(t, s, "db")
		t.Setenv(agentjob.EnvJobsBackend, "dual")

		got, err := runDBMode(t, s)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, "mode: dual") {
			t.Errorf("want mode dual, got:\n%s", got)
		}
		if !strings.Contains(got, "source: env $"+agentjob.EnvJobsBackend) {
			t.Errorf("want source env, got:\n%s", got)
		}
	})

	t.Run("setting switches and prints the old mode", func(t *testing.T) {
		s := openModeStore(t)
		got, err := runDBMode(t, s, "dual")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, "mode: files -> dual") {
			t.Errorf("want 'mode: files -> dual', got:\n%s", got)
		}
		// The switch is visible to a later read.
		again, err := runDBMode(t, s)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(again, "mode: dual") || !strings.Contains(again, "source: file") {
			t.Errorf("read-back wrong:\n%s", again)
		}
	})

	t.Run("backwards out of dbonly is refused", func(t *testing.T) {
		s := openModeStore(t)
		if _, err := runDBMode(t, s, "dbonly"); err != nil {
			t.Fatal(err)
		}
		_, err := runDBMode(t, s, "files")
		if err == nil {
			t.Fatal("want a refusal moving dbonly -> files")
		}
		if !strings.Contains(err.Error(), "db export") {
			t.Errorf("refusal should name the rollback path, got: %v", err)
		}
	})

	t.Run("force moves backwards", func(t *testing.T) {
		s := openModeStore(t)
		if _, err := runDBMode(t, s, "dbonly"); err != nil {
			t.Fatal(err)
		}
		got, err := runDBMode(t, s, "-force", "files")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, "mode: dbonly -> files") {
			t.Errorf("want 'mode: dbonly -> files', got:\n%s", got)
		}
	})

	t.Run("dbonly is the top: every exit needs force", func(t *testing.T) {
		s := openModeStore(t)
		if _, err := runDBMode(t, s, "dbonly"); err != nil {
			t.Fatal(err)
		}
		// db is one step below dbonly, so it is still an exit from it.
		if _, err := runDBMode(t, s, "db"); err == nil {
			t.Error("want a refusal moving dbonly -> db")
		}
		// Staying put is not a move and stays allowed.
		if _, err := runDBMode(t, s, "dbonly"); err != nil {
			t.Errorf("dbonly -> dbonly should be allowed: %v", err)
		}
	})

	t.Run("db to dual is not guarded", func(t *testing.T) {
		s := openModeStore(t)
		if _, err := runDBMode(t, s, "db"); err != nil {
			t.Fatal(err)
		}
		// Re-enabling the file write path is a widening, not a rollback.
		got, err := runDBMode(t, s, "dual")
		if err != nil {
			t.Fatalf("db -> dual should not be refused: %v", err)
		}
		if !strings.Contains(got, "mode: db -> dual") {
			t.Errorf("want 'mode: db -> dual', got:\n%s", got)
		}
	})

	t.Run("unknown mode is an error", func(t *testing.T) {
		s := openModeStore(t)
		_, err := runDBMode(t, s, "sqlite")
		if err == nil {
			t.Fatal("want an error for an unknown mode")
		}
		if !strings.Contains(err.Error(), "unknown backend mode") {
			t.Errorf("want a one-line unknown-mode error, got: %v", err)
		}
	})
}

func TestCmdDBDispatch(t *testing.T) {
	s := openModeStore(t)
	var out bytes.Buffer
	if err := cmdDB(s, []string{"mode"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "mode: files") {
		t.Errorf("db mode through cmdDB wrong:\n%s", out.String())
	}
	if err := cmdDB(s, nil, &out); err == nil {
		t.Error("want a usage error with no subcommand")
	}
	if err := cmdDB(s, []string{"export"}, &out); err == nil {
		t.Error("want an error for an unknown db subcommand")
	}
}