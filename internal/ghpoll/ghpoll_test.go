package ghpoll

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func pr(n int, state, sha string, updated time.Time) PR {
	return PR{
		Number: n, UpdatedAt: updated, State: state, HeadSHA: sha, HeadRef: "jarvis/x",
		BaseRef: "main", Title: fmt.Sprintf("PR %d", n), URL: fmt.Sprintf("https://github.com/o/r/pull/%d", n),
		Author: "jarvis", Repo: "o/r", HeadRepo: "o/r",
	}
}

var t0 = time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

// --- diff rules ---------------------------------------------------------------

func TestUnseededStateRecordsWithoutEmitting(t *testing.T) {
	s := NewState("o/r")
	events := s.Update([]PR{pr(1, "open", "a", t0), pr(2, "closed", "b", t0.Add(time.Minute))})
	if len(events) != 0 {
		t.Fatalf("first poll emitted %d events, want 0 (a seed must not replay history): %+v", len(events), events)
	}
	if len(s.PRs) != 2 {
		t.Fatalf("state recorded %d PRs, want 2", len(s.PRs))
	}
	if s.PRs["1"].HeadSHA != "a" {
		t.Fatal("recorded PR 1 has the wrong head sha")
	}
}

func TestSeededStateEmitsNewPRs(t *testing.T) {
	s := NewState("o/r")
	s.Seeded = true
	events := s.Update([]PR{pr(7, "open", "aaa", t0)})
	if len(events) != 1 || events[0].Action != "opened" || events[0].PR.Number != 7 {
		t.Fatalf("want one opened event for PR 7, got %+v", events)
	}
}

func TestSeededStateEmitsMergedClosedForUnseenPR(t *testing.T) {
	s := NewState("o/r")
	s.Seeded = true
	p := pr(8, "closed", "bbb", t0)
	p.Merged = true
	events := s.Update([]PR{p})
	if len(events) != 1 || events[0].Action != "closed" {
		t.Fatalf("want one closed event, got %+v", events)
	}
	if !events[0].PR.Merged {
		t.Fatal("a merged PR must carry Merged so repo-refresh's filter accepts it")
	}
}

func TestNoEventWithoutASemanticChange(t *testing.T) {
	s := NewState("o/r")
	s.Seeded = true
	s.Update([]PR{pr(9, "open", "ccc", t0)})

	// updated_at moves (a title edit, a label) but the head and state do not.
	p := pr(9, "open", "ccc", t0.Add(5*time.Minute))
	p.Title = "retitled"
	if events := s.Update([]PR{p}); len(events) != 0 {
		t.Fatalf("a title-only change emitted %+v, want none", events)
	}
	// ...and the new updated_at is recorded, so it will not fire later either.
	if !s.PRs["9"].UpdatedAt.Equal(p.UpdatedAt) {
		t.Fatal("the updated_at was not recorded")
	}
}

func TestSynchronizeOnHeadChange(t *testing.T) {
	s := NewState("o/r")
	s.Seeded = true
	s.Update([]PR{pr(10, "open", "one", t0)})
	events := s.Update([]PR{pr(10, "open", "two", t0.Add(time.Minute))})
	if len(events) != 1 || events[0].Action != "synchronize" {
		t.Fatalf("want synchronize, got %+v", events)
	}
}

func TestCloseAndReopen(t *testing.T) {
	s := NewState("o/r")
	s.Seeded = true
	s.Update([]PR{pr(11, "open", "x", t0)})

	closed := pr(11, "closed", "x", t0.Add(time.Minute))
	closed.Merged = true
	events := s.Update([]PR{closed})
	if len(events) != 1 || events[0].Action != "closed" {
		t.Fatalf("want closed, got %+v", events)
	}

	events = s.Update([]PR{pr(11, "open", "x", t0.Add(2*time.Minute))})
	if len(events) != 1 || events[0].Action != "reopened" {
		t.Fatalf("want reopened, got %+v", events)
	}
}

func TestPublishedIDIsNotEmittedTwice(t *testing.T) {
	s := NewState("o/r")
	s.Seeded = true
	first := s.Update([]PR{pr(12, "open", "d", t0)})
	s.MarkPublished(first[0].MessageID)
	// Same change seen again (the state save was lost): no second event.
	again := s.Update([]PR{pr(12, "open", "d", t0)})
	if len(again) != 0 {
		t.Fatalf("a published message id emitted again: %+v", again)
	}
}

