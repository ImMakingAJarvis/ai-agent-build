package chat

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

// These tests drive the catch-up (catchup.go) with a fake fetcher and a fake
// REST transport: no gateway, no Discord, nothing on the wire.

const catchUpFile = "catchup.json"

// fakeDMs stands in for the one REST call the catch-up makes
// (Session.ChannelMessages). It answers from a page set keyed by the afterID
// it was asked with, so a test states exactly what Discord returns per page.
type fakeDMs struct {
	pages map[string][]*discordgo.Message
	err   error
	calls []string // the afterID of each request, in order
	// onFetch, when set, runs in the middle of a request. A test uses it to
	// land a live MESSAGE_CREATE while the page is in flight — the race the
	// dedupe exists for.
	onFetch func()
}

func (f *fakeDMs) ChannelMessages(channelID string, limit int, beforeID, afterID, aroundID string, options ...discordgo.RequestOption) ([]*discordgo.Message, error) {
	f.calls = append(f.calls, afterID)
	if f.onFetch != nil {
		fn := f.onFetch
		f.onFetch = nil
		fn()
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.pages[afterID], nil
}

// restRecorder answers every REST call locally and keeps the bodies the bot
// POSTs, so a test can assert on the stale-count notice.
type restRecorder struct {
	mu    sync.Mutex
	posts []string
}

func (r *restRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPost {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.posts = append(r.posts, string(b))
		r.mu.Unlock()
	}
	body := []byte(`{"id":"900","channel_id":"` + testChannelID + `"}`)
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Request:    req,
	}, nil
}

func (r *restRecorder) sent() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.posts...)
}

// dm is an owner DM sent `age` ago. The IDs used here are short decimal
// strings of differing width, which also exercises the numeric snowflake
// compare (a lexicographic one would order "10" before "9").
func dm(age time.Duration, id int, author string) *discordgo.Message {
	return &discordgo.Message{
		ID:        strconv.Itoa(id),
		ChannelID: testChannelID,
		Content:   "missed " + strconv.Itoa(id),
		Timestamp: time.Now().Add(-age),
		Author:    &discordgo.User{ID: author, Username: "u" + author},
	}
}

// newCatchUpDiscord builds a Discord wired for catch-up: fake fetcher, fake
// transport, state file under dir.
func newCatchUpDiscord(t *testing.T, dir string, f dmFetcher, rec *restRecorder) *Discord {
	t.Helper()
	s, err := discordgo.New("Bot abc.def.ghi")
	if err != nil {
		t.Fatalf("discordgo.New: %v", err)
	}
	if rec == nil {
		rec = &restRecorder{}
	}
	s.Client.Transport = rec
	return &Discord{
		cfg:       Config{OwnerID: testOwnerID, StateFile: filepath.Join(dir, catchUpFile)},
		s:         s,
		dmID:      testChannelID,
		fetch:     f,
		statePath: filepath.Join(dir, catchUpFile),
		seen:      map[string]struct{}{},
		window:    DefaultCatchUpWindow,
	}
}

func readCursor(t *testing.T, d *Discord) string {
	t.Helper()
	b, err := os.ReadFile(d.statePath)
	if err != nil {
		return ""
	}
	var st cursorState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatalf("cursor file: %v", err)
	}
	return st.LastID
}

func ids(in []Incoming) []string {
	out := make([]string, len(in))
	for i, m := range in {
		out[i] = m.MessageID
	}
	return out
}

// collect wires a message hook that records what the shared handler ran.
func collect(d *Discord) *[]Incoming {
	var got []Incoming
	d.OnMessage(func(in Incoming) { got = append(got, in) })
	return &got
}

// TestCatchUpFirstRunRecordsWithoutHandling is acceptance 4: with no state
// file yet the bot records where the channel stands and runs nothing — a
// fresh install must not execute the whole DM history.
func TestCatchUpFirstRunRecordsWithoutHandling(t *testing.T) {
	dir := t.TempDir()
	f := &fakeDMs{pages: map[string][]*discordgo.Message{
		"": {dm(0, 300, testOwnerID), dm(time.Hour, 200, testOwnerID), dm(2*time.Hour, 100, testOwnerID)},
	}}
	d := newCatchUpDiscord(t, dir, f, nil)
	got := collect(d)

	d.catchUp()

	if len(*got) != 0 {
		t.Fatalf("first run handled %d messages, want 0", len(*got))
	}
	if id := readCursor(t, d); id != "300" {
		t.Fatalf("cursor = %q, want the newest id 300", id)
	}
	if len(f.calls) != 1 || f.calls[0] != "" {
		t.Fatalf("first page asked after %q, want \"\" (no cursor yet)", f.calls)
	}
}

