package jobops

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// recorder collects the audit entries an Ops wrote.
type recorder struct{ entries []Entry }

func (r *recorder) add(e Entry) { r.entries = append(r.entries, e) }

// testOps is an Ops on a temp store with the audit wired to a recorder and a
// fixed clock, so an entry's timestamp is checkable.
func testOps(t *testing.T) (*Ops, *agentjob.Store, *recorder) {
	t.Helper()
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	o := &Ops{
		Store: s,
		Audit: rec.add,
		Now:   func() time.Time { return time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC) },
	}
	return o, s, rec
}

// seed puts a ready job in the store with a known creator.
func seed(t *testing.T, s *agentjob.Store, id, driver, createdBy string) {
	t.Helper()
	sp := agentjob.Spec{
		ID:           id,
		Title:        "T " + id,
		Instructions: "do it",
		Driver:       driver,
		Class:        agentjob.ClassBuild,
		Priority:     5,
		Source:       "test",
		CreatedBy:    createdBy,
	}
	if _, err := s.Ingest(sp); err != nil {
		t.Fatal(err)
	}
}

var (
	owner  = Caller{ID: "nathan-mac", Role: RoleOwner}
	agent  = Caller{ID: "local", Role: RoleAgent}
	reader = Caller{ID: "dashboard-anon", Role: RoleReader}
)

// TestCheckTable walks every cell of the rule table (card jmc-1), one
// sub-test each, plus the edges around it: a paid driver on add and requeue,
// an agent on somebody else's job, a job with no creator, and a role that is
// not one of the three.
func TestCheckTable(t *testing.T) {
	mine := agentjob.Job{Spec: agentjob.Spec{ID: "mine", CreatedBy: "local"}}
	theirs := agentjob.Job{Spec: agentjob.Spec{ID: "theirs", CreatedBy: "sonnet"}}
	anon := agentjob.Job{Spec: agentjob.Spec{ID: "anon"}}

	cases := []struct {
		name   string
		c      Caller
		op     string
		j      *agentjob.Job
		driver string
		allow  bool
	}{
		// queue and show: everybody.
		{"queue/owner", owner, OpQueue, nil, "", true},
		{"queue/agent", agent, OpQueue, nil, "", true},
		{"queue/reader", reader, OpQueue, nil, "", true},
		{"show/owner", owner, OpShow, nil, "", true},
		{"show/agent", agent, OpShow, nil, "", true},
		{"show/reader", reader, OpShow, nil, "", true},

		// add: owner, agent on a driver that costs nothing, never a reader.
		{"add/owner", owner, OpAdd, nil, "sonnet", true},
		{"add/owner/local", owner, OpAdd, nil, "local", true},
		{"add/agent/local", agent, OpAdd, nil, "local", true},
		{"add/agent/nodriver", agent, OpAdd, nil, "", true},
		{"add/agent/sonnet", agent, OpAdd, nil, "sonnet", false},
		{"add/agent/opus", agent, OpAdd, nil, "opus", false},
		{"add/agent/haiku", agent, OpAdd, nil, "haiku", false},
		{"add/reader", reader, OpAdd, nil, "local", false},

		// message: owner and agent, never a reader.
		{"message/owner", owner, OpMessage, &theirs, "", true},
		{"message/agent/any-job", agent, OpMessage, &theirs, "", true},
		{"message/reader", reader, OpMessage, &theirs, "", false},

		// requeue: owner any job; agent only its own, and never onto a
		// driver that costs money.
		{"requeue/owner", owner, OpRequeue, &theirs, "", true},
		{"requeue/owner/paid", owner, OpRequeue, &theirs, "opus", true},
		{"requeue/agent/own", agent, OpRequeue, &mine, "local", true},
		{"requeue/agent/own/nodriver", agent, OpRequeue, &mine, "", true},
		{"requeue/agent/own/paid", agent, OpRequeue, &mine, "sonnet", false},
		{"requeue/agent/other", agent, OpRequeue, &theirs, "local", false},
		{"requeue/agent/no-creator", agent, OpRequeue, &anon, "local", false},
		{"requeue/agent/no-job", agent, OpRequeue, nil, "local", false},
		{"requeue/reader", reader, OpRequeue, &mine, "", false},

		// skip, hold, release, stop: the same row.
		{"skip/owner", owner, OpSkip, &theirs, "", true},
		{"skip/agent/own", agent, OpSkip, &mine, "", true},
		{"skip/agent/other", agent, OpSkip, &theirs, "", false},
		{"skip/agent/no-creator", agent, OpSkip, &anon, "", false},
		{"skip/reader", reader, OpSkip, &mine, "", false},
		{"hold/owner", owner, OpHold, &theirs, "", true},
		{"hold/agent/own", agent, OpHold, &mine, "", true},
		{"hold/agent/other", agent, OpHold, &theirs, "", false},
		{"hold/reader", reader, OpHold, &mine, "", false},
		{"release/owner", owner, OpRelease, &theirs, "", true},
		{"release/agent/own", agent, OpRelease, &mine, "", true},
		{"release/agent/other", agent, OpRelease, &theirs, "", false},
		{"release/reader", reader, OpRelease, &mine, "", false},
		{"stop/owner", owner, OpStop, &theirs, "", true},
		{"stop/agent/own", agent, OpStop, &mine, "", true},
		{"stop/agent/other", agent, OpStop, &theirs, "", false},
		{"stop/reader", reader, OpStop, &mine, "", false},

		// An agent with no identity owns nothing, and a role that is not
		// one of the three is refused rather than assumed.
		{"requeue/agent/noidentity", Caller{ID: "", Role: RoleAgent}, OpRequeue, &mine, "", false},
		{"skip/norole", Caller{ID: "mystery"}, OpSkip, &mine, "", false},
		{"queue/norole", Caller{ID: "mystery"}, OpQueue, nil, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := check(tc.c, tc.op, tc.j, tc.driver)
			if tc.allow {
				if err != nil {
					t.Fatalf("expected allowed, got %v", err)
				}
				return
			}
			if !errors.Is(err, ErrForbidden) {
				t.Fatalf("expected ErrForbidden, got %v", err)
			}
		})
	}
}

