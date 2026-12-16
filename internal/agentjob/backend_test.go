// backend_test.go — tests for mode resolution, dual-write error
// swallowing, and the error-log format.
package agentjob

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBackendModeResolution tests that the mode is resolved from the
// environment (which wins) and from the settings file, with files as the
// default.
func TestBackendModeResolution(t *testing.T) {
	dir := t.TempDir()
	settingsDir := filepath.Join(dir, "settings")
	if err := os.MkdirAll(settingsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Default: no env, no file → files.
	t.Run("default", func(t *testing.T) {
		os.Unsetenv(EnvJobsBackend)
		m := resolveMode(dir)
		if m != ModeFiles {
			t.Errorf("default mode = %q, want %q", m, ModeFiles)
		}
	})

	// 2. From file.
	t.Run("from_file", func(t *testing.T) {
		os.Unsetenv(EnvJobsBackend)
		path := filepath.Join(settingsDir, settingJobsBackend+".json")
		b, _ := json.Marshal("dual")
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
		m := resolveMode(dir)
		if m != ModeDual {
			t.Errorf("file mode = %q, want %q", m, ModeDual)
		}
	})

	// 3. Environment wins over file.
	t.Run("env_wins", func(t *testing.T) {
		os.Setenv(EnvJobsBackend, "db")
		defer os.Unsetenv(EnvJobsBackend)
		// File says dual, env says db → db wins.
		m := resolveMode(dir)
		if m != ModeDB {
			t.Errorf("env override = %q, want %q", m, ModeDB)
		}
	})

	// 4. Invalid env falls through to file.
	t.Run("invalid_env_falls_through", func(t *testing.T) {
		os.Setenv(EnvJobsBackend, "invalid")
		defer os.Unsetenv(EnvJobsBackend)
		// File says dual, env is invalid → file's dual wins.
		m := resolveMode(dir)
		if m != ModeDual {
			t.Errorf("invalid env fallback = %q, want %q", m, ModeDual)
		}
	})

	// 5. Invalid file falls through to default.
	t.Run("invalid_file_falls_through", func(t *testing.T) {
		os.Unsetenv(EnvJobsBackend)
		path := filepath.Join(settingsDir, settingJobsBackend+".json")
		b, _ := json.Marshal("invalid")
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
		m := resolveMode(dir)
		if m != ModeFiles {
			t.Errorf("invalid file fallback = %q, want %q", m, ModeFiles)
		}
	})

	// 6. Case-insensitive.
	t.Run("case_insensitive", func(t *testing.T) {
		os.Unsetenv(EnvJobsBackend)
		path := filepath.Join(settingsDir, settingJobsBackend+".json")
		b, _ := json.Marshal("DBOnly")
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
		m := resolveMode(dir)
		if m != ModeDBOnly {
			t.Errorf("case-insensitive = %q, want %q", m, ModeDBOnly)
		}
	})
}

// TestJobDBErrorLog tests that a database error is logged to
// jobdb-errors.log in the four-field tab-separated format, and that the
// error is swallowed in files/dual mode.
func TestJobDBErrorLog(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Log a fake error.
	testErr := os.ErrNotExist
	s.logDBError("job-123", "upsert", testErr)

	// Read the log file.
	logPath := filepath.Join(dir, "jobdb-errors.log")
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 1 {
		t.Fatalf("log has %d lines, want 1", len(lines))
	}

	// Split into four tab-separated fields.
	fields := strings.Split(lines[0], "\t")
	if len(fields) != 4 {
		t.Fatalf("log line has %d fields, want 4: %q", len(fields), lines[0])
	}

	// Field 0: RFC3339 timestamp (just check it's not empty and has a T).
	if fields[0] == "" || !strings.Contains(fields[0], "T") {
		t.Errorf("field 0 (timestamp) = %q, want RFC3339", fields[0])
	}
	// Field 1: job id.
	if fields[1] != "job-123" {
		t.Errorf("field 1 (job id) = %q, want %q", fields[1], "job-123")
	}
	// Field 2: operation.
	if fields[2] != "upsert" {
		t.Errorf("field 2 (operation) = %q, want %q", fields[2], "upsert")
	}
	// Field 3: error text.
	if fields[3] == "" {
		t.Errorf("field 3 (error) is empty")
	}
}

// TestDualWriteSwallowsError tests that a failing pool never changes the
// error returned to the caller in files or dual mode.
func TestDualWriteSwallowsError(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Set mode to dual (but no pool will be available — JARVIS_PG_DSN
	// is not set, so PoolFor will fail).
	if err := s.SetMode(ModeDual); err != nil {
		t.Fatal(err)
	}

	// Attempt a dual write. The pool will fail to open (no DSN), but
	// the error must be swallowed and nil returned.
	spec := []byte(`{"id":"job-1","title":"test"}`)
	state := []byte(`{"status":"ready"}`)
	err = s.DualWrite("job-1", spec, state, EventIngested, "", "ready", nil)
	if err != nil {
		t.Errorf("DualWrite returned %v, want nil (error swallowed in dual mode)", err)
	}

	// The error should be logged.
	logPath := filepath.Join(dir, "jobdb-errors.log")
	if _, err := os.Stat(logPath); os.IsNotExist(err) {
		t.Errorf("jobdb-errors.log was not created")
	}
}

// TestDualWriteReturnsErrorInDBMode tests that in db/dbonly mode the
// error IS returned (the database is the source of truth).
func TestDualWriteReturnsErrorInDBMode(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Set mode to db.
	if err := s.SetMode(ModeDB); err != nil {
		t.Fatal(err)
	}

	// Attempt a dual write. The pool will fail (no DSN), and the error
	// must be returned.
	spec := []byte(`{"id":"job-1","title":"test"}`)
	state := []byte(`{"status":"ready"}`)
	err = s.DualWrite("job-1", spec, state, EventIngested, "", "ready", nil)
	if err == nil {
		t.Errorf("DualWrite returned nil, want error in db mode")
	}
}