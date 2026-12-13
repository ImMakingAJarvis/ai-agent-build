package dashboard

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"text/template"
	"testing"
)

// TestRecentJobsOwnerColumn (mu-3): the Owner cell renders and
// readRecentJobs falls ownerless records back to the default owner.
func TestRecentJobsOwnerColumn(t *testing.T) {
	dir := t.TempDir()
	s := &Server{historyPath: filepath.Join(dir, "jobs.jsonl")}
	// One record with an owner, one written before the field existed.
	recs := []JobRecord{
		{ID: "j1", Type: "build", Model: "qwen", Status: "done", StartedAt: "2026-12-13T10:00:00Z", Owner: "partner"},
		{ID: "j0", Type: "build", Model: "qwen", Status: "done", StartedAt: "2026-12-13T09:00:00Z"},
	}
	var b bytes.Buffer
	for _, r := range recs {
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(s.historyPath, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	got := s.readRecentJobs(50)
	for _, r := range got {
		switch r.ID {
		case "j1":
			if r.Owner != "partner" {
				t.Fatalf("j1 owner = %q, want partner", r.Owner)
			}
		case "j0":
			if r.Owner != "nathan" {
				t.Fatalf("ownerless record read as %q, want nathan", r.Owner)
			}
		}
	}

	tmpl, err := template.New("jobs-section").Funcs(jobLogFuncs()).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := tmpl.ExecuteTemplate(&out, "recent-job-row", recs[0]); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), ">partner<") {
		t.Fatalf("Owner cell missing from row:\n%s", out.String())
	}
}