// TestAgentRequeueOwnJobToPaidDriver: an agent handing its own job to a
// cloud driver is the case the cost guard exists for — refused with the
// plan's exact text, and the job keeps its driver.
func TestAgentRequeueOwnJobToPaidDriver(t *testing.T) {
	o, s, rec := testOps(t)
	seed(t, s, "mine", "local", "local")

	err := o.Requeue(Caller{ID: "local", Role: RoleAgent, JobID: "mine"}, "mine", RequeueOpts{Driver: "sonnet"})
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("want ErrForbidden, got %v", err)
	}
	if err.Error() != paidErrorText {
		t.Errorf("error text = %q, want exactly %q", err.Error(), paidErrorText)
	}
	j, err := o.Show(owner, "mine")
	if err != nil {
		t.Fatal(err)
	}
	if j.Driver != "local" {
		t.Errorf("driver = %q, want local (nothing may be written on a refusal)", j.Driver)
	}
	if len(rec.entries) != 1 || rec.entries[0].OK {
		t.Fatalf("want one refused audit entry, got %+v", rec.entries)
	}
}

// TestOwnerRequeue: driver, class and priority all land, and the job is
// ready again.
func TestOwnerRequeue(t *testing.T) {
	o, s, _ := testOps(t)
	seed(t, s, "job1", "igpu", "nathan-mac")
	prio := 5

	if err := o.Requeue(owner, "job1", RequeueOpts{Driver: "local", Class: agentjob.ClassFix, Priority: &prio}); err != nil {
		t.Fatal(err)
	}
	j, err := o.Show(owner, "job1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Driver != "local" {
		t.Errorf("driver = %q, want local", j.Driver)
	}
	if j.Class != agentjob.ClassFix {
		t.Errorf("class = %q, want fix", j.Class)
	}
	if j.Priority != 5 {
		t.Errorf("priority = %d, want 5", j.Priority)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("status = %q, want ready", j.Status)
	}
}

