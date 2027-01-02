package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

func TestParseConversationLog(t *testing.T) {
	logText := `[2026-12-30 10:00:00] Nathan: first line
second line

[2026-12-30 10:00:00] Audit: !pause

[2026-12-30 10:00:01] Jarvis:
answer

[2026-12-30 10:00:02] user:alice: hello

[2026-12-30 10:00:02] Audit(user:alice): !restart

[2026-12-30 10:00:03] Jarvis[user:alice]:
hi alice
`
	entries := parseConversationLog(strings.NewReader(logText))
	if len(entries) != 4 {
		t.Fatalf("parsed %d entries, want 4: %+v", len(entries), entries)
	}
	if entries[0].Owner != users.DefaultOwner || entries[0].Role != "user" || entries[0].Content != "first line\nsecond line" {
		t.Errorf("first entry = %+v", entries[0])
	}
	if entries[1].Owner != users.DefaultOwner || entries[1].Role != "assistant" || entries[1].Content != "answer" {
		t.Errorf("second entry = %+v", entries[1])
	}
	if entries[2].Owner != "alice" || entries[2].Role != "user" || entries[2].Content != "hello" {
		t.Errorf("third entry = %+v", entries[2])
	}
	if entries[3].Owner != "alice" || entries[3].Role != "assistant" || entries[3].Content != "hi alice" {
		t.Errorf("fourth entry = %+v", entries[3])
	}
}

func TestInterleavedReplyStaysWithItsOwner(t *testing.T) {
	const logText = `[2026-12-31 00:00:00] Nathan: private question

[2026-12-31 00:00:02] user:alice: hi

[2026-12-31 00:00:05] Jarvis:
private answer

[2026-12-31 00:00:06] Jarvis[user:alice]:
hello

[2026-12-31 00:01:00] user:alice: old format question

[2026-12-31 00:01:00] Jarvis:
old format answer
`
	var got []string
	for _, e := range parseConversationLog(strings.NewReader(logText)) {
		got = append(got, e.Owner+"/"+e.Role)
	}
	d := users.DefaultOwner
	want := d + "/user alice/user " + d + "/assistant alice/assistant alice/user alice/assistant"
	if strings.Join(got, " ") != want {
		t.Fatalf("owners = %v, want %s", got, want)
	}
}

func TestHistoryLoadReplaysRecentTokenWindow(t *testing.T) {
	dir := t.TempDir()
	logText := `[2026-12-30 10:00:00] Nathan: old question

[2026-12-30 10:00:01] Jarvis:
old answer

[2026-12-30 10:00:02] Nathan: newest question

[2026-12-30 10:00:03] Jarvis:
newest answer
`
	if err := os.WriteFile(filepath.Join(dir, "discord-2026-12-30.md"), []byte(logText), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JARVIS_CHAT_HISTORY_TOKENS", "10")
	hs := newHistoryStore()
	hs.countTokens = func(content string) (int, error) { return len(content), nil }
	if err := hs.Load(dir); err != nil {
		t.Fatal(err)
	}
	history := hs.Recent(users.DefaultOwner)
	if len(history) != 2 || history[0].Content != "newest question" || history[1].Content != "newest answer" {
		t.Fatalf("replayed history = %+v, want the newest complete exchange", history)
	}
}

func TestHistoryLoadEmptyDirectory(t *testing.T) {
	hs := newHistoryStore()
	if err := hs.Load(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if got := hs.Recent(users.DefaultOwner); len(got) != 0 {
		t.Errorf("history = %+v, want empty", got)
	}
}