// TestCatchUpRunsMissedDMsOldestFirst is acceptance 2: DMs newer than the
// cursor are fetched and run through the same path a live message takes,
// oldest first, and the cursor follows them.
func TestCatchUpRunsMissedDMsOldestFirst(t *testing.T) {
	dir := t.TempDir()
	d := newCatchUpDiscord(t, dir, nil, nil)
	if err := saveCursor(d.statePath, "100"); err != nil {
		t.Fatal(err)
	}
	f := &fakeDMs{pages: map[string][]*discordgo.Message{
		// Discord sends newest first; the bot must reorder.
		"100": {dm(time.Minute, 140, testOwnerID), dm(2*time.Minute, 120, testOwnerID)},
	}}
	d.fetch = f
	got := collect(d)

	d.catchUp()

	if len(*got) != 2 {
		t.Fatalf("handled %d, want 2", len(*got))
	}
	if want := []string{"120", "140"}; !equalStrings(ids(*got), want) {
		t.Fatalf("ran %v, want oldest first %v", ids(*got), want)
	}
	if (*got)[0].Content != "missed 120" {
		t.Fatalf("content = %q, want the DM's own text", (*got)[0].Content)
	}
	if id := readCursor(t, d); id != "140" {
		t.Fatalf("cursor = %q, want 140", id)
	}

	// A second pass with nothing newer is silent.
	d.catchUp()
	if len(*got) != 2 {
		t.Fatalf("second pass ran more, total %d", len(*got))
	}
}

// TestCatchUpPages covers "page until empty": a long outage spans several
// pages and every message still runs, in order. Discord answers `after` with
// the messages immediately following it, newest first.
func TestCatchUpPages(t *testing.T) {
	dir := t.TempDir()
	d := newCatchUpDiscord(t, dir, nil, nil)
	if err := saveCursor(d.statePath, "0"); err != nil {
		t.Fatal(err)
	}
	f := &fakeDMs{pages: map[string][]*discordgo.Message{
		"0":   pageFrom(1, catchUpPage),   // ids 1..100
		"1":   pageFrom(101, catchUpPage), // ids 101..200
		"101": pageFrom(201, catchUpPage), // ids 201..300
		"201": pageFrom(301, 50),          // ids 301..350, short page stops it
	}}
	d.fetch = f
	got := collect(d)

	d.catchUp()

	if len(*got) != 350 {
		t.Fatalf("handled %d, want 350", len(*got))
	}
	if (*got)[0].MessageID != "1" || (*got)[len(*got)-1].MessageID != "350" {
		t.Fatalf("ran %s..%s, want 1..350", (*got)[0].MessageID, (*got)[len(*got)-1].MessageID)
	}
	if id := readCursor(t, d); id != "350" {
		t.Fatalf("cursor = %q, want 350", id)
	}
}

// pageFrom returns n messages with consecutive ids starting at base, newest
// first — the order ChannelMessages sends them in.
func pageFrom(base, n int) []*discordgo.Message {
	out := make([]*discordgo.Message, 0, n)
	for i := base + n - 1; i >= base; i-- {
		out = append(out, dm(time.Minute, i, testOwnerID))
	}
	return out
}

// TestCatchUpSkipsOlderThanWindow is acceptance 5: nothing older than six
// hours is executed, the cursor still moves past it, and the owner gets one
// notice with the count.
func TestCatchUpSkipsOlderThanWindow(t *testing.T) {
	dir := t.TempDir()
	d := newCatchUpDiscord(t, dir, nil, nil)
	if err := saveCursor(d.statePath, "100"); err != nil {
		t.Fatal(err)
	}
	rec := &restRecorder{}
	d.s.Client.Transport = rec
	f := &fakeDMs{pages: map[string][]*discordgo.Message{
		"100": {
			dm(10*time.Minute, 160, testOwnerID),
			dm(7*time.Hour, 120, testOwnerID),
			dm(30*time.Hour, 110, testOwnerID),
		},
	}}
	d.fetch = f
	got := collect(d)

	d.catchUp()

	if len(*got) != 1 || (*got)[0].MessageID != "160" {
		t.Fatalf("ran %v, want only the 10-minute-old 160", ids(*got))
	}
	if id := readCursor(t, d); id != "160" {
		t.Fatalf("cursor = %q, want 160 (the stale ones still move it)", id)
	}
	posts := rec.sent()
	if len(posts) != 1 {
		t.Fatalf("sent %d notices, want exactly 1", len(posts))
	}
	if !bytes.Contains([]byte(posts[0]), []byte("2 of them were older")) {
		t.Fatalf("notice does not carry the skipped count: %q", posts[0])
	}
}