func TestMessageIDIsDeterministicAndScoped(t *testing.T) {
	s := NewState("o/r")
	a := s.MessageID("opened", pr(13, "open", "0123456789abcdef", t0))
	b := NewState("o/r").MessageID("opened", pr(13, "open", "0123456789abcdef", t0))
	if a != b {
		t.Fatalf("message id is not deterministic: %q vs %q", a, b)
	}
	other := NewState("other/repo").MessageID("opened", pr(13, "open", "0123456789abcdef", t0))
	if a == other {
		t.Fatal("message ids collide across repos")
	}
	if !strings.HasPrefix(a, "ghpoll-o/r-13-opened-") {
		t.Fatalf("unexpected message id shape: %q", a)
	}
}

// --- payload / wire contract --------------------------------------------------

func TestPayloadParsesAsAWebhookEvent(t *testing.T) {
	e := Event{Action: "closed", PR: pr(14, "closed", "sha14", t0)}
	e.PR.Merged = true
	body := Payload(e)
	if body == nil {
		t.Fatal("payload did not encode")
	}
	// The contract: internal/githubevent.Parse must read this body the same way
	// it reads the webhook path's body.
	var w struct {
		Action      string `json:"action"`
		Number      int    `json:"number"`
		PullRequest *struct {
			Number  int    `json:"number"`
			Merged  bool   `json:"merged"`
			BaseRef string `json:"-"`
		} `json:"pull_request"`
		Repository *struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		t.Fatalf("payload is not valid JSON: %v", err)
	}
	if w.Action != "closed" || w.Number != 14 || w.PullRequest == nil || !w.PullRequest.Merged {
		t.Fatalf("payload lost a field the consumers read: %s", body)
	}
	if w.Repository == nil || w.Repository.FullName != "o/r" {
		t.Fatalf("payload lost the repository: %s", body)
	}
}

// --- state persistence --------------------------------------------------------

func TestStateSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "state.json")
	s := NewState("o/r")
	s.Seeded = true
	s.Update([]PR{pr(15, "open", "e", t0)})
	s.MarkPublished("ghpoll-o/r-15-opened-e")
	s.ETags["pulls"] = `"etag-1"`
	if err := s.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := LoadState(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.Repo != "o/r" || !got.Seeded || got.ETags["pulls"] != `"etag-1"` {
		t.Fatalf("round trip lost state: %+v", got)
	}
	if len(got.PRs) != 1 {
		t.Fatalf("round trip lost the PR map: %+v", got.PRs)
	}
}

