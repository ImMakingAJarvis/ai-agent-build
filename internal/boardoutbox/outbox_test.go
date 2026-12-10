package boardoutbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
)

// --- fake Plane ------------------------------------------------------------------

// fakePlane serves the handful of v1 endpoints the syncer uses: two
// projects (ELR, TST) with a few items and the standard states. Writes
// are logged in arrival order; fail queues canned error replies per
// request kind ("comment", "state", "list").
type fakePlane struct {
	mu     sync.Mutex
	items  map[string]*plane.WorkItem // item id -> item
	log    []string                   // "comment ELR-1 <html>", "state ELR-1 Done"
	calls  map[string]int             // request kind -> count
	fail   map[string][]failReply
	states []plane.State
}

type failReply struct {
	status     int
	retryAfter string
}

var projects = []plane.Project{
	{ID: "p-elr", Name: "Event-Loop Agent Runtime", Identifier: "ELR"},
	{ID: "p-tst", Name: "Test", Identifier: "TST"},
}

func newFakePlane() *fakePlane {
	f := &fakePlane{
		items: map[string]*plane.WorkItem{},
		calls: map[string]int{},
		fail:  map[string][]failReply{},
		states: []plane.State{
			{ID: "s-backlog", Name: "Backlog"}, {ID: "s-ready", Name: "Ready"},
			{ID: "s-prog", Name: "In Progress"}, {ID: "s-done", Name: "Done"},
		},
	}
	for _, p := range projects {
		for seq := 1; seq <= 3; seq++ {
			id := fmt.Sprintf("%s-i%d", p.ID, seq)
			f.items[id] = &plane.WorkItem{ID: id, SequenceID: seq, State: "s-backlog", Name: id}
		}
	}
	return f
}

func (f *fakePlane) failNext(kind string, replies ...failReply) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[kind] = append(f.fail[kind], replies...)
}

func (f *fakePlane) writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.log...)
}

func (f *fakePlane) count(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[kind]
}

func (f *fakePlane) ref(itemID string) string {
	for _, p := range projects {
		if strings.HasPrefix(itemID, p.ID+"-") {
			return fmt.Sprintf("%s-%d", p.Identifier, f.items[itemID].SequenceID)
		}
	}
	return itemID
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakePlane) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, "/api/v1/workspaces/testws")
		parts := strings.Split(strings.Trim(path, "/"), "/")
		kind := "list"
		switch {
		case r.Method == "POST" && strings.HasSuffix(path, "/comments/"):
			kind = "comment"
		case r.Method == "PATCH":
			kind = "state"
		}
		f.calls[kind]++
		if q := f.fail[kind]; len(q) > 0 {
			f.fail[kind] = q[1:]
			if q[0].retryAfter != "" {
				w.Header().Set("Retry-After", q[0].retryAfter)
			}
			w.WriteHeader(q[0].status)
			fmt.Fprintf(w, `{"error":"canned %d"}`, q[0].status)
			return
		}
		body, _ := io.ReadAll(r.Body)
		switch {
		case r.Method == "GET" && len(parts) == 1: // projects/
			writeJSON(w, map[string]any{"results": projects})
		case r.Method == "GET" && len(parts) == 2: // projects/<id>/
			for _, p := range projects {
				if p.ID == parts[1] {
					writeJSON(w, p)
					return
				}
			}
			w.WriteHeader(404)
		case r.Method == "GET" && len(parts) == 3 && parts[2] == "states":
			writeJSON(w, map[string]any{"results": f.states})
		case r.Method == "GET" && len(parts) == 3 && parts[2] == "work-items":
			var out []plane.WorkItem
			for id, it := range f.items {
				if strings.HasPrefix(id, parts[1]+"-") {
					out = append(out, *it)
				}
			}
			writeJSON(w, out)
		case kind == "state":
			var req struct {
				State string `json:"state"`
			}
			_ = json.Unmarshal(body, &req)
			it := f.items[parts[3]]
			it.State = req.State
			name := req.State
			for _, s := range f.states {
				if s.ID == req.State {
					name = s.Name
				}
			}
			f.log = append(f.log, "state "+f.ref(it.ID)+" "+name)
			writeJSON(w, it)
		case kind == "comment":
			var req struct {
				HTML string `json:"comment_html"`
			}
			_ = json.Unmarshal(body, &req)
			f.log = append(f.log, "comment "+f.ref(parts[3])+" "+req.HTML)
			writeJSON(w, plane.Comment{ID: fmt.Sprintf("c%d", len(f.log)), CommentHTML: req.HTML})
		default:
			w.WriteHeader(404)
		}
	})
}