// TestCatchUpIgnoresOthers is acceptance 6: messages from anyone but the
// owner are not run — including the bot's own DMs, which live in the same
// channel and would otherwise be replayed as instructions.
func TestCatchUpIgnoresOthers(t *testing.T) {
	dir := t.TempDir()
	d := newCatchUpDiscord(t, dir, nil, nil)
	if err := saveCursor(d.statePath, "100"); err != nil {
		t.Fatal(err)
	}
	d.fetch = &fakeDMs{pages: map[string][]*discordgo.Message{
		"100": {
			dm(time.Minute, 130, testBotID),   // the bot's own confirmation
			dm(time.Minute, 120, "777"),       // someone else
			dm(time.Minute, 110, testOwnerID), // the owner
		},
	}}
	got := collect(d)

	d.catchUp()

	if len(*got) != 1 || (*got)[0].MessageID != "110" {
		t.Fatalf("ran %v, want only the owner's 110", ids(*got))
	}
}

// TestCatchUpDoesNotRunASeenMessageTwice is acceptance 3, one side of the
// race: the gateway delivers 120 live while the page carrying it is in
// flight, so the handler has already run it by the time the page is processed
// and the page drops it.
func TestCatchUpDoesNotRunASeenMessageTwice(t *testing.T) {
	dir := t.TempDir()
	d := newCatchUpDiscord(t, dir, nil, nil)
	if err := saveCursor(d.statePath, "100"); err != nil {
		t.Fatal(err)
	}
	got := collect(d)
	f := &fakeDMs{pages: map[string][]*discordgo.Message{
		"100": {dm(time.Minute, 120, testOwnerID), dm(2*time.Minute, 110, testOwnerID)},
	}}
	f.onFetch = func() {
		d.onMessage(d.s, &discordgo.MessageCreate{Message: dm(time.Minute, 120, testOwnerID)})
	}
	d.fetch = f

	d.catchUp()

	if len(*got) != 2 {
		t.Fatalf("handled %d (%v), want 2: 120 live and 110 from the page", len(*got), ids(*got))
	}
	n := 0
	for _, in := range *got {
		if in.MessageID == "120" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("message 120 ran %d times, want 1", n)
	}
	// The live DM moved the cursor, and the older page message did not
	// rewind it.
	if id := readCursor(t, d); id != "120" {
		t.Fatalf("cursor = %q, want 120", id)
	}
}

// TestLiveEventDropsACaughtUpMessage is the other side: the catch-up runs
// first and the gateway event that follows is the duplicate.
func TestLiveEventDropsACaughtUpMessage(t *testing.T) {
	dir := t.TempDir()
	d := newCatchUpDiscord(t, dir, nil, nil)
	if err := saveCursor(d.statePath, "100"); err != nil {
		t.Fatal(err)
	}
	d.fetch = &fakeDMs{pages: map[string][]*discordgo.Message{
		"100": {dm(time.Minute, 120, testOwnerID)},
	}}
	got := collect(d)

	d.catchUp()
	d.onMessage(d.s, &discordgo.MessageCreate{Message: dm(time.Minute, 120, testOwnerID)})

	if len(*got) != 1 {
		t.Fatalf("handled %d, want 1", len(*got))
	}
}

// TestCatchUpFetchErrorKeepsRunning is acceptance 7: a failed fetch is logged
// and the daemon carries on — no panic, no cursor move, and a later pass
// still works.
func TestCatchUpFetchErrorKeepsRunning(t *testing.T) {
	dir := t.TempDir()
	d := newCatchUpDiscord(t, dir, nil, nil)
	if err := saveCursor(d.statePath, "100"); err != nil {
		t.Fatal(err)
	}
	f := &fakeDMs{err: errors.New("503 unknown route")}
	d.fetch = f
	got := collect(d)

	d.catchUp() // must not panic or block

	if len(*got) != 0 {
		t.Fatalf("ran %d messages after a fetch error", len(*got))
	}
	if id := readCursor(t, d); id != "100" {
		t.Fatalf("cursor moved to %q on a failed fetch, want it left at 100", id)
	}

	f.err = nil
	f.pages = map[string][]*discordgo.Message{"100": {dm(time.Minute, 120, testOwnerID)}}
	d.catchUp()
	if len(*got) != 1 {
		t.Fatalf("the recovered pass handled %d, want 1", len(*got))
	}
}

