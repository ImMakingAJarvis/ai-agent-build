package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/msgboard"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// stubBoardEvents records the events the owner-only endpoints publish.
type stubBoardEvents struct {
	mu     sync.Mutex
	events []queue.Event
	err    error
}

func (s *stubBoardEvents) PublishEvent(_ context.Context, ev queue.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.events = append(s.events, ev)
	return nil
}

func (s *stubBoardEvents) last() (queue.Event, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.events) == 0 {
		return queue.Event{}, false
	}
	return s.events[len(s.events)-1], true
}

// newChannelsServer builds a Server over miniredis with a real msgboard
// store (JSONL logs in a temp dir) and the events stub.
func newChannelsServer(t *testing.T, pluginOn bool) (*Server, *stubBoardEvents, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rdb.Close() })

	dir := t.TempDir()
	s := &Server{
		redis: rdb,
		board: msgboard.New(rdb, filepath.Join(dir, "data")),
		settingsPath: filepath.Join(dir, "settings.json"),
		historyPath:  filepath.Join(dir, "jobs.jsonl"),
	}
	st := settings.Default()
	on := pluginOn
	st.SetPlugin("message-board", &on, nil)
	if err := settings.Save(s.settingsPath, st); err != nil {
		t.Fatal(err)
	}
	ev := &stubBoardEvents{}
	s.boardEvents = ev
	var err error
	s.tmpl, err = parseTemplatesForTest()
	if err != nil {
		t.Fatal(err)
	}
	return s, ev, mr
}

func parseTemplatesForTest() (*template.Template, error) {
	return template.New("").Funcs(jobLogFuncs()).ParseFS(templatesFS, "templates/*.html")
}

func appendPost(t *testing.T, s *Server, ch, from, text string) msgboard.Post {
	t.Helper()
	p := msgboard.Post{From: from, Kind: "post", Text: text}
	if _, err := s.board.Append(ch, p); err != nil {
		t.Fatal(err)
	}
	return p
}

func decodeJSON(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("bad JSON %q: %v", rec.Body.String(), err)
	}
}

