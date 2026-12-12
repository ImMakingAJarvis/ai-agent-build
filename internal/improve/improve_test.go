package improve

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

func writeFile(dir, name, content string) error {
	return os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
}

func tempStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(t.TempDir())
}

func add(t *testing.T, s *Store, title string) Proposal {
	t.Helper()
	p, err := s.Add(Proposal{Title: title, Proposal: "do the thing", Area: "dashboard"})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	return p
}

func TestAddGetRoundTrip(t *testing.T) {
	s := tempStore(t)
	p := add(t, s, "Fix the map legend")
	if p.Status != StatusProposed || p.ID == "" || p.CreatedAt.IsZero() {
		t.Fatalf("bad stored proposal: %+v", p)
	}
	if !validID(p.ID) {
		t.Fatalf("id not well-formed: %q", p.ID)
	}
	got, err := s.Get(p.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Title != p.Title || got.Proposal != p.Proposal || got.Area != p.Area {
		t.Fatalf("round trip mismatch: %+v vs %+v", got, p)
	}
}

func TestAddRequiresFields(t *testing.T) {
	s := tempStore(t)
	if _, err := s.Add(Proposal{Proposal: "x"}); err == nil {
		t.Fatal("missing title accepted")
	}
	if _, err := s.Add(Proposal{Title: "x"}); err == nil {
		t.Fatal("missing proposal accepted")
	}
}

func TestListFiltersAndOrders(t *testing.T) {
	s := tempStore(t)
	a := add(t, s, "one")
	b := add(t, s, "two")
	if _, err := s.Decide(b.ID, "nathan", "", false); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	all, err := s.List("")
	if err != nil || len(all) != 2 {
		t.Fatalf("List all: %v %d", err, len(all))
	}
	if all[0].ID != a.ID || all[1].ID != b.ID {
		t.Fatal("not oldest-first")
	}
	rej, err := s.List(StatusRejected)
	if err != nil || len(rej) != 1 || rej[0].ID != b.ID {
		t.Fatalf("List rejected: %v %+v", err, rej)
	}
	prop, err := s.List(StatusProposed)
	if err != nil || len(prop) != 1 || prop[0].ID != a.ID {
		t.Fatalf("List proposed: %v %+v", err, prop)
	}
}

func TestListEmptyStore(t *testing.T) {
	s := tempStore(t)
	got, err := s.List("")
	if err != nil || len(got) != 0 {
		t.Fatalf("empty store: %v %+v", err, got)
	}
}

func TestListSkipsCorruptFiles(t *testing.T) {
	s := tempStore(t)
	add(t, s, "good")
	if err := writeFile(s.Dir, "imp-20261210-aaaaaa.json", "{not json"); err != nil {
		t.Fatal(err)
	}
	got, err := s.List("")
	if err != nil || len(got) != 1 {
		t.Fatalf("corrupt file should be skipped: %v %+v", err, got)
	}
}

func TestDecideFirstWins(t *testing.T) {
	s := tempStore(t)
	p := add(t, s, "one")
	d, err := s.Decide(p.ID, "nathan", "yes do it", true)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if d.Status != StatusApproved || d.DecidedBy != "nathan" || d.DecidedAt == nil || d.Note != "yes do it" {
		t.Fatalf("bad decision record: %+v", d)
	}
	if _, err := s.Decide(p.ID, "someone-else", "", false); !errors.Is(err, ErrDecided) {
		t.Fatalf("second decision: want ErrDecided, got %v", err)
	}
	again, err := s.Get(p.ID)
	if err != nil || again.Status != StatusApproved || again.DecidedBy != "nathan" {
		t.Fatalf("decision was overwritten: %+v %v", again, err)
	}
}

func TestDecideReject(t *testing.T) {
	s := tempStore(t)
	p := add(t, s, "one")
	d, err := s.Decide(p.ID, "nathan", "not now", false)
	if err != nil || d.Status != StatusRejected {
		t.Fatalf("reject: %v %+v", err, d)
	}
	if _, err := s.MarkScheduled(p.ID, JobID(p.ID)); !errors.Is(err, ErrBadStatus) {
		t.Fatalf("scheduling a rejected proposal: want ErrBadStatus, got %v", err)
	}
}

func TestMarkScheduledOnce(t *testing.T) {
	s := tempStore(t)
	p := add(t, s, "one")
	if _, err := s.Decide(p.ID, "nathan", "", true); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	jid := JobID(p.ID)
	d, err := s.MarkScheduled(p.ID, jid)
	if err != nil {
		t.Fatalf("MarkScheduled: %v", err)
	}
	if d.Status != StatusScheduled || d.JobID != jid {
		t.Fatalf("bad scheduled record: %+v", d)
	}
	if _, err := s.MarkScheduled(p.ID, jid); !errors.Is(err, ErrBadStatus) {
		t.Fatalf("double schedule: want ErrBadStatus, got %v", err)
	}
	if _, err := s.Decide(p.ID, "x", "", true); !errors.Is(err, ErrDecided) {
		t.Fatalf("decide after schedule: want ErrDecided, got %v", err)
	}
}

func TestMarkScheduledBeforeApproval(t *testing.T) {
	s := tempStore(t)
	p := add(t, s, "one")
	if _, err := s.MarkScheduled(p.ID, JobID(p.ID)); !errors.Is(err, ErrBadStatus) {
		t.Fatalf("schedule before approve: want ErrBadStatus, got %v", err)
	}
}

func TestGetUnknownID(t *testing.T) {
	s := tempStore(t)
	if _, err := s.Get("imp-20261210-aaaaaa"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if _, err := s.Get("../escape"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bad id: want ErrNotFound, got %v", err)
	}
}

func TestJobIDPrefix(t *testing.T) {
	if got := JobID("imp-20261210-aabbcc"); got != "improveplan-imp-20261210-aabbcc" {
		t.Fatalf("JobID: %q", got)
	}
}

// TestScheduleEnqueuesAndMarks: Schedule queues the planning job (class
// build, tags improve+plan, driver local) and marks the proposal
// scheduled; a second call is idempotent on the job and refuses to
// re-schedule.
func TestScheduleEnqueuesAndMarks(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	jobs, err := agentjob.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := add(t, s, "Fix the map legend")
	if _, err := s.Decide(p.ID, "nathan", "", true); err != nil {
		t.Fatal(err)
	}

	jid, err := Schedule(jobs, s, p)
	if err != nil {
		t.Fatal(err)
	}
	if jid != JobID(p.ID) {
		t.Fatalf("jid = %q", jid)
	}
	got, err := jobs.Get(jid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Class != agentjob.ClassBuild || got.Driver != "local" || got.Source != "improve-approval" {
		t.Fatalf("job = class %q driver %q source %q", got.Class, got.Driver, got.Source)
	}
	if len(got.Tags) != 2 || got.Tags[0] != "improve" || got.Tags[1] != "plan" {
		t.Fatalf("tags = %v", got.Tags)
	}
	if !strings.Contains(got.Instructions, "do the thing") || !strings.Contains(got.Instructions, p.ID) {
		t.Fatal("instructions missing the proposal")
	}
	p2, err := s.Get(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p2.Status != StatusScheduled || p2.JobID != jid {
		t.Fatalf("proposal = %+v", p2)
	}

	// The job store is idempotent: a retry does not duplicate, and the
	// proposal is already scheduled so MarkScheduled refuses.
	if _, err := Schedule(jobs, s, p2); err == nil {
		t.Fatal("re-scheduling a scheduled proposal should fail")
	}
	if _, err := jobs.Get(jid); err != nil {
		t.Fatal(err)
	}
}