// TestRequeueKeepsWhatItIsNotGiven: an empty option keeps the job's current
// value, so a requeue that only re-drives does not reset class or priority.
func TestRequeueKeepsWhatItIsNotGiven(t *testing.T) {
	o, s, _ := testOps(t)
	seed(t, s, "job1", "igpu", "nathan-mac")

	if err := o.Requeue(owner, "job1", RequeueOpts{Driver: "igpu"}); err != nil {
		t.Fatal(err)
	}
	j, err := o.Show(owner, "job1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Class != agentjob.ClassBuild || j.Priority != 5 {
		t.Errorf("class/priority = %q/%d, want build/5", j.Class, j.Priority)
	}
}

// TestSkip: skip takes the job out of the queue for good.
func TestSkip(t *testing.T) {
	o, s, _ := testOps(t)
	seed(t, s, "job1", "local", "nathan-mac")

	if err := o.Skip(owner, "job1"); err != nil {
		t.Fatal(err)
	}
	j, err := o.Show(owner, "job1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Skipped {
		t.Errorf("status = %q, want skipped", j.Status)
	}
}

// TestHoldReleaseRoundTrip and TestStopRunning: the two operations with a
// state precondition, on jobs in the state they need.
func TestHoldReleaseRoundTrip(t *testing.T) {
	o, s, _ := testOps(t)
	seed(t, s, "job1", "local", "nathan-mac")

	if err := o.Hold(owner, "job1", "waiting on Nathan"); err != nil {
		t.Fatal(err)
	}
	j, err := o.Show(owner, "job1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Parked || !j.Held || j.HeldReason != "waiting on Nathan" {
		t.Fatalf("after hold: status=%q held=%v reason=%q", j.Status, j.Held, j.HeldReason)
	}
	if err := o.Release(owner, "job1"); err != nil {
		t.Fatal(err)
	}
	j, err = o.Show(owner, "job1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready || j.Held {
		t.Errorf("after release: status=%q held=%v, want ready and not held", j.Status, j.Held)
	}
}

func TestStopRunning(t *testing.T) {
	o, s, _ := testOps(t)
	seed(t, s, "job1", "local", "nathan-mac")
	if err := s.SetStatus("job1", agentjob.State{Status: agentjob.Running}); err != nil {
		t.Fatal(err)
	}
	if err := o.Stop(owner, "job1"); err != nil {
		t.Fatal(err)
	}
	j, err := o.Show(owner, "job1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Parked {
		t.Errorf("status = %q, want parked", j.Status)
	}
}

// TestAuditOneEntryPerWrite: every write op records exactly one entry, with
// the op, the job and the caller on it. Reads record nothing — the dashboard
// polls the queue every few seconds.
func TestAuditOneEntryPerWrite(t *testing.T) {
	cases := []struct {
		name string
		job  string
		run  func(o *Ops, s *agentjob.Store, c Caller) error
	}{
		{"add", "aud-add", func(o *Ops, s *agentjob.Store, c Caller) error {
			_, err := o.Add(c, agentjob.Spec{ID: "aud-add", Title: "T", Driver: "local"})
			return err
		}},
		{"requeue", "aud-job", func(o *Ops, s *agentjob.Store, c Caller) error {
			return o.Requeue(c, "aud-job", RequeueOpts{Driver: "local"})
		}},
		{"skip", "aud-job", func(o *Ops, s *agentjob.Store, c Caller) error {
			return o.Skip(c, "aud-job")
		}},
		{"hold", "aud-job", func(o *Ops, s *agentjob.Store, c Caller) error {
			return o.Hold(c, "aud-job", "later")
		}},
		{"release", "aud-job", func(o *Ops, s *agentjob.Store, c Caller) error {
			if err := o.Hold(c, "aud-job", "later"); err != nil {
				return err
			}
			return o.Release(c, "aud-job")
		}},
		{"stop", "aud-job", func(o *Ops, s *agentjob.Store, c Caller) error {
			if err := s.SetStatus("aud-job", agentjob.State{Status: agentjob.Running}); err != nil {
				return err
			}
			return o.Stop(c, "aud-job")
		}},
		{"message", "aud-job", func(o *Ops, s *agentjob.Store, c Caller) error {
			return o.Message(c, "aud-job", "keep going")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o, s, rec := testOps(t)
			if tc.name != "add" {
				seed(t, s, "aud-job", "local", owner.ID)
			}
			if err := tc.run(o, s, owner); err != nil {
				t.Fatal(err)
			}
			// The hold inside "release" records too, so count from the last.
			want := 1
			if tc.name == "release" {
				want = 2
			}
			if len(rec.entries) != want {
				t.Fatalf("got %d audit entries, want %d: %+v", len(rec.entries), want, rec.entries)
			}
			e := rec.entries[len(rec.entries)-1]
			if e.Op != tc.name {
				t.Errorf("op = %q, want %q", e.Op, tc.name)
			}
			if e.Job != tc.job {
				t.Errorf("job = %q, want %s", e.Job, tc.job)
			}
			if e.Caller != owner.ID || e.Role != RoleOwner {
				t.Errorf("caller = %q/%q, want %q/owner", e.Caller, e.Role, owner.ID)
			}
			if !e.OK || e.Error != "" {
				t.Errorf("ok = %v, error = %q", e.OK, e.Error)
			}
			if e.At.IsZero() {
				t.Error("entry has no timestamp")
			}
		})
	}
}

