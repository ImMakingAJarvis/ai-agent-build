package agentjob

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestOwnerDefaultOnRead (mu-3): a job.json written before Spec.Owner
// existed reads as DefaultOwner; an explicit owner round-trips; the
// fallback is read-time only (no data migration writes the field).
func TestOwnerDefaultOnRead(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	skipUnlessFiles(t, s)
	// An old job: job.json with no owner field at all.
	if err := os.MkdirAll(s.JobDir("old-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(Spec{ID: "old-1", Title: "old"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.JobDir("old-1"), "job.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.JobDir("old-1"), "state.json"), []byte(`{"status":"done"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get("old-1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Owner != DefaultOwner || DefaultOwner != "nathan" {
		t.Fatalf("ownerless job read as %q, want %q", j.Owner, DefaultOwner)
	}
	// List sees the same fallback.
	jobs, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.ID == "old-1" && job.Owner != DefaultOwner {
			t.Fatalf("List owner = %q, want %q", job.Owner, DefaultOwner)
		}
	}
	// The on-disk file was not rewritten by the read (no migration).
	raw, err := os.ReadFile(filepath.Join(s.JobDir("old-1"), "job.json"))
	if err != nil {
		t.Fatal(err)
	}
	var back Spec
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.Owner != "" {
		t.Fatalf("read rewrote job.json with owner %q", back.Owner)
	}

	// An explicit owner round-trips through Ingest and Get.
	if _, err := s.Ingest(Spec{ID: "new-1", Title: "t", Owner: "partner"}); err != nil {
		t.Fatal(err)
	}
	j, err = s.Get("new-1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Owner != "partner" {
		t.Fatalf("owner = %q, want partner", j.Owner)
	}

	// Refresh keeps the owner when the replacement spec names none.
	if err := s.SetStatus("new-1", State{Status: Done}); err != nil {
		t.Fatal(err)
	}
	if err := s.Refresh(Spec{ID: "new-1", Title: "t2"}); err != nil {
		t.Fatal(err)
	}
	j, err = s.Get("new-1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Owner != "partner" {
		t.Fatalf("Refresh lost the owner: %q", j.Owner)
	}
}