// TestCatchUpOffWithoutStateFile: no state path, no fetch, no file written.
func TestCatchUpOffWithoutStateFile(t *testing.T) {
	dir := t.TempDir()
	f := &fakeDMs{pages: map[string][]*discordgo.Message{"": {dm(time.Minute, 120, testOwnerID)}}}
	d := newCatchUpDiscord(t, dir, f, nil)
	d.statePath = ""
	got := collect(d)

	d.catchUp()

	if len(f.calls) != 0 {
		t.Fatalf("fetched %d times with catch-up off", len(f.calls))
	}
	if len(*got) != 0 {
		t.Fatalf("handled %d with catch-up off", len(*got))
	}
	if _, err := os.Stat(d.cfg.StateFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("wrote a cursor file with catch-up off: %v", err)
	}
}

// TestSaveCursorIsAtomic covers the write: rename over the target, no temp
// file left, whole file reads back.
func TestSaveCursorIsAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", catchUpFile)
	if err := saveCursor(path, "555"); err != nil {
		t.Fatal(err)
	}
	id, have, err := loadCursor(path)
	if err != nil || !have || id != "555" {
		t.Fatalf("loadCursor = %q, %v, %v", id, have, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("leftover files in the directory: %v", entries)
	}
}

// TestLoadCursorCorruptIsAnError: a file that cannot be parsed is reported,
// not read as "no state" — that would replay the owner's whole history.
func TestLoadCursorCorruptIsAnError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, catchUpFile)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadCursor(path); err == nil {
		t.Fatal("a corrupt cursor read as empty, want an error")
	}
	d := newCatchUpDiscord(t, dir, nil, nil)
	d.catchUp() // logged and skipped, not fatal
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the unreadable cursor file was touched: %v", err)
	}
}

// TestMessageTimeFallsBackToTheSnowflake: a page entry without a timestamp
// still gets an age from its ID.
func TestMessageTimeFallsBackToTheSnowflake(t *testing.T) {
	m := &discordgo.Message{ID: "123456789012345678"}
	ts, ok := messageTime(m)
	if !ok {
		t.Fatal("no time derived from the snowflake")
	}
	if ts.Year() < 2015 {
		t.Fatalf("snowflake decoded to %v, which is not a Discord ID era", ts)
	}
}

// TestClaimOnce is the dedupe primitive on its own, including its bound.
func TestClaimOnce(t *testing.T) {
	d := &Discord{seen: map[string]struct{}{}}
	if !d.claim("1") || d.claim("1") {
		t.Fatal(`claim("1") was handed out twice`)
	}
	if !d.claim("2") {
		t.Fatal(`claim("2") was refused`)
	}
	for i := 0; i < catchUpSeen+10; i++ {
		d.claim(strconv.Itoa(100000 + i))
	}
	if len(d.seenOrder) > catchUpSeen {
		t.Fatalf("the seen set grew past its cap: %d", len(d.seenOrder))
	}
	if len(d.seen) != len(d.seenOrder) {
		t.Fatalf("seen map (%d) and order (%d) disagree", len(d.seen), len(d.seenOrder))
	}
}

// TestLiveDMAdvancesTheCursor: a DM handled live moves the cursor too, so a
// reconnect days later does not page back over everything handled in between.
func TestLiveDMAdvancesTheCursor(t *testing.T) {
	dir := t.TempDir()
	d := newCatchUpDiscord(t, dir, nil, nil)
	if err := saveCursor(d.statePath, "100"); err != nil {
		t.Fatal(err)
	}
	collect(d)

	d.onMessage(d.s, &discordgo.MessageCreate{Message: dm(time.Minute, 150, testOwnerID)})

	if id := readCursor(t, d); id != "150" {
		t.Fatalf("cursor = %q after a live DM, want 150", id)
	}
}

// TestCursorNeverRewinds: an out-of-order event must not pull the cursor back,
// or the next pass replays messages already handled.
func TestCursorNeverRewinds(t *testing.T) {
	dir := t.TempDir()
	d := newCatchUpDiscord(t, dir, nil, nil)
	if err := saveCursor(d.statePath, "200"); err != nil {
		t.Fatal(err)
	}
	d.setCursor("200")
	got := collect(d)

	d.onMessage(d.s, &discordgo.MessageCreate{Message: dm(time.Minute, 150, testOwnerID)})

	if len(*got) != 1 {
		t.Fatalf("the late message should still be handled, ran %d", len(*got))
	}
	if id := readCursor(t, d); id != "200" {
		t.Fatalf("cursor rewound to %q, want it left at 200", id)
	}
}

func equalStrings(a, b []string) bool {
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