// TestReadsAreNotAudited: queue and show leave the log alone.
func TestReadsAreNotAudited(t *testing.T) {
	o, s, rec := testOps(t)
	seed(t, s, "job1", "local", owner.ID)

	if _, err := o.Queue(owner); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Show(owner, "job1"); err != nil {
		t.Fatal(err)
	}
	if len(rec.entries) != 0 {
		t.Errorf("reads recorded %+v", rec.entries)
	}
}

// TestRefusedWriteLeavesStoreAlone: a reader that cannot requeue changes
// nothing, and the refusal is still in the log.
func TestRefusedWriteLeavesStoreAlone(t *testing.T) {
	o, s, rec := testOps(t)
	seed(t, s, "job1", "igpu", owner.ID)

	if err := o.Requeue(reader, "job1", RequeueOpts{Driver: "local"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("want ErrForbidden, got %v", err)
	}
	j, err := o.Show(owner, "job1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Driver != "igpu" || j.Status != agentjob.Ready {
		t.Errorf("driver/status = %q/%q, want igpu/ready", j.Driver, j.Status)
	}
	if len(rec.entries) != 1 || rec.entries[0].OK {
		t.Errorf("want one refused entry, got %+v", rec.entries)
	}
}

// TestAdd: the caller is recorded on the job, an agent cannot add on a paid
// driver, and an id already in the store is reported, not overwritten.
func TestAdd(t *testing.T) {
	o, _, _ := testOps(t)

	j, err := o.Add(agent, agentjob.Spec{ID: "agent-job", Title: "from an agent", Driver: "local"})
	if err != nil {
		t.Fatal(err)
	}
	if j.CreatedBy != agent.ID {
		t.Errorf("CreatedBy = %q, want %q", j.CreatedBy, agent.ID)
	}
	if _, err := o.Add(agent, agentjob.Spec{ID: "paid-job", Title: "cloud", Driver: "sonnet"}); !errors.Is(err, ErrForbidden) {
		t.Errorf("agent add on a paid driver: want ErrForbidden, got %v", err)
	}
	if _, err := o.Add(reader, agentjob.Spec{ID: "read-job", Title: "read", Driver: "local"}); !errors.Is(err, ErrForbidden) {
		t.Errorf("reader add: want ErrForbidden, got %v", err)
	}
	if _, err := o.Add(owner, agentjob.Spec{ID: "../escape", Title: "bad id"}); err == nil {
		t.Error("want an error for a job id that is not one path segment")
	}
	if _, err := o.Add(owner, agentjob.Spec{ID: "agent-job", Title: "again"}); !errors.Is(err, ErrExists) {
		t.Errorf("duplicate add: want ErrExists, got %v", err)
	}
	// The duplicate changed nothing: the original creator is still on it.
	got, err := o.Show(owner, "agent-job")
	if err != nil {
		t.Fatal(err)
	}
	if got.CreatedBy != agent.ID {
		t.Errorf("CreatedBy after a duplicate add = %q, want %q", got.CreatedBy, agent.ID)
	}
}

// TestMessageAppendsToTheJobLog: Message is the per-job conversation write
// (runtime/api/write.go's), not the agent inbox.
func TestMessageAppendsToTheJobLog(t *testing.T) {
	o, s, _ := testOps(t)
	seed(t, s, "job1", "local", owner.ID)

	if err := o.Message(agent, "job1", "the tests are green"); err != nil {
		t.Fatal(err)
	}
	msgs, err := s.Messages("job1")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("got %d messages, want 1", len(msgs))
	}
	if msgs[0].Role != "user" {
		t.Errorf("role = %q, want user", msgs[0].Role)
	}
	var text string
	if err := json.Unmarshal(msgs[0].Content, &text); err != nil {
		t.Fatalf("content is not a JSON string: %v", err)
	}
	if text != "the tests are green" {
		t.Errorf("content = %q", text)
	}
}