// TestChannelsListAndPoll: GET /api/channels lists the channels by last
// activity; the ?after= cursor keeps only channels active after it, and
// the detail endpoint's ?after= (a stream id) returns only newer posts
// plus the next cursor.
func TestChannelsListAndPoll(t *testing.T) {
	s, _, _ := newChannelsServer(t, true)
	// The list cursor is second-precision (RFC3339), so the channels'
	// last-activity times need >1s separation to be ordered/filterable
	// deterministically.
	appendPost(t, s, "other-ch", "job-a", "elsewhere")
	time.Sleep(1100 * time.Millisecond)
	appendPost(t, s, "test-plg15", "job-a", "first")
	appendPost(t, s, "test-plg15", "job-b", "second")

	// List: both channels, most recent first.
	rec := httptest.NewRecorder()
	s.handleChannelsList(rec, httptest.NewRequest("GET", "/api/channels", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list code=%d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		Channels      []channelSummary `json:"channels"`
		PluginEnabled bool             `json:"plugin_enabled"`
	}
	decodeJSON(t, rec, &list)
	if len(list.Channels) != 2 {
		t.Fatalf("list has %d channels, want 2: %s", len(list.Channels), rec.Body.String())
	}
	if list.Channels[0].Name != "test-plg15" || list.Channels[1].Name != "other-ch" {
		t.Errorf("list order = %v, want test-plg15 then other-ch", list.Channels)
	}
	if list.Channels[0].Members != 0 {
		t.Errorf("members = %d, want 0 (nobody joined)", list.Channels[0].Members)
	}
	if !list.PluginEnabled {
		t.Error("plugin_enabled = false, want true")
	}

	// Poll with a cursor: a new post bumps the channel, and a list poll
	// with the old last-activity time sees it; a cursor after now sees
	// nothing.
	oldLast := list.Channels[0].Last
	appendPost(t, s, "test-plg15", "job-a", "third")
	rec = httptest.NewRecorder()
	s.handleChannelsList(rec, httptest.NewRequest("GET", "/api/channels?after="+oldLast, nil))
	decodeJSON(t, rec, &list)
	if len(list.Channels) != 1 || list.Channels[0].Name != "test-plg15" {
		t.Fatalf("after=%s list = %v, want only test-plg15", oldLast, list.Channels)
	}
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	rec = httptest.NewRecorder()
	s.handleChannelsList(rec, httptest.NewRequest("GET", "/api/channels?after="+future, nil))
	decodeJSON(t, rec, &list)
	if len(list.Channels) != 0 {
		t.Fatalf("future-cursor list = %v, want empty", list.Channels)
	}

	// Detail poll with the stream cursor: read all, then read after the
	// first post's entry id — only the newer posts come back.
	all, cursor, err := s.board.Read("test-plg15", "", 0)
	if err != nil || len(all) != 3 {
		t.Fatalf("Read all = %d posts (err %v), want 3", len(all), err)
	}
	first := all[0]
	// The cursor of the first post: read with after="" then re-read the
	// stream id just past it via Read's own paging.
	page1, cursor1, err := s.board.Read("test-plg15", "", 1)
	if err != nil || len(page1) != 1 {
		t.Fatalf("Read page1 = %d (err %v), want 1", len(page1), err)
	}
	rest, _, err := s.board.Read("test-plg15", cursor1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest) != 2 {
		t.Fatalf("read after cursor1 = %d posts, want 2", len(rest))
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/channels/test-plg15?after="+cursor1, nil)
	req.SetPathValue("ch", "test-plg15")
	s.handleChannelDetail(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail code=%d body=%s", rec.Code, rec.Body.String())
	}
	var detail channelDetail
	decodeJSON(t, rec, &detail)
	if len(detail.Posts) != 2 || detail.Posts[0].Text != "second" {
		t.Fatalf("detail posts = %+v, want the 2 after the cursor", detail.Posts)
	}
	if detail.Cursor == "" || detail.Cursor == cursor1 {
		t.Errorf("detail cursor = %q, want a newer cursor", detail.Cursor)
	}
	_ = first
	_ = cursor

	// A bad channel name and a bad cursor are 400s.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/api/channels/Bad!", nil)
	req.SetPathValue("ch", "Bad!")
	s.handleChannelDetail(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bad channel code=%d, want 400", rec.Code)
	}
}

// TestChannelPostOwnerOnly: the publish endpoint is owner-gated (403 for
// a member); the owner's post goes onto the bus as a board.<ch>.post
// event from the owner, and while the plugin is off it is a 409.
func TestChannelPostOwnerOnly(t *testing.T) {
	s, ev, _ := newChannelsServer(t, true)
	mux := http.NewServeMux()
	mux.Handle("POST /api/channels/{ch}/posts", s.requireOwner(s.handleChannelPost))

	body := `{"text":"hello from the panel","kind":"post","to":"all"}`
	post := func(h http.Handler, viewer *users.User) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/channels/test-ch/posts", bytes.NewReader([]byte(body)))
		req.SetPathValue("ch", "test-ch")
		if viewer != nil {
			req = req.WithContext(context.WithValue(req.Context(), ctxUserKey{}, *viewer))
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// The bypass viewer (auth off) is the owner: publishes.
	rec := post(mux, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner post code=%d body=%s", rec.Code, rec.Body.String())
	}
	got, ok := ev.last()
	if !ok {
		t.Fatal("no event published")
	}
	if want := "board.test-ch.post"; got.RoutingKey() != want {
		t.Errorf("routing key = %q, want %q", got.RoutingKey(), want)
	}
	if got.Data["from"] != users.DefaultOwner || got.Data["text"] != "hello from the panel" {
		t.Errorf("event data = %v, want from nathan and the text", got.Data)
	}

	// A member gets 403 and publishes nothing new.
	member := users.User{ID: "partner", Role: users.RoleMember}
	rec = post(mux, &member)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member post code=%d, want 403", rec.Code)
	}

	// Empty text is a 400 even for the owner.
	req := httptest.NewRequest("POST", "/api/channels/test-ch/posts", bytes.NewReader([]byte(`{"text":"  "}`)))
	req.SetPathValue("ch", "test-ch")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("empty text code=%d, want 400", rec.Code)
	}

	// Plugin off: the post would go nowhere — 409.
	s2, ev2, _ := newChannelsServer(t, false)
	mux2 := http.NewServeMux()
	mux2.Handle("POST /api/channels/{ch}/posts", s2.requireOwner(s2.handleChannelPost))
	req = httptest.NewRequest("POST", "/api/channels/test-ch/posts", bytes.NewReader([]byte(body)))
	req.SetPathValue("ch", "test-ch")
	rec = httptest.NewRecorder()
	mux2.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Errorf("plugin-off post code=%d, want 409", rec.Code)
	}
	if _, ok := ev2.last(); ok {
		t.Error("plugin-off post published an event")
	}
}