// --- harness ---------------------------------------------------------------------

type harness struct {
	t    *testing.T
	ob   *Outbox
	fake *fakePlane
	s    *Syncer
	now  time.Time
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	ob, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakePlane()
	srv := httptest.NewServer(fake.handler())
	t.Cleanup(srv.Close)
	c, err := plane.New(plane.Config{BaseURL: srv.URL, APIKey: "k", Workspace: "testws", MaxRateAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, ob: ob, fake: fake, now: time.Now()}
	h.s = &Syncer{Outbox: ob, Client: c, Gap: -1, Now: func() time.Time { return h.now }}
	return h
}

func (h *harness) comment(item, text string) Write {
	h.t.Helper()
	w, err := h.ob.Enqueue(Write{Op: OpComment, Item: item, HTML: "<p>" + text + "</p>"})
	if err != nil {
		h.t.Fatal(err)
	}
	return w
}

func (h *harness) state(item, st string) Write {
	h.t.Helper()
	w, err := h.ob.Enqueue(Write{Op: OpState, Item: item, State: st})
	if err != nil {
		h.t.Fatal(err)
	}
	return w
}

func (h *harness) drain() PassResult {
	h.t.Helper()
	res, err := h.s.Drain(context.Background())
	if err != nil {
		h.t.Fatalf("Drain: %v", err)
	}
	return res
}

func (h *harness) pending() []Write {
	h.t.Helper()
	ws, err := h.ob.Pending()
	if err != nil {
		h.t.Fatal(err)
	}
	return ws
}

func (h *harness) dead() []Write {
	h.t.Helper()
	ws, err := h.ob.Dead()
	if err != nil {
		h.t.Fatal(err)
	}
	return ws
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// --- outbox ----------------------------------------------------------------------

func TestEnqueueIsAtomicAndDurable(t *testing.T) {
	ob, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w, err := ob.Enqueue(Write{Op: OpComment, Item: "ELR-69", HTML: "<p>x</p>", Source: "test"})
	if err != nil {
		t.Fatal(err)
	}
	// The write is a complete JSON file under pending/, named by its id.
	b, err := os.ReadFile(filepath.Join(ob.Path(), "pending", w.ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var got Write
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("pending file is not valid JSON: %v", err)
	}
	if got.ID != w.ID || got.Item != "ELR-69" || got.Created.IsZero() {
		t.Fatalf("round-trip = %+v", got)
	}
	// Nothing is left behind in the staging dir.
	if left, _ := os.ReadDir(filepath.Join(ob.Path(), "tmp")); len(left) != 0 {
		t.Fatalf("tmp/ not empty after enqueue: %d entries", len(left))
	}
	// A half-written staging file (a crash mid-write) is never read as a
	// pending write.
	if err := os.WriteFile(filepath.Join(ob.Path(), "tmp", "x.json"), []byte(`{"id":`), 0o644); err != nil {
		t.Fatal(err)
	}
	ws, err := ob.Pending()
	if err != nil || len(ws) != 1 {
		t.Fatalf("Pending = %d writes, %v; want 1", len(ws), err)
	}
}

func TestEnqueueValidates(t *testing.T) {
	ob, _ := Open(t.TempDir())
	for _, w := range []Write{
		{Op: OpComment, Item: "ELR-1"},           // no comment
		{Op: OpState, Item: "ELR-1"},             // no state
		{Op: OpComment, HTML: "<p>x</p>"},        // no item
		{Op: "delete", Item: "ELR-1", HTML: "x"}, // unknown op
	} {
		if _, err := ob.Enqueue(w); err == nil {
			t.Errorf("Enqueue(%+v) succeeded, want error", w)
		}
	}
	if ws, _ := ob.Pending(); len(ws) != 0 {
		t.Fatalf("invalid writes were queued: %d", len(ws))
	}
}

func TestIDsSortInEnqueueOrder(t *testing.T) {
	ob, _ := Open(t.TempDir())
	var want []string
	for i := 0; i < 50; i++ {
		w, err := ob.Enqueue(Write{Op: OpComment, Item: "ELR-1", HTML: fmt.Sprint(i)})
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, w.ID)
	}
	ws, _ := ob.Pending()
	var got []string
	for _, w := range ws {
		got = append(got, w.ID)
	}
	if !equal(got, want) {
		t.Fatal("Pending order differs from enqueue order")
	}
}

func TestKey(t *testing.T) {
	cases := map[string]Write{
		"ELR-69":    {Item: "elr-69", Project: "AAB"},
		"AAB/43":    {Item: "43", Project: "aab"},
		"AAB/0f-ab": {Item: "0F-AB", Project: "AAB"},
	}
	for want, w := range cases {
		if got := w.Key(); got != want {
			t.Errorf("Key(%+v) = %q, want %q", w, got, want)
		}
	}
}

// --- syncer ----------------------------------------------------------------------

func TestDrainKeepsOrderPerItem(t *testing.T) {
	h := newHarness(t)
	h.comment("ELR-1", "a1")
	h.comment("TST-2", "b1")
	h.state("elr-1", "in progress") // case-insensitive ref and state
	h.comment("ELR-1", "a2")
	h.comment("TST-2", "b2")

	res := h.drain()
	if res.Sent != 5 || res.Dead != 0 || res.Failed != 0 {
		t.Fatalf("pass = %+v, want 5 sent", res)
	}
	var elr, tst []string
	for _, l := range h.fake.writes() {
		if strings.Contains(l, "ELR-1") {
			elr = append(elr, l)
		} else {
			tst = append(tst, l)
		}
	}
	if want := []string{"comment ELR-1 <p>a1</p>", "state ELR-1 In Progress", "comment ELR-1 <p>a2</p>"}; !equal(elr, want) {
		t.Errorf("ELR-1 writes = %q, want %q", elr, want)
	}
	if want := []string{"comment TST-2 <p>b1</p>", "comment TST-2 <p>b2</p>"}; !equal(tst, want) {
		t.Errorf("TST-2 writes = %q, want %q", tst, want)
	}
	if p := h.pending(); len(p) != 0 {
		t.Fatalf("%d writes still pending", len(p))
	}
	// One pass resolves the project list and each item once, not per write.
	if n := h.fake.count("list"); n > 8 {
		t.Errorf("%d list calls for 5 writes on 2 items; lookups are not cached", n)
	}
}

func TestDrainCoalescesStateMoves(t *testing.T) {
	h := newHarness(t)
	h.state("ELR-2", "Ready")
	h.state("ELR-2", "In Progress")
	h.comment("ELR-2", "working")
	h.state("ELR-2", "Done")
	h.state("TST-1", "Ready") // another item's move is not coalesced away

	res := h.drain()
	if res.Coalesced != 2 {
		t.Fatalf("Coalesced = %d, want 2", res.Coalesced)
	}
	got := h.fake.writes()
	want := []string{"comment ELR-2 <p>working</p>", "state ELR-2 Done", "state TST-1 Ready"}
	if !equal(got, want) {
		t.Fatalf("writes = %q, want %q", got, want)
	}
	if h.fake.count("state") != 2 {
		t.Fatalf("%d PATCHes, want 2", h.fake.count("state"))
	}
}

func TestDrainSkipsNoOpStateMove(t *testing.T) {
	h := newHarness(t)
	h.state("ELR-3", "Backlog") // already there
	if res := h.drain(); res.Sent != 1 {
		t.Fatalf("pass = %+v", res)
	}
	if n := h.fake.count("state"); n != 0 {
		t.Fatalf("%d PATCHes for a no-op move, want 0", n)
	}
}

func TestDrainHonoursRetryAfter(t *testing.T) {
	h := newHarness(t)
	h.comment("ELR-1", "one")
	h.comment("TST-1", "two")
	h.fake.failNext("comment", failReply{status: 429, retryAfter: "7"})

	res := h.drain()
	if res.RateLimited != 7*time.Second {
		t.Fatalf("RateLimited = %v, want 7s (from Retry-After)", res.RateLimited)
	}
	if res.Sent != 0 || len(h.pending()) != 2 {
		t.Fatalf("pass = %+v, pending %d; a 429 must keep every write", res, len(h.pending()))
	}
	// The whole pass stopped at the 429: the second item was not tried.
	if n := h.fake.count("comment"); n != 1 {
		t.Fatalf("%d comment POSTs, want 1", n)
	}

	// Inside the window a pass makes no Plane call at all.
	h.now = h.now.Add(3 * time.Second)
	before := h.fake.count("list") + h.fake.count("comment")
	res = h.drain()
	if res.RateLimited != 4*time.Second {
		t.Fatalf("RateLimited inside window = %v, want 4s left", res.RateLimited)
	}
	if after := h.fake.count("list") + h.fake.count("comment"); after != before {
		t.Fatalf("pass inside the Retry-After window called Plane %d times", after-before)
	}

	// After the window everything goes through, in order.
	h.now = h.now.Add(5 * time.Second)
	if res = h.drain(); res.Sent != 2 {
		t.Fatalf("after window: %+v", res)
	}
	if got, want := h.fake.writes(), []string{"comment ELR-1 <p>one</p>", "comment TST-1 <p>two</p>"}; !equal(got, want) {
		t.Fatalf("writes = %q, want %q", got, want)
	}
}

func TestDrain429WithoutRetryAfterUsesDefaultPause(t *testing.T) {
	h := newHarness(t)
	h.comment("ELR-1", "x")
	h.fake.failNext("comment", failReply{status: 429})
	if res := h.drain(); res.RateLimited != 30*time.Second {
		t.Fatalf("RateLimited = %v, want the 30s default", res.RateLimited)
	}
}

func TestRunSleepsRetryAfter(t *testing.T) {
	h := newHarness(t)
	h.comment("ELR-1", "x")
	h.fake.failNext("comment", failReply{status: 429, retryAfter: "12"})
	ctx, cancel := context.WithCancel(context.Background())
	var slept []time.Duration
	h.s.Interval = time.Second
	h.s.Sleep = func(ctx context.Context, d time.Duration) error {
		slept = append(slept, d)
		h.now = h.now.Add(d)
		if len(slept) == 3 {
			cancel()
			return ctx.Err()
		}
		return nil
	}
	_ = h.s.Run(ctx)
	if len(slept) < 2 || slept[0] != 12*time.Second || slept[1] != time.Second {
		t.Fatalf("Run slept %v, want [12s 1s ...]", slept)
	}
	if got := h.fake.writes(); len(got) != 1 {
		t.Fatalf("writes after Run = %q, want the comment delivered", got)
	}
	if st := h.s.Status(); st.Sent != 1 || st.Pending != 0 {
		t.Fatalf("Status = %+v", st)
	}
}

func TestDrainDeadLettersPermanentErrors(t *testing.T) {
	h := newHarness(t)
	h.state("ELR-1", "No Such State") // unknown state: never retried
	h.comment("ELR-1", "rejected")    // Plane answers 400
	h.comment("ELR-1", "after")       // a dead write does not block the item
	h.comment("ELR-99", "no item")    // unknown item
	h.fake.failNext("comment", failReply{status: 400})

	res := h.drain()
	if res.Dead != 3 || res.Sent != 1 {
		t.Fatalf("pass = %+v, want 3 dead, 1 sent", res)
	}
	if got, want := h.fake.writes(), []string{"comment ELR-1 <p>after</p>"}; !equal(got, want) {
		t.Fatalf("writes = %q, want %q", got, want)
	}
	dead := h.dead()
	if len(dead) != 3 {
		t.Fatalf("dead = %d, want 3", len(dead))
	}
	for _, w := range dead {
		if w.LastError == "" || w.DeadAt.IsZero() {
			t.Errorf("dead write %s has no error/time: %+v", w.ID, w)
		}
	}
	if !strings.Contains(dead[1].LastError, "HTTP 400") {
		t.Errorf("400 dead write error = %q", dead[1].LastError)
	}
	// Dead writes are not retried by later passes.
	calls := h.fake.count("comment")
	h.now = h.now.Add(time.Hour)
	h.drain()
	if h.fake.count("comment") != calls {
		t.Fatal("a later pass retried a dead-lettered write")
	}

	// Requeue puts them back for another try.
	n, err := h.ob.Requeue()
	if err != nil || n != 3 {
		t.Fatalf("Requeue = %d, %v", n, err)
	}
	if p := h.pending(); len(p) != 3 || p[0].LastError != "" || p[0].Attempts != 0 {
		t.Fatalf("requeued = %+v", p)
	}
}

func TestDrainRetriesTransientErrorsInOrder(t *testing.T) {
	h := newHarness(t)
	h.comment("ELR-1", "first")
	h.comment("ELR-1", "second")
	h.comment("TST-1", "other")
	h.fake.failNext("comment", failReply{status: 502})

	res := h.drain()
	if res.Failed != 1 || res.Sent != 1 || res.Dead != 0 {
		t.Fatalf("pass = %+v, want 1 failed (ELR-1 held), 1 sent (TST-1)", res)
	}
	p := h.pending()
	if len(p) != 2 {
		t.Fatalf("pending = %d, want ELR-1's two writes", len(p))
	}
	if p[0].Attempts != 1 || !strings.Contains(p[0].LastError, "HTTP 502") || !p[0].NextTry.After(h.now) {
		t.Fatalf("failed write bookkeeping = %+v", p[0])
	}
	// Before NextTry the item stays parked.
	if res := h.drain(); res.Sent != 0 {
		t.Fatalf("pass before NextTry sent %d", res.Sent)
	}
	h.now = p[0].NextTry.Add(time.Second)
	if res := h.drain(); res.Sent != 2 {
		t.Fatalf("retry pass = %+v", res)
	}
	want := []string{"comment TST-1 <p>other</p>", "comment ELR-1 <p>first</p>", "comment ELR-1 <p>second</p>"}
	if got := h.fake.writes(); !equal(got, want) {
		t.Fatalf("writes = %q, want %q", got, want)
	}
}

func TestDrainGivesUpAfterMaxAge(t *testing.T) {
	h := newHarness(t)
	h.s.MaxAge = time.Hour
	h.comment("ELR-1", "x")
	h.now = h.now.Add(2 * time.Hour)
	h.fake.failNext("comment", failReply{status: 503})
	if res := h.drain(); res.Dead != 1 {
		t.Fatalf("pass = %+v, want the stale write dead-lettered", res)
	}
	if d := h.dead(); len(d) != 1 || !strings.Contains(d[0].LastError, "gave up") {
		t.Fatalf("dead = %+v", d)
	}
}

func TestDrainQuarantinesCorruptFiles(t *testing.T) {
	h := newHarness(t)
	h.comment("ELR-1", "ok")
	if err := os.WriteFile(filepath.Join(h.ob.Path(), "pending", "0000000000000000001-bad.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := h.drain()
	if res.Sent != 1 || res.Dead != 1 {
		t.Fatalf("pass = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(h.ob.Path(), "dead", "0000000000000000001-bad.json")); err != nil {
		t.Fatalf("corrupt file not moved to dead/: %v", err)
	}
}

func TestDepth(t *testing.T) {
	h := newHarness(t)
	h.comment("ELR-1", "a")
	h.comment("ELR-1", "b")
	h.fake.failNext("comment", failReply{status: 404})
	h.comment("ELR-2", "c")
	d, err := h.ob.Depth(time.Now().Add(time.Minute))
	if err != nil || d.Pending != 3 || d.Dead != 0 || d.OldestPending < 59*time.Second {
		t.Fatalf("Depth = %+v, %v", d, err)
	}
	h.drain()
	st := h.s.Status()
	if st.Pending != 0 || st.Dead != 1 || st.Sent != 2 || st.DeadTotal != 1 {
		t.Fatalf("Status = %+v", st)
	}
}

func TestPermanent(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{&plane.APIError{Status: 400}, true},
		{&plane.APIError{Status: 404}, true},
		{&plane.APIError{Status: 409}, true},
		{&plane.APIError{Status: 429}, false},
		{&plane.APIError{Status: 408}, false},
		{&plane.APIError{Status: 500}, false},
		{fmt.Errorf("wrap: %w", plane.ErrNotFound), true},
		{errors.New("dial tcp: connection refused"), false},
	}
	for _, tc := range cases {
		if got := permanent(tc.err); got != tc.want {
			t.Errorf("permanent(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestBackoff(t *testing.T) {
	if backoff(1) != 5*time.Second || backoff(2) != 10*time.Second || backoff(20) != 10*time.Minute {
		t.Fatalf("backoff = %v %v %v", backoff(1), backoff(2), backoff(20))
	}
}

func TestSyncerLockIsExclusive(t *testing.T) {
	ob, _ := Open(t.TempDir())
	unlock, err := ob.LockSyncer()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ob.LockSyncer(); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock = %v, want ErrLocked", err)
	}
	unlock()
	unlock2, err := ob.LockSyncer()
	if err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	unlock2()
}
