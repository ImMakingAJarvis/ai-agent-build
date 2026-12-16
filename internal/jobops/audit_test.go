package jobops

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileAudit(t *testing.T) {
	tmpDir := t.TempDir()
	auditPath := filepath.Join(tmpDir, "audit.jsonl")

	audit := FileAudit(auditPath)
	baseTime := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	// Write three entries.
	audit(Entry{
		At:     baseTime,
		Caller: "test-1",
		Role:   RoleOwner,
		Op:     "queue",
		Job:    "job-1",
		OK:     true,
	})
	audit(Entry{
		At:     baseTime.Add(time.Minute),
		Caller: "test-2",
		Role:   RoleAgent,
		Op:     "add",
		Job:    "job-2",
		OK:     true,
	})
	audit(Entry{
		At:     baseTime.Add(2 * time.Minute),
		Caller: "test-3",
		Role:   RoleReader,
		Op:     "show",
		Job:    "job-3",
		OK:     false,
		Error:  "forbidden",
	})

	// Check the file mode is 0600.
	info, err := os.Stat(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("audit file mode = %o, want 0600", info.Mode().Perm())
	}

	// Read it back and verify all three entries.
	entries, err := ReadAudit(auditPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("ReadAudit returned %d entries, want 3", len(entries))
	}

	// They should be in order (oldest first when read with n=0).
	if entries[0].Caller != "test-1" || entries[1].Caller != "test-2" || entries[2].Caller != "test-3" {
		t.Errorf("entries in wrong order: %v", entries)
	}
}

func TestReadAuditLastN(t *testing.T) {
	tmpDir := t.TempDir()
	auditPath := filepath.Join(tmpDir, "audit.jsonl")

	audit := FileAudit(auditPath)
	baseTime := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	// Write three entries.
	audit(Entry{
		At:     baseTime,
		Caller: "first",
		Role:   RoleOwner,
		Op:     "op-1",
		OK:     true,
	})
	audit(Entry{
		At:     baseTime.Add(time.Minute),
		Caller: "second",
		Role:   RoleAgent,
		Op:     "op-2",
		OK:     true,
	})
	audit(Entry{
		At:     baseTime.Add(2 * time.Minute),
		Caller: "third",
		Role:   RoleReader,
		Op:     "op-3",
		OK:     true,
	})

	// Read the last 2 entries.
	entries, err := ReadAudit(auditPath, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("ReadAudit returned %d entries, want 2", len(entries))
	}

	// They should be newest first: "third" then "second" (the last two, reversed).
	if entries[0].Caller != "third" {
		t.Errorf("first entry = %s, want third", entries[0].Caller)
	}
	if entries[1].Caller != "second" {
		t.Errorf("second entry = %s, want second", entries[1].Caller)
	}
}

func TestReadAuditNonexistent(t *testing.T) {
	tmpDir := t.TempDir()
	auditPath := filepath.Join(tmpDir, "nonexistent.jsonl")

	entries, err := ReadAudit(auditPath, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("ReadAudit on nonexistent file returned %d entries, want 0", len(entries))
	}
}

func TestAuditEntry(t *testing.T) {
	err := &testError{"forbidden"}
	e := AuditEntry("test-caller", RoleAgent, "queue", "job-123", map[string]any{"key": "value"}, false, err)

	if e.Caller != "test-caller" {
		t.Errorf("Caller = %s, want test-caller", e.Caller)
	}
	if e.Role != RoleAgent {
		t.Errorf("Role = %s, want agent", e.Role)
	}
	if e.Op != "queue" {
		t.Errorf("Op = %s, want queue", e.Op)
	}
	if e.Job != "job-123" {
		t.Errorf("Job = %s, want job-123", e.Job)
	}
	if e.OK {
		t.Error("OK = true, want false")
	}
	if e.Error != "forbidden" {
		t.Errorf("Error = %s, want forbidden", e.Error)
	}
	if e.At.IsZero() {
		t.Error("At is zero")
	}
}

type testError struct {
	msg string
}

func (e *testError) Error() string {
	return e.msg
}