func TestLoadStateMissingIsNilNotNil(t *testing.T) {
	s, err := LoadState(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil || s != nil {
		t.Fatalf("a missing state file must be (nil, nil), got (%v, %v)", s, err)
	}
}

func TestLoadStateRejectsBadVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(`{"version":99,"prs":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadState(path); err == nil {
		t.Fatal("a state file from another schema must be refused, not adopted")
	}
}

func TestLoadStateRejectsTruncatedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"prs":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadState(path); err == nil {
		t.Fatal("a truncated state file must be an error — starting fresh would replay history")
	}
}

func TestStateTrimCapsThePRMap(t *testing.T) {
	s := NewState("o/r")
	for i := 0; i < MaxPRs+25; i++ {
		s.Put(i, PR{Number: i, UpdatedAt: t0.Add(time.Duration(i) * time.Second)})
	}
	s.Save(filepath.Join(t.TempDir(), "state.json")) // Save trims
	if len(s.PRs) != MaxPRs {
		t.Fatalf("state kept %d PRs, want the cap %d", len(s.PRs), MaxPRs)
	}
	if _, ok := s.PRs[fmt.Sprint(MaxPRs+24)]; !ok {
		t.Fatal("the trim dropped the newest PRs instead of the oldest")
	}
}

// --- source -------------------------------------------------------------------

type ghServer struct {
	*httptest.Server
	mu      sync.Mutex
	calls   int
	etag    string
	body    string
	status  int
	headers http.Header
}

func newGHServer(t *testing.T, body string) *ghServer {
	g := &ghServer{etag: `"v1"`, body: body}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.calls++
		etag, status, headers := g.etag, g.status, g.headers
		g.mu.Unlock()
		for k, vs := range headers {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		if etag != "" && r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		if status != 0 {
			w.WriteHeader(status)
			io.WriteString(w, body)
			return
		}
		io.WriteString(w, body)
	}))
	t.Cleanup(g.Close)
	return g
}

const onePR = `[{"number":16,"state":"open","title":"hello","html_url":"https://github.com/o/r/pull/16",
  "draft":false,"merged_at":null,"updated_at":"2026-12-21T10:00:00Z","created_at":"2026-12-20T09:00:00Z",
  "user":{"login":"jarvis"},
  "head":{"ref":"jarvis/branch","sha":"f00","repo":{"full_name":"o/r"}},
  "base":{"ref":"main","repo":{"full_name":"o/r"}}}]`

func TestFetchPullsDecodesThePage(t *testing.T) {
	g := newGHServer(t, onePR)
	src := RESTSource{Repo: "o/r", Token: "t", APIBase: g.URL}
	page, etag, err := src.FetchPulls(context.Background(), "")
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(page) != 1 || page[0].Number != 16 || page[0].HeadSHA != "f00" || page[0].Merged {
		t.Fatalf("decoded page is wrong: %+v", page)
	}
	if page[0].BaseRef != "main" || page[0].Author != "jarvis" {
		t.Fatalf("decoded fields lost: %+v", page[0])
	}
	if etag != `"v1"` {
		t.Fatalf("etag not returned: %q", etag)
	}
}

func TestFetchPullsSendsTheETagAndHandlesNotModified(t *testing.T) {
	g := newGHServer(t, onePR)
	src := RESTSource{Repo: "o/r", Token: "t", APIBase: g.URL}
	if _, _, err := src.FetchPulls(context.Background(), ""); err != nil {
		t.Fatalf("first fetch: %v", err)
	}
	_, _, err := src.FetchPulls(context.Background(), `"v1"`)
	if !errors.Is(err, ErrNotModified) {
		t.Fatalf("a 304 must map to ErrNotModified, got %v", err)
	}
	if g.calls != 2 {
		t.Fatalf("expected 2 calls, got %d", g.calls)
	}
}

func TestFetchPullsRateLimit(t *testing.T) {
	g := newGHServer(t, `{"message":"API rate limit exceeded"}`)
	g.mu.Lock()
	g.status = http.StatusForbidden
	g.headers = http.Header{"X-RateLimit-Remaining": {"0"},
		"X-RateLimit-Reset": {fmt.Sprint(time.Now().Add(time.Hour).Unix())}}
	g.mu.Unlock()

	src := RESTSource{Repo: "o/r", Token: "t", APIBase: g.URL}
	_, _, err := src.FetchPulls(context.Background(), "")
	var rl RateLimited
	if !errors.As(err, &rl) {
		t.Fatalf("a spent budget must be RateLimited, got %v", err)
	}
	if time.Until(rl.Reset) < 30*time.Minute {
		t.Fatalf("reset not read from X-RateLimit-Reset: %s", rl.Reset)
	}
}

func TestFetchPullsPlain403IsNotARateLimit(t *testing.T) {
	g := newGHServer(t, `{"message":"Resource not accessible by integration"}`)
	g.mu.Lock()
	g.status = http.StatusForbidden
	g.mu.Unlock()
	src := RESTSource{Repo: "o/r", Token: "t", APIBase: g.URL}
	_, _, err := src.FetchPulls(context.Background(), "")
	var rl RateLimited
	if errors.As(err, &rl) {
		t.Fatal("a permissions 403 must not be treated as a rate limit (retrying will not help)")
	}
	if err == nil {
		t.Fatal("a 403 must be an error")
	}
}

func TestFetchPullsMergedFromMergedAt(t *testing.T) {
	body := `[{"number":17,"state":"closed","title":"m","html_url":"u","draft":false,
	  "merged_at":"2026-12-21T10:05:00Z","updated_at":"2026-12-21T10:05:00Z",
	  "user":{"login":"dev17"},
	  "head":{"ref":"h","sha":"s1","repo":{"full_name":"fork/ai-agent-build"}},
	  "base":{"ref":"main","repo":{"full_name":"o/r"}}}]`
	g := newGHServer(t, body)
	src := RESTSource{Repo: "o/r", Token: "t", APIBase: g.URL}
	page, _, err := src.FetchPulls(context.Background(), "")
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if !page[0].Merged {
		t.Fatal("merged_at must set Merged")
	}
	if page[0].Repo != "o/r" || page[0].HeadRepo != "fork/ai-agent-build" {
		t.Fatalf("a fork PR must keep base and head repos apart: %+v", page[0])
	}
}

// --- loop ---------------------------------------------------------------------

type fakeSrc struct {
	mu    sync.Mutex
	pages [][]PR
	errs  []error
	etag  string
	calls int
}

func (f *fakeSrc) FetchPulls(ctx context.Context, etag string) ([]PR, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.calls
	f.calls++
	if i < len(f.errs) && f.errs[i] != nil {
		return nil, etag, f.errs[i]
	}
	if i < len(f.pages) {
		return f.pages[i], f.etag, nil
	}
	return nil, f.etag, ErrNotModified
}

type fakePub struct {
	mu   sync.Mutex
	sent []Message
	err  error
}

func (p *fakePub) Publish(ctx context.Context, m Message) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	p.sent = append(p.sent, m)
	return nil
}

func newLoop(s *State, src Source, pub Publisher) *Loop {
	return &Loop{Src: src, Pub: pub, Log: testLog(), State: s, Now: func() time.Time { return t0 }}
}

func TestLoopFirstPollSeedsAndEmitsNothing(t *testing.T) {
	s := NewState("o/r")
	pub := &fakePub{}
	l := newLoop(s, &fakeSrc{pages: [][]PR{{pr(20, "open", "s", t0)}}}, pub)
	res, err := l.PollOnce(context.Background())
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if !res.Seeded || res.Events != 0 || len(pub.sent) != 0 {
		t.Fatalf("the first poll must seed silently, got %+v / %d published", res, len(pub.sent))
	}
	if !s.Seeded {
		t.Fatal("the state was not marked seeded")
	}
}

func TestLoopSecondPollEmitsAndPublishesTheWireShape(t *testing.T) {
	s := NewState("o/r")
	s.Seeded = true
	s.Update([]PR{pr(21, "open", "old", t0)})
	pub := &fakePub{}
	src := &fakeSrc{pages: [][]PR{
		{pr(21, "open", "new", t0.Add(time.Minute))}, // head moved
	}}
	l := newLoop(s, src, pub)
	res, err := l.PollOnce(context.Background())
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if res.Events != 1 || len(pub.sent) != 1 {
		t.Fatalf("want 1 event, got %+v", res)
	}
	if pub.sent[0].RoutingKey != "github.pull_request" {
		t.Fatalf("routing key is the wire contract: %q", pub.sent[0].RoutingKey)
	}
	if pub.sent[0].MessageID != "ghpoll-o/r-21-synchronize-new" {
		t.Fatalf("message id: %q", pub.sent[0].MessageID)
	}
	var w struct {
		Action      string `json:"action"`
		PullRequest *struct {
			Head struct{ SHA string } `json:"head"`
		} `json:"pull_request"`
	}
	if err := json.Unmarshal(pub.sent[0].Body, &w); err != nil {
		t.Fatal(err)
	}
	if w.Action != "synchronize" || w.PullRequest.Head.SHA != "new" {
		t.Fatalf("published body is wrong: %s", pub.sent[0].Body)
	}
}

func TestLoopRollsBackAFailedPublish(t *testing.T) {
	s := NewState("o/r")
	s.Seeded = true
	s.Update([]PR{pr(22, "open", "one", t0)})
	pub := &fakePub{err: errors.New("broker down")}
	l := newLoop(s, &fakeSrc{pages: [][]PR{{pr(22, "open", "two", t0.Add(time.Minute))}}}, pub)
	if _, err := l.PollOnce(context.Background()); err == nil {
		t.Fatal("a refused publish must fail the poll")
	}
	if s.PRs["22"].HeadSHA != "one" {
		t.Fatalf("the PR was left recorded at the un-published head %q", s.PRs["22"].HeadSHA)
	}
	// The next poll, with the broker back, emits it again.
	pub.err = nil
	l2 := newLoop(s, &fakeSrc{pages: [][]PR{{pr(22, "open", "two", t0.Add(2*time.Minute))}}}, pub)
	res, err := l2.PollOnce(context.Background())
	if err != nil || res.Events != 1 {
		t.Fatalf("the event was lost instead of retried: %+v %v", res, err)
	}
}

func TestLoopNotModifiedKeepsStateAndClearsErrors(t *testing.T) {
	s := NewState("o/r")
	s.Seeded = true
	s.ConsecutiveErrors = 4
	s.ETags["pulls"] = `"v1"`
	l := newLoop(s, &fakeSrc{pages: nil}, &fakePub{})
	res, err := l.PollOnce(context.Background())
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if !res.NotModified || res.Events != 0 {
		t.Fatalf("want a not-modified poll, got %+v", res)
	}
	if s.ConsecutiveErrors != 0 {
		t.Fatal("a good poll must clear the error count")
	}
}

func TestLoopRecordsErrors(t *testing.T) {
	s := NewState("o/r")
	s.Seeded = true
	l := newLoop(s, &fakeSrc{errs: []error{errors.New("boom")}}, &fakePub{})
	if _, err := l.PollOnce(context.Background()); err == nil {
		t.Fatal("a fetch error must fail the poll")
	}
	if s.ConsecutiveErrors != 1 {
		t.Fatalf("error count is %d, want 1 (the health endpoint reports it)", s.ConsecutiveErrors)
	}
}

func TestLoopPersistsStateWhenAPathIsSet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := NewState("o/r")
	l := &Loop{Src: &fakeSrc{pages: [][]PR{{pr(23, "open", "z", t0)}}}, Pub: &fakePub{},
		Log: testLog(), State: s, Path: path, Now: func() time.Time { return t0 }}
	if _, err := l.PollOnce(context.Background()); err != nil {
		t.Fatalf("poll: %v", err)
	}
	got, err := LoadState(path)
	if err != nil {
		t.Fatalf("the poller did not persist its state: %v", err)
	}
	if !got.Seeded || len(got.PRs) != 1 {
		t.Fatalf("persisted state is wrong: %+v", got)
	}
}

// --- migrate ------------------------------------------------------------------

func TestMigrateRefusesAZeroSince(t *testing.T) {
	l := newLoop(NewState("o/r"), &fakeSrc{pages: [][]PR{{pr(24, "open", "q", t0)}}}, &fakePub{})
	if _, err := l.Migrate(context.Background(), time.Time{}); err == nil {
		t.Fatal("migrate without a since must refuse rather than replay the repo's history")
	}
}

func TestMigrateSeedsAndReplaysTheWindow(t *testing.T) {
	pub := &fakePub{}
	src := &fakeSrc{pages: [][]PR{
		{pr(25, "closed", "m1", t0.Add(3*time.Hour)), pr(26, "open", "m2", t0.Add(-48*time.Hour))},
	}}
	src.pages[0][0].Merged = true
	l := newLoop(NewState("o/r"), src, pub)
	res, err := l.Migrate(context.Background(), t0.Add(-time.Hour))
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !l.State.Seeded || res.Seeded != 2 {
		t.Fatalf("migrate must seed the whole page: %+v", res)
	}
	if len(res.Replayed) != 1 || res.Replayed[0].PR.Number != 25 {
		t.Fatalf("only the PR updated inside the window should replay: %+v", res.Replayed)
	}
	if res.Replayed[0].Action != "closed" || !res.Replayed[0].PR.Merged {
		t.Fatalf("a replayed merge must carry closed+merged: %+v", res.Replayed[0])
	}
	if res.Published != 1 || len(pub.sent) != 1 || pub.sent[0].RoutingKey != "github.pull_request" {
		t.Fatalf("the replay did not publish on the wire contract: %+v", res)
	}
	if res.Skipped != 1 {
		t.Fatalf("the PR outside the window should be counted skipped: %+v", res)
	}
}

func TestMigrateCapsTheReplay(t *testing.T) {
	var page []PR
	for i := 0; i < MaxReplay+10; i++ {
		page = append(page, pr(100+i, "closed", fmt.Sprintf("s%d", i), t0))
	}
	l := newLoop(NewState("o/r"), &fakeSrc{pages: [][]PR{page}}, &fakePub{})
	res, err := l.Migrate(context.Background(), t0.Add(-time.Hour))
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(res.Replayed) != MaxReplay {
		t.Fatalf("replay is not capped: %d", len(res.Replayed))
	}
}

func TestRunPollsBeforeTheFirstTick(t *testing.T) {
	src := &fakeSrc{pages: [][]PR{{pr(31, "open", "s", t0)}, {}}}
	l := newLoop(NewState("o/r"), src, &fakePub{})
	// An hour-long interval: if Run waited for a tick, nothing would happen.
	l.Interval = time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { l.Run(ctx); close(done) }()

	deadline := time.Now().Add(3 * time.Second)
	for src.calls < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if src.calls < 1 {
		t.Fatal("Run did not poll before the first tick — a restart would look empty for a minute")
	}
}

func TestTokenFnIsAskedPerFetch(t *testing.T) {
	g := newGHServer(t, onePR)
	var calls int
	src := RESTSource{Repo: "o/r", APIBase: g.URL, TokenFn: func(ctx context.Context) (string, error) {
		calls++
		return fmt.Sprintf("tok-%d", calls), nil
	}}
	if _, _, err := src.FetchPulls(context.Background(), ""); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if _, _, err := src.FetchPulls(context.Background(), `"v1"`); !errors.Is(err, ErrNotModified) {
		t.Fatalf("want not-modified, got %v", err)
	}
	if calls != 2 {
		t.Fatalf("the token was asked for %d times over 2 fetches — an App token lives ~1h, so a held string would 401 an hour into a restart", calls)
	}
}
