package dashboard

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeHistory builds a Server whose jobs.jsonl holds nFailed failed,
// nCompleted completed, nRunning running and nDenied denied records, each
// with a unique id and an increasing started_at (so newest-first is
// deterministic). Returns the server and the newest failed record's id.
func writeHistory(t *testing.T, nFailed, nCompleted, nRunning, nDenied int) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	s := &Server{historyPath: filepath.Join(dir, "jobs.jsonl")}

	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	var buf []byte
	var newestFailed string
	sec := 0
	add := func(id, status string) {
		stamp := base.Add(time.Duration(sec) * time.Second).Format(time.RFC3339)
		sec++
		rec := JobRecord{ID: id, Type: "agent", Model: "jarvis-brain", Status: status, StartedAt: stamp}
		data, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		buf = append(buf, data...)
		buf = append(buf, '\n')
		if status == "failed" {
			newestFailed = id // ids are added oldest-first, so the last failed is newest
		}
	}
	for k := 0; k < nFailed; k++ {
		add(fmt.Sprintf("f%03d", k), "failed")
	}
	for k := 0; k < nCompleted; k++ {
		add(fmt.Sprintf("c%03d", k), "completed")
	}
	for k := 0; k < nRunning; k++ {
		add(fmt.Sprintf("r%03d", k), "running")
	}
	for k := 0; k < nDenied; k++ {
		add(fmt.Sprintf("d%03d", k), "denied")
	}
	if err := os.WriteFile(s.historyPath, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	return s, newestFailed
}

func jobsFor(t *testing.T, s *Server, query string) []JobRecord {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleJobs(rec, httptest.NewRequest("GET", "/api/jobs"+query, nil))
	if rec.Code != 200 {
		t.Fatalf("GET /api/jobs%s -> %d, want 200", query, rec.Code)
	}
	var got []JobRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode /api/jobs%s: %v", query, err)
	}
	return got
}

func assertAllStatus(t *testing.T, query string, got []JobRecord, want string) {
	t.Helper()
	for _, r := range got {
		if r.Status != want {
			t.Fatalf("%s: record %s has status %q, want %q", query, r.ID, r.Status, want)
		}
	}
}

// TestHandleJobsStateFilter is the regression for the improve job
// jobs-api-state-filter-ignored: ?state= was accepted but ignored, so every
// value returned the same newest 50. It now filters the finished-work history
// by status, case-insensitively, treating done as an alias of completed.
func TestHandleJobsStateFilter(t *testing.T) {
	// 60 failed (> the 50 cap) so we can prove filtering happens before the
	// cap, plus a handful of the other statuses.
	s, newestFailed := writeHistory(t, 60, 5, 3, 2)

	t.Run("no state returns the newest 50, mixed", func(t *testing.T) {
		got := jobsFor(t, s, "")
		if len(got) != 50 {
			t.Fatalf("no-state: got %d records, want 50 (cap)", len(got))
		}
	})

	t.Run("state=failed filters and caps at 50 newest", func(t *testing.T) {
		got := jobsFor(t, s, "?state=failed")
		if len(got) != 50 {
			t.Fatalf("state=failed: got %d, want 50 (newest 50 of 60)", len(got))
		}
		assertAllStatus(t, "?state=failed", got, "failed")
		// The newest failed record must be present; the 60th-newest (oldest)
		// must have been cut by the cap.
		seen := map[string]bool{}
		for _, r := range got {
			seen[r.ID] = true
		}
		if !seen[newestFailed] {
			t.Fatalf("state=failed: newest failed record %s missing", newestFailed)
		}
		if seen["f000"] {
			t.Fatalf("state=failed: oldest record f000 should be cut by the 50 cap")
		}
	})

	t.Run("state=completed", func(t *testing.T) {
		got := jobsFor(t, s, "?state=completed")
		if len(got) != 5 {
			t.Fatalf("state=completed: got %d, want 5", len(got))
		}
		assertAllStatus(t, "?state=completed", got, "completed")
	})

	t.Run("state=done aliases completed", func(t *testing.T) {
		got := jobsFor(t, s, "?state=done")
		if len(got) != 5 {
			t.Fatalf("state=done: got %d, want 5 (alias of completed)", len(got))
		}
		assertAllStatus(t, "?state=done", got, "completed")
	})

	t.Run("state is case-insensitive", func(t *testing.T) {
		got := jobsFor(t, s, "?state=FAILED")
		if len(got) != 50 {
			t.Fatalf("state=FAILED: got %d, want 50", len(got))
		}
		assertAllStatus(t, "?state=FAILED", got, "failed")
	})

	t.Run("state=running and state=denied", func(t *testing.T) {
		if got := jobsFor(t, s, "?state=running"); len(got) != 3 {
			t.Fatalf("state=running: got %d, want 3", len(got))
		}
		if got := jobsFor(t, s, "?state=denied"); len(got) != 2 {
			t.Fatalf("state=denied: got %d, want 2", len(got))
		}
	})

	t.Run("unknown state yields empty, not everything", func(t *testing.T) {
		for _, q := range []string{"?state=bogus", "?state=ready", "?state=waiting", "?state="} {
			got := jobsFor(t, s, q)
			if q == "?state=" {
				// empty value == no filter == newest 50
				if len(got) != 50 {
					t.Fatalf("%q: got %d, want 50 (empty value is no filter)", q, len(got))
				}
				continue
			}
			if len(got) != 0 {
				t.Fatalf("%q: got %d records, want 0 (no match -> empty, not all)", q, len(got))
			}
		}
	})
}

// TestRecordMatchesState pins the done/completed alias and case folding.
func TestRecordMatchesState(t *testing.T) {
	cases := []struct {
		status, state string
		want          bool
	}{
		{"failed", "failed", true},
		{"failed", "FAILED", true},
		{"completed", "done", true},
		{"completed", "DONE", true},
		{"done", "completed", false}, // history never stores "done"; only the query side aliases
		{"completed", "failed", false},
		{"running", "ready", false},
		{"failed", "bogus", false},
		{"", "failed", false},
	}
	for _, c := range cases {
		if got := recordMatchesState(c.status, c.state); got != c.want {
			t.Errorf("recordMatchesState(%q,%q)=%v, want %v", c.status, c.state, got, c.want)
		}
	}
}