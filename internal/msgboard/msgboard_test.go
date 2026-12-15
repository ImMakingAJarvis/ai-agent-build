package msgboard

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestBoard(t *testing.T) (*Board, *redis.Client, string) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rdb.Close() })
	dir := t.TempDir()
	b := New(rdb, dir)
	t.Cleanup(func() { b.Close() })
	return b, rdb, dir
}

func logPath(dir, ch string) string {
	return filepath.Join(dir, "board", ch+".jsonl")
}

func readLog(t *testing.T, dir, ch string) []Post {
	t.Helper()
	f, err := os.Open(logPath(dir, ch))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var posts []Post
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var p Post
		if err := json.Unmarshal(sc.Bytes(), &p); err != nil {
			t.Fatalf("bad jsonl line %q: %v", sc.Text(), err)
		}
		posts = append(posts, p)
	}
	return posts
}

func TestAppendReadCursorPagination(t *testing.T) {
	b, _, _ := newTestBoard(t)

	want := make([]Post, 5)
	var lastCursor string
	for i := range want {
		want[i] = Post{
			From: "nathan",
			Kind: "note",
			Text: "post " + string(rune('a'+i)),
			Job:  "job-1",
			Repo: "ImMakingAJarvis/ai-agent-build",
			Path: "docs/board.md",
		}
		cursor, err := b.Append("general", want[i])
		if err != nil {
			t.Fatal(err)
		}
		if cursor == "" {
			t.Fatal("Append returned empty cursor")
		}
		lastCursor = cursor
	}

	// Page through with limit 2: pages of 2, 2, 1; each cursor is the id
	// of the last post on that page and feeds the next Read.
	after := ""
	var got []Post
	pages := 0
	for {
		posts, cursor, err := b.Read("general", after, 2)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		got = append(got, posts...)
		if len(posts) == 0 {
			break
		}
		if cursor == "" || cursor == after {
			t.Fatalf("page %d: cursor did not advance (%q)", pages, cursor)
		}
		after = cursor
		if pages > 10 {
			t.Fatal("pagination did not terminate")
		}
	}
	if len(got) != 5 {
		t.Fatalf("got %d posts, want 5", len(got))
	}
	if pages != 4 { // 2 + 2 + 1 + empty final page
		t.Errorf("pages=%d, want 4", pages)
	}
	for i, p := range got {
		if p.Text != want[i].Text || p.From != want[i].From || p.Kind != want[i].Kind {
			t.Errorf("post %d = %+v, want %+v", i, p, want[i])
		}
		if p.Channel != "general" || p.Job != want[i].Job || p.Repo != want[i].Repo || p.Path != want[i].Path {
			t.Errorf("post %d fields: %+v", i, p)
		}
		if p.ID == "" || p.TS == "" {
			t.Errorf("post %d: id/ts not filled: %+v", i, p)
		}
	}
	// Reading after the last post returns nothing and keeps the cursor.
	posts, cursor, err := b.Read("general", lastCursor, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 0 || cursor != lastCursor {
		t.Errorf("tail read: posts=%d cursor=%q want 0/%q", len(posts), cursor, lastCursor)
	}
	// Unknown channel reads empty without error.
	posts, _, err = b.Read("nowhere", "", 10)
	if err != nil || len(posts) != 0 {
		t.Errorf("empty channel read: %v %d", err, len(posts))
	}
}

func TestChannelsOrderedByActivity(t *testing.T) {
	b, _, _ := newTestBoard(t)

	if _, err := b.Append("alpha", Post{Text: "a1"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if _, err := b.Append("beta", Post{Text: "b1"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if _, err := b.Append("alpha", Post{Text: "a2"}); err != nil {
		t.Fatal(err)
	}

	chs, err := b.Channels()
	if err != nil {
		t.Fatal(err)
	}
	if len(chs) != 2 {
		t.Fatalf("channels=%d, want 2", len(chs))
	}
	// alpha was touched last, so it lists first.
	if chs[0].Name != "alpha" || chs[1].Name != "beta" {
		t.Errorf("order=%s,%s want alpha,beta", chs[0].Name, chs[1].Name)
	}
	if !chs[0].Last.After(chs[1].Last) {
		t.Errorf("alpha last=%v not after beta last=%v", chs[0].Last, chs[1].Last)
	}
	if time.Since(chs[0].Last) > time.Minute {
		t.Errorf("last activity not recent: %v", chs[0].Last)
	}
}

func TestMaxLenAndExpireSetOnStream(t *testing.T) {
	b, rdb, dir := newTestBoard(t)
	ctx := context.Background()

	// Push past the cap: the stream trims to MAXLEN ~1000 (miniredis
	// trims exactly), while the JSONL log keeps every post.
	for i := 0; i < 1100; i++ {
		if _, err := b.Append("flood", Post{Text: "m"}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := rdb.XLen(ctx, "jarvis:board:flood").Result()
	if err != nil {
		t.Fatal(err)
	}
	if n != maxLen {
		t.Errorf("stream len=%d, want %d (MAXLEN not applied?)", n, maxLen)
	}
	if logs := readLog(t, dir, "flood"); len(logs) != 1100 {
		t.Errorf("jsonl lines=%d, want 1100 (log must outlive the stream cap)", len(logs))
	}

	// EXPIRE 14d on every append: clobber the TTL, append once more, and
	// the append must have reset it to ~14 days.
	if err := rdb.Expire(ctx, "jarvis:board:flood", time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Append("flood", Post{Text: "one more"}); err != nil {
		t.Fatal(err)
	}
	ttl, err := rdb.TTL(ctx, "jarvis:board:flood").Result()
	if err != nil {
		t.Fatal(err)
	}
	if ttl <= 13*24*time.Hour || ttl > streamTTL {
		t.Errorf("ttl=%v, want (~]%s", ttl, streamTTL)
	}
}

func TestJSONLMirrorExact(t *testing.T) {
	b, _, dir := newTestBoard(t)

	full := Post{
		ID:   "p-full",
		From: "agent",
		Kind: "answer",
		Text: "hello \"world\"\nsecond line",
		Job:  "job-9",
		Repo: "org/repo",
		Path: "a/b.md",
		TS:   "2026-12-14T19:00:00Z",
	}
	minimal := Post{From: "nathan", Kind: "note", Text: "minimal"}
	for _, p := range []Post{full, minimal} {
		if _, err := b.Append("mixed", p); err != nil {
			t.Fatal(err)
		}
	}

	logged := readLog(t, dir, "mixed")
	if len(logged) != 2 {
		t.Fatalf("jsonl lines=%d, want 2", len(logged))
	}
	if logged[0].ID != full.ID || logged[0].Channel != "mixed" ||
		logged[0].From != full.From || logged[0].Kind != full.Kind ||
		logged[0].Text != full.Text || logged[0].Job != full.Job ||
		logged[0].Repo != full.Repo || logged[0].Path != full.Path ||
		logged[0].TS != full.TS {
		t.Errorf("jsonl[0]=%+v want %+v", logged[0], full)
	}
	// The minimal post came back with generated id, channel and ts filled.
	if logged[1].From != "nathan" || logged[1].Kind != "note" || logged[1].Text != "minimal" {
		t.Errorf("jsonl[1]=%+v", logged[1])
	}
	if logged[1].Channel != "mixed" || logged[1].ID == "" || logged[1].TS == "" {
		t.Errorf("jsonl[1] not normalized: %+v", logged[1])
	}
	if _, err := time.Parse(time.RFC3339, logged[1].TS); err != nil {
		t.Errorf("jsonl[1].TS not RFC3339: %q", logged[1].TS)
	}
	// The log mirrors the stream exactly.
	posts, _, err := b.Read("mixed", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 2 || posts[0] != logged[0] || posts[1] != logged[1] {
		t.Errorf("stream/log mismatch:\nstream=%+v\nlog=%+v", posts, logged)
	}
	// Raw line check: one JSON object per line, exact field set.
	raw, err := os.ReadFile(logPath(dir, "mixed"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("raw lines=%d", len(lines))
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(lines[1]), &keys); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "channel", "from", "kind", "text", "job", "repo", "path", "ts"} {
		if _, ok := keys[k]; !ok {
			t.Errorf("jsonl line missing field %q", k)
		}
	}
}

func TestSingleWriterPerChannelLog(t *testing.T) {
	mr := miniredis.RunT(t)
	dir := t.TempDir()
	rdb1 := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	rdb2 := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rdb1.Close(); rdb2.Close() })

	b1 := New(rdb1, dir)
	b2 := New(rdb2, dir)
	t.Cleanup(func() { b1.Close(); b2.Close() })

	if _, err := b1.Append("solo", Post{Text: "from board 1"}); err != nil {
		t.Fatal(err)
	}
	// A second writer on the same channel must fail, not interleave.
	if _, err := b2.Append("solo", Post{Text: "from board 2"}); err == nil {
		t.Error("second writer succeeded; want lock error")
	} else if !strings.Contains(err.Error(), "writer") {
		t.Errorf("err=%v, want a writer-lock error", err)
	}
	// A different channel on the same board is unaffected.
	if _, err := b2.Append("other", Post{Text: "ok"}); err != nil {
		t.Errorf("other channel blocked: %v", err)
	}
	if logs := readLog(t, dir, "solo"); len(logs) != 1 || logs[0].Text != "from board 1" {
		t.Errorf("solo log=%+v, want only board 1's post", logs)
	}
	// After the owner closes, the lock frees for the next writer.
	if err := b1.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := b2.Append("solo", Post{Text: "handed over"}); err != nil {
		t.Errorf("append after owner closed: %v", err)
	}
	if logs := readLog(t, dir, "solo"); len(logs) != 2 {
		t.Errorf("solo log=%d lines, want 2", len(logs))
	}
}

func TestJoinLeaveCursors(t *testing.T) {
	b, _, _ := newTestBoard(t)

	if _, err := b.Append("crew", Post{Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"nathan", "brain", "helper"} {
		if err := b.Join("crew", id); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Leave("crew", "helper"); err != nil {
		t.Fatal(err)
	}
	chs, err := b.Channels()
	if err != nil {
		t.Fatal(err)
	}
	if len(chs) != 1 || chs[0].Name != "crew" || chs[0].Members != 2 {
		t.Errorf("channels=%+v, want crew with 2 members", chs)
	}

	if err := b.SetCursor("reader-1", "crew", "42-0"); err != nil {
		t.Fatal(err)
	}
	got, err := b.GetCursor("reader-1", "crew")
	if err != nil || got != "42-0" {
		t.Errorf("cursor=%q err=%v, want 42-0", got, err)
	}
	// Per reader and per channel: a different reader sees nothing yet.
	got, err = b.GetCursor("reader-2", "crew")
	if err != nil || got != "" {
		t.Errorf("unknown reader cursor=%q err=%v, want \"\"/nil", got, err)
	}
	got, err = b.GetCursor("reader-1", "other")
	if err != nil || got != "" {
		t.Errorf("other channel cursor=%q err=%v, want \"\"/nil", got, err)
	}
}
