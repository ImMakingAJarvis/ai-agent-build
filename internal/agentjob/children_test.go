package agentjob

import (
	"testing"
	"time"
)

// TestChildrenByParent: three children (ready, running, done) plus one
// unrelated job — Children returns the three children sorted by ID, and
// OpenChildren counts the two that are still open.
func TestChildrenByParent(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	now := time.Now().UTC()
	mk := func(id, parent, status string) {
		t.Helper()
		if added, err := s.Ingest(Spec{ID: id, Title: id, ParentID: parent, CreatedAt: now}); err != nil || !added {
			t.Fatalf("ingest %s: added=%v err=%v", id, added, err)
		}
		if status != Ready {
			if err := s.SetStatus(id, State{Status: status}); err != nil {
				t.Fatalf("set status %s: %v", id, err)
			}
		}
	}
	// Ingested out of ID order so the sort is what is under test.
	mk("c3", "p1", Ready)
	mk("c1", "p1", Running)
	mk("c2", "p1", Done)
	mk("other", "", Ready) // unrelated job: no ParentID

	children, err := s.Children("p1")
	if err != nil {
		t.Fatalf("Children: %v", err)
	}
	if len(children) != 3 {
		t.Fatalf("Children = %d jobs, want 3 (unrelated job excluded)", len(children))
	}
	for i, want := range []string{"c1", "c2", "c3"} {
		if children[i].ID != want {
			t.Errorf("Children[%d].ID = %q, want %q (sorted by ID)", i, children[i].ID, want)
		}
	}
	if n, err := s.OpenChildren("p1"); err != nil || n != 2 {
		t.Errorf("OpenChildren = %d, %v; want 2, nil (ready + running; done excluded)", n, err)
	}
}

// TestChildrenNone: an unknown parent has no children — nil, nil and 0,
// not an error.
func TestChildrenNone(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if added, err := s.Ingest(Spec{ID: "solo", Title: "solo", CreatedAt: time.Now().UTC()}); err != nil || !added {
		t.Fatalf("ingest: added=%v err=%v", added, err)
	}
	children, err := s.Children("nobody")
	if err != nil || children != nil {
		t.Errorf("Children(unknown) = %v, %v; want nil, nil", children, err)
	}
	if n, err := s.OpenChildren("nobody"); err != nil || n != 0 {
		t.Errorf("OpenChildren(unknown) = %d, %v; want 0, nil", n, err)
	}
}