// TestClaimRelease: DELETE /api/claims is owner-gated and releases the
// holder's claims through msgboard, then publishes board.<ch>.release.
func TestClaimRelease(t *testing.T) {
	s, ev, mr := newChannelsServer(t, true)
	// Seed two claims on the channel: one by job-1, one by job-2.
	mr.HSet("jarvis:board:claims:test-ch", "docs/a.md", "job-1", "docs/b.md", "job-2")
	expiry := fmt.Sprint(time.Now().UnixNano() + 3600e9)
	mr.HSet("jarvis:board:claims-expiry:test-ch", "docs/a.md", expiry)

	// The claims show up in the channel detail.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/channels/test-ch", nil)
	req.SetPathValue("ch", "test-ch")
	s.handleChannelDetail(rec, req)
	var detail channelDetail
	decodeJSON(t, rec, &detail)
	if len(detail.Claims) != 2 {
		t.Fatalf("claims = %+v, want 2", detail.Claims)
	}
	if detail.Claims[0].Path != "docs/a.md" || detail.Claims[0].Job != "job-1" {
		t.Errorf("first claim = %+v, want docs/a.md by job-1", detail.Claims[0])
	}
	if detail.Claims[0].Expires == "" {
		t.Error("claim has no expiry rendered")
	}

	mux := http.NewServeMux()
	mux.Handle("DELETE /api/claims", s.requireOwner(s.handleClaimRelease))

	// A member gets 403 and the claim survives.
	member := users.User{ID: "partner", Role: users.RoleMember}
	req = httptest.NewRequest("DELETE", "/api/claims?channel=test-ch&job=job-1", nil)
	req = req.WithContext(context.WithValue(req.Context(), ctxUserKey{}, member))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member release code=%d, want 403", rec.Code)
	}
	if v := mr.HGet("jarvis:board:claims:test-ch", "docs/a.md"); v != "job-1" {
		t.Fatal("member release removed the claim")
	}

	// The owner releases job-1's claim: it and its expiry go, job-2's
	// claim stays, and the release event is published.
	req = httptest.NewRequest("DELETE", "/api/claims?channel=test-ch&job=job-1", nil)
	req.SetPathValue("ch", "test-ch")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("release code=%d body=%s", rec.Code, rec.Body.String())
	}
	if v := mr.HGet("jarvis:board:claims:test-ch", "docs/a.md"); v != "" {
		t.Errorf("docs/a.md claim still there: %q", v)
	}
	if v := mr.HGet("jarvis:board:claims-expiry:test-ch", "docs/a.md"); v != "" {
		t.Errorf("docs/a.md expiry still there: %q", v)
	}
	if v := mr.HGet("jarvis:board:claims:test-ch", "docs/b.md"); v != "job-2" {
		t.Errorf("job-2's claim was touched: %q", v)
	}
	got, ok := ev.last()
	if !ok || got.RoutingKey() != "board.test-ch.release" {
		t.Fatalf("release event = %+v, want board.test-ch.release", got)
	}
	if got.Data["by"] != users.DefaultOwner || got.Data["job"] != "job-1" {
		t.Errorf("release event data = %v", got.Data)
	}

	// Missing params are a 400.
	req = httptest.NewRequest("DELETE", "/api/claims?channel=test-ch", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("no-job release code=%d, want 400", rec.Code)
	}
}

// TestPresenceRendered: a touched identity is present in the detail API
// and on the /channels page.
func TestPresenceRendered(t *testing.T) {
	s, _, mr := newChannelsServer(t, true)
	appendPost(t, s, "test-ch", "job-a", "hey")
	if err := s.board.Touch("test-ch", "job-b"); err != nil {
		t.Fatal(err)
	}
	if members := mr.Keys(); len(members) == 0 {
		t.Fatal("miniredis empty after Touch")
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/channels/test-ch", nil)
	req.SetPathValue("ch", "test-ch")
	s.handleChannelDetail(rec, req)
	var detail channelDetail
	decodeJSON(t, rec, &detail)
	if len(detail.Present) != 1 || detail.Present[0] != "job-b" {
		t.Fatalf("present = %v, want [job-b]", detail.Present)
	}

	// The page renders the channel with its presence.
	rec = httptest.NewRecorder()
	s.handleChannelsPage(rec, httptest.NewRequest("GET", "/channels?ch=test-ch", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("page code=%d", rec.Code)
	}
	page := rec.Body.Bytes()
	if !bytes.Contains(page, []byte("job-b")) {
		t.Error("page lacks the present identity")
	}
	if !bytes.Contains(page, []byte(`data-ch="test-ch"`)) {
		t.Error("page lacks the selected channel")
	}
	if !bytes.Contains(page, []byte("hey")) {
		t.Error("page lacks the post text")
	}
}

// TestChannelsPagePluginOff: with the plugin off the page says so and
// shows the history read-only (no composer).
func TestChannelsPagePluginOff(t *testing.T) {
	s, _, _ := newChannelsServer(t, false)
	appendPost(t, s, "test-ch", "job-a", "old news")
	rec := httptest.NewRecorder()
	s.handleChannelsPage(rec, httptest.NewRequest("GET", "/channels?ch=test-ch", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("page code=%d", rec.Code)
	}
	page := rec.Body.Bytes()
	if !bytes.Contains(page, []byte("plugin is off")) {
		t.Error("page lacks the plugin-off banner")
	}
	if bytes.Contains(page, []byte(`id="composer"`)) {
		t.Error("plugin-off page still shows the composer")
	}
	if !bytes.Contains(page, []byte("old news")) {
		t.Error("plugin-off page lacks the history")
	}

	// And the owner page shows the composer when the plugin is on.
	s2, _, _ := newChannelsServer(t, true)
	appendPost(t, s2, "test-ch", "job-a", "news")
	rec = httptest.NewRecorder()
	s2.handleChannelsPage(rec, httptest.NewRequest("GET", "/channels?ch=test-ch", nil))
	if !bytes.Contains(rec.Body.Bytes(), []byte(`id="composer"`)) {
		t.Error("plugin-on page lacks the composer")
	}
}