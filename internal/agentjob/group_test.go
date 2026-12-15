// group_test.go — epic heads, round-robin and back-off (plan pq-2).
package agentjob

import (
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

func TestGroupDerivation(t *testing.T) {
	cases := []struct {
		sp   Spec
		want string
	}{
		{Spec{ID: "T2I-3"}, "T2I"},
		{Spec{ID: "livekit-3"}, "livekit"},
		{Spec{ID: "pf-2"}, "pf"},
		{Spec{ID: "fix-login"}, "fix-login"},          // one-off: its own group
		{Spec{ID: "chat-1797133032-94c0"}, "chat"},    // prefix before first -<digit>
		{Spec{ID: "1-x"}, "1-x"},                      // no letter-prefix rule needed
		{Spec{ID: "a-"}, "a-"},                        // trailing dash, no digit
		{Spec{ID: "x-1", Epic: "epic-x"}, "epic-x"},   // Epic field wins
		{Spec{ID: "solo"}, "solo"},                    // bare id
	}
	for _, c := range cases {
		if got := c.sp.Group(); got != c.want {
			t.Errorf("Group(%q) = %q, want %q", c.sp.ID, got, c.want)
		}
	}
}

// writeServed stamps the round-robin clock, so it is distinct even when
// the whole test runs inside one second. It goes through the settings seam
// (putSetting), not the file alone: in db mode store_settings is the truth
// and ServedTimes never sees a file-only stamp; in files mode putSetting
// writes the same bytes the file stamp did.
func writeServed(t *testing.T, s *Store, served map[string]time.Time) {
	t.Helper()
	raw := map[string]string{}
	for g, ts := range served {
		raw[g] = ts.UTC().Format(time.RFC3339)
	}
	if err := s.putSetting(settingServed, raw); err != nil {
		t.Fatal(err)
	}
}

func TestPickAlternatesTwoGroups(t *testing.T) {
	s := newStore(t)
	now := time.Now().UTC()
	ingest(t, s, Spec{ID: "livekit-1", CreatedAt: now})
	ingest(t, s, Spec{ID: "livekit-2", CreatedAt: now.Add(time.Minute)})
	ingest(t, s, Spec{ID: "pf-1", CreatedAt: now.Add(2 * time.Minute)})
	ingest(t, s, Spec{ID: "pf-2", CreatedAt: now.Add(3 * time.Minute)})

	// Neither group served: List order decides — livekit first. Then each
	// claim moves its group's clock; the other group (never served, or
	// served longer ago) is next.
	want := []string{"livekit-1", "pf-1", "livekit-2", "pf-2"}
	for i, w := range want {
		j, err := s.Next()
		if err != nil {
			t.Fatal(err)
		}
		if j == nil || j.ID != w {
			t.Fatalf("pick %d: want %s, got %v", i, w, j)
		}
		if _, err := s.Claim(j.ID, "r", "local", 0); err != nil {
			t.Fatal(err)
		}
		// Stamp the clock by hand: after each claim, the just-claimed
		// group's clock is strictly newer than the other group's.
		served := map[string]time.Time{}
		g := j.Group()
		served[g] = now.Add(time.Duration(i+1) * time.Minute)
		if g == "livekit" {
			served["pf"] = now.Add(time.Duration(i) * time.Minute)
		} else {
			served["livekit"] = now.Add(time.Duration(i) * time.Minute)
		}
		writeServed(t, s, served)
	}
}

func TestPickSkipsGroupAtCap(t *testing.T) {
	s := newStore(t)
	now := time.Now().UTC()
	ingest(t, s, Spec{ID: "a-1", CreatedAt: now})
	ingest(t, s, Spec{ID: "a-2", CreatedAt: now.Add(time.Minute)})
	ingest(t, s, Spec{ID: "a-3", CreatedAt: now.Add(2 * time.Minute)})
	ingest(t, s, Spec{ID: "b-1", CreatedAt: now.Add(3 * time.Minute)})
	// Two of group a in flight (this process is alive, so Recover keeps
	// the claims): the default cap of 2 skips group a entirely.
	if err := s.SetStatus("a-1", State{Status: Running, PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus("a-2", State{Status: Running, PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	j, err := s.Next()
	if err != nil || j == nil || j.ID != "b-1" {
		t.Fatalf("cap 2: want b-1, got %v (err %v)", j, err)
	}
	// Cap 3: group a is no longer capped; a-3 is its best (earliest).
	if err := s.SetPerEpicParallel(3); err != nil {
		t.Fatal(err)
	}
	if got := s.PerEpicParallel(); got != 3 {
		t.Fatalf("PerEpicParallel = %d, want 3", got)
	}
	j, err = s.Next()
	if err != nil || j == nil || j.ID != "a-3" {
		t.Fatalf("cap 3: want a-3, got %v (err %v)", j, err)
	}
	// Cap 1: both groups are at cap (a has 2 running, b would have 1 —
	// b-1 is not in flight, so b still runs; a is skipped).
	if err := s.SetPerEpicParallel(1); err != nil {
		t.Fatal(err)
	}
	j, err = s.Next()
	if err != nil || j == nil || j.ID != "b-1" {
		t.Fatalf("cap 1: want b-1, got %v (err %v)", j, err)
	}
	// An invalid cap falls back to the default, never wedges. Through the
	// settings seam so the db modes corrupt store_settings too — a file-only
	// stamp changes nothing they read.
	if err := s.putSetting(settingPerEpicParallel, 0); err != nil {
		t.Fatal(err)
	}
	if got := s.PerEpicParallel(); got != DefaultPerEpicParallel {
		t.Fatalf("invalid cap: want %d, got %d", DefaultPerEpicParallel, got)
	}
	if err := s.SetPerEpicParallel(0); err == nil {
		t.Fatal("SetPerEpicParallel(0) should fail")
	}
}

func TestPriorityBeatsRoundRobin(t *testing.T) {
	// Priority wins across groups: group a was served more recently
	// (round-robin would pick z), but a's job outranks z's.
	s := newStore(t)
	now := time.Now().UTC()
	ingest(t, s, Spec{ID: "z-1", Priority: 1, CreatedAt: now})
	ingest(t, s, Spec{ID: "a-1", Priority: 50, CreatedAt: now.Add(time.Minute)})
	writeServed(t, s, map[string]time.Time{"z": now.Add(-time.Hour), "a": now})
	j, err := s.Next()
	if err != nil || j == nil || j.ID != "a-1" {
		t.Fatalf("priority: want a-1, got %v (err %v)", j, err)
	}

	// Band beats both: a fix job in the recently-served group outranks a
	// high-priority build in the older-served group.
	s2 := newStore(t)
	ingest(t, s2, Spec{ID: "buildg-1", Class: "build", Priority: 1000, CreatedAt: now})
	ingest(t, s2, Spec{ID: "fixg-1", Class: "fix", Priority: 1, CreatedAt: now.Add(time.Minute)})
	writeServed(t, s2, map[string]time.Time{"buildg": now.Add(-time.Hour), "fixg": now})
	j, err = s2.Next()
	if err != nil || j == nil || j.ID != "fixg-1" {
		t.Fatalf("band: want fixg-1, got %v (err %v)", j, err)
	}
}

func TestNotBeforeHonouredAndCleared(t *testing.T) {
	s := newStore(t)
	// not_before is stored as RFC3339 (second precision); truncate so the
	// equality checks below hold.
	now := time.Now().UTC().Truncate(time.Second)
	ingest(t, s, Spec{ID: "a-1", CreatedAt: now})
	ingest(t, s, Spec{ID: "b-1", CreatedAt: now.Add(time.Minute)})

	// Durations: 5m, then doubling to the 30m cap.
	for step, want := range map[int]time.Duration{0: 5 * time.Minute, 1: 10 * time.Minute, 2: 20 * time.Minute, 3: 30 * time.Minute, 9: 30 * time.Minute} {
		if got := backoffDuration(step); got != want {
			t.Fatalf("backoffDuration(%d) = %v, want %v", step, got, want)
		}
	}

	if err := s.MarkBackoff("a-1", "engine-down:local", now); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get("a-1")
	if err != nil {
		t.Fatal(err)
	}
	if j.NotBeforeReason != "engine-down:local" || j.BackoffStep != 1 {
		t.Fatalf("after MarkBackoff: %+v", j.State)
	}
	if tb, ok := j.NotBeforeTime(); !ok || !tb.Equal(now.Add(5*time.Minute)) {
		t.Fatalf("not_before = %v (%v), want %v", j.NotBefore, ok, now.Add(5*time.Minute))
	}
	// The backed-off job is not offered; b-1 is.
	pick, err := s.Next()
	if err != nil || pick == nil || pick.ID != "b-1" {
		t.Fatalf("want b-1 while a-1 is backed off, got %v (err %v)", pick, err)
	}
	// A second skip doubles the wait.
	if err := s.MarkBackoff("a-1", "engine-down:local", now); err != nil {
		t.Fatal(err)
	}
	j, _ = s.Get("a-1")
	if j.BackoffStep != 2 {
		t.Fatalf("step = %d, want 2", j.BackoffStep)
	}
	if tb, _ := j.NotBeforeTime(); !tb.Equal(now.Add(10 * time.Minute)) {
		t.Fatalf("not_before = %v, want %v", j.NotBefore, now.Add(10*time.Minute))
	}
	// An unparseable not_before never wedges the queue: the job is
	// offered as if it had no back-off.
	if err := s.SetStatus("a-1", State{Status: Ready, NotBefore: "garbage", NotBeforeReason: "engine-down:local"}); err != nil {
		t.Fatal(err)
	}
	pick, err = s.Next()
	if err != nil || pick == nil || pick.ID != "a-1" {
		t.Fatalf("unparseable not_before should not wedge: got %v (err %v)", pick, err)
	}
	// The resource came back: every job with that reason is cleared.
	if err := s.MarkBackoff("a-1", "engine-down:local", now); err != nil {
		t.Fatal(err)
	}
	n, err := s.ClearBackoffs("engine-down:local")
	if err != nil || n != 1 {
		t.Fatalf("ClearBackoffs = %d, %v; want 1, nil", n, err)
	}
	j, _ = s.Get("a-1")
	if j.NotBefore != "" || j.NotBeforeReason != "" || j.BackoffStep != 0 {
		t.Fatalf("after ClearBackoffs: %+v", j.State)
	}
	pick, err = s.Next()
	if err != nil || pick == nil || pick.ID != "a-1" {
		t.Fatalf("want a-1 after clear, got %v (err %v)", pick, err)
	}
	// MarkBackoff on a non-ready job is a no-op.
	if _, err := s.Claim("b-1", "r", "local", 0); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkBackoff("b-1", "game-hold", now); err != nil {
		t.Fatal(err)
	}
	j, _ = s.Get("b-1")
	if j.NotBefore != "" {
		t.Fatalf("claimed job should not back off: %+v", j.State)
	}
}

func TestOneOffsEachOwnGroup(t *testing.T) {
	s := newStore(t)
	now := time.Now().UTC()
	ingest(t, s, Spec{ID: "fix-login", CreatedAt: now})
	ingest(t, s, Spec{ID: "manual-task", CreatedAt: now.Add(time.Minute)})
	g := Spec{ID: "fix-login"}.Group()
	if g != "fix-login" {
		t.Fatalf("one-off group = %q", g)
	}
	j, err := s.Next()
	if err != nil || j == nil || j.ID != "fix-login" {
		t.Fatalf("want fix-login, got %v (err %v)", j, err)
	}
	if _, err := s.Claim(j.ID, "r", "local", 0); err != nil {
		t.Fatal(err)
	}
	// fix-login's group is served; manual-task (never served) is next —
	// its own group, not blocked by the claim.
	pick, err := s.Next()
	if err != nil || pick == nil || pick.ID != "manual-task" {
		t.Fatalf("want manual-task, got %v (err %v)", pick, err)
	}
	// Two chat jobs share the chat group (prefix before -<digit>).
	s2 := newStore(t)
	ingest(t, s2, Spec{ID: "chat-1797133032-94c0", CreatedAt: now})
	ingest(t, s2, Spec{ID: "chat-1797133032-aaaa", CreatedAt: now.Add(time.Minute)})
	g = Spec{ID: "chat-1797133032-94c0"}.Group()
	if g != "chat" {
		t.Fatalf("chat group = %q", g)
	}
	j, err = s2.Next()
	if err != nil || j == nil || j.ID != "chat-1797133032-94c0" {
		t.Fatalf("want chat-1797133032-94c0, got %v (err %v)", j, err)
	}
}

func TestClaimRecordsServed(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "livekit-1"})
	before := time.Now().UTC()
	if _, err := s.Claim("livekit-1", "r", "local", 0); err != nil {
		t.Fatal(err)
	}
	served, err := s.ServedTimes()
	if err != nil {
		t.Fatal(err)
	}
	ts, ok := served["livekit"]
	if !ok {
		t.Fatalf("group livekit not served: %v", served)
	}
	if ts.Before(before.Add(-time.Minute)) || ts.After(time.Now().UTC().Add(time.Minute)) {
		t.Fatalf("served time %v out of range", ts)
	}
	// A missing clock file answers empty, never an error.
	s2 := newStore(t)
	m, err := s2.ServedTimes()
	if err != nil || len(m) != 0 {
		t.Fatalf("ServedTimes on fresh store = %v, %v", m, err)
	}
}
// An uploaded plan job is the plan worker's: the agent lanes' picker skips
// it (tagged, or legacy JSON instructions with a plan trigger), while the
// task jobs the planner files from it are normal work.
func TestNextSkipsPlanWorkerJobs(t *testing.T) {
	s := newStore(t)
	ingest(t, s, Spec{ID: "plan-x-1", Title: "Plan: x", Source: "plan", Priority: 900,
		Instructions: `{"trigger":"plan_epic","store_id":"plan-x-1"}`})
	ingest(t, s, Spec{ID: "plan-y-1", Title: "Plan: y", Source: "plan", Priority: 800,
		Tags: []string{TagPlanWorker}, Instructions: "anything"})
	ingest(t, s, Spec{ID: "plan-x-1-t1", Title: "card", Source: "plan", Priority: 1,
		Instructions: "Build the thing. Acceptance check: `go test ./x/`"})
	j, err := s.Next()
	if err != nil {
		t.Fatal(err)
	}
	if j == nil || j.ID != "plan-x-1-t1" {
		t.Fatalf("Next = %v, want the task card plan-x-1-t1", j)
	}
	if !PlanWorkerOwned(Job{Spec: Spec{Instructions: `{ "trigger" : "replan_epic" }`}}) {
		t.Fatal("replan_epic JSON not matched")
	}
}

// TestMarkServedConcurrent: 50 claims across 50 distinct groups land at
// once and every stamp survives — each clock's read-modify-write cycle
// holds settings/.lock (updateSetting), so concurrent markServed calls
// serialise instead of dropping each other's groups (card pgq-8).
func TestMarkServedConcurrent(t *testing.T) {
	s := newStore(t)
	const n = 50
	now := time.Now().UTC()
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			j := Job{Spec: Spec{ID: fmt.Sprintf("conc-%d", i), Epic: fmt.Sprintf("E%d", i)}}
			errs[i] = s.markServed(j, now.Add(time.Duration(i)*time.Millisecond))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("markServed %d: %v", i, err)
		}
	}
	served, err := s.ServedTimes()
	if err != nil {
		t.Fatal(err)
	}
	if len(served) != n {
		t.Errorf("served clock holds %d groups, want %d", len(served), n)
	}
	for i := 0; i < n; i++ {
		g := fmt.Sprintf("E%d", i)
		if _, ok := served[g]; !ok {
			t.Errorf("group %s missing from the served clock", g)
		}
	}
	// Same owner on all 50: one entry, one winner's timestamp.
	owners, err := s.OwnerServedTimes()
	if err != nil {
		t.Fatal(err)
	}
	if len(owners) != 1 {
		t.Errorf("owner clock holds %d owners, want 1", len(owners))
	}
}