// TestQueueFiltersTheBacklog: only the active statuses come back, in List
// order.
func TestQueueFiltersTheBacklog(t *testing.T) {
	o, s, _ := testOps(t)
	seed(t, s, "ready1", "local", owner.ID)
	seed(t, s, "running1", "local", owner.ID)
	seed(t, s, "waiting1", "local", owner.ID)
	seed(t, s, "claimed1", "local", owner.ID)
	seed(t, s, "done1", "local", owner.ID)
	seed(t, s, "parked1", "local", owner.ID)

	states := map[string]string{
		"running1": agentjob.Running,
		"waiting1": agentjob.Waiting,
		"claimed1": agentjob.Claimed,
		"done1":    agentjob.Done,
		"parked1":  agentjob.Parked,
	}
	for id, st := range states {
		if err := s.SetStatus(id, agentjob.State{Status: st}); err != nil {
			t.Fatal(err)
		}
	}

	jobs, err := o.Queue(owner)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, j := range jobs {
		seen[j.ID] = true
	}
	for _, id := range []string{"ready1", "running1", "waiting1", "claimed1"} {
		if !seen[id] {
			t.Errorf("%s is in the queue but missing", id)
		}
	}
	for _, id := range []string{"done1", "parked1"} {
		if seen[id] {
			t.Errorf("%s is not in the active queue but came back", id)
		}
	}
	// List order is kept: every ready job precedes the running one only if
	// the store says so, so compare against List's own order.
	all, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, j := range all {
		if seen[j.ID] {
			want = append(want, j.ID)
		}
	}
	var got []string
	for _, j := range jobs {
		got = append(got, j.ID)
	}
	if len(want) != len(got) {
		t.Fatalf("order: got %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("order: got %v, want %v", got, want)
		}
	}
}

// TestRequeueLiveRound: a job whose round is still live is not put back by
// anybody else (PR #467); the round itself may hand its own job off, and
// that is marked so the finish keeps it ready.
func TestRequeueLiveRound(t *testing.T) {
	o, s, _ := testOps(t)
	seed(t, s, "live1", "local", owner.ID)

	_, rl, err := s.ClaimHeld("live1", "round-1", "local", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer rl.Release()

	err = o.Requeue(owner, "live1", RequeueOpts{Driver: "igpu"})
	if err == nil {
		t.Fatal("want a refusal for a job in a live round")
	}
	j, err := o.Show(owner, "live1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Driver != "local" {
		t.Errorf("driver = %q, want local — nothing may be written", j.Driver)
	}

	// The round's own requeue: allowed, and marked.
	if err := o.Requeue(Caller{ID: owner.ID, Role: RoleOwner, JobID: "live1"}, "live1", RequeueOpts{Driver: "igpu"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadFile("live1", "self-requeue"); err != nil {
		t.Errorf("self-requeue marker not written: %v", err)
	}
}

// TestBadID: an id that is not one path segment never reaches the store.
func TestBadID(t *testing.T) {
	o, s, _ := testOps(t)
	seed(t, s, "job1", "local", owner.ID)

	if _, err := o.Show(owner, "../etc/passwd"); err == nil {
		t.Error("Show: want an error for a traversing id")
	}
	if err := o.Skip(owner, "../etc/passwd"); err == nil {
		t.Error("Skip: want an error for a traversing id")
	}
	if err := o.Message(owner, "nope/../job1", "text"); err == nil {
		t.Error("Message: want an error for a traversing id")
	}
}
