package main

import (
	"os"
	"strconv"
	"sync"
)

// historyStore is the per-user chat history (mu-5, docs/multi-user.md §4):
// alternating user/assistant turns, kept separately per owner so two users
// talking to their own bots never see each other's history. The legacy
// single-bot behaviour (one shared []string) becomes the default-owner entry.
type historyStore struct {
	mu          sync.Mutex
	turns       map[string][]string
	maxWords    int
	maxMessages int
}

func newHistoryStore() *historyStore {
	return &historyStore{
		turns:       make(map[string][]string),
		maxWords:    maxHistoryWords,
		maxMessages: historyMessageLimit(),
	}
}

// historyMessageLimit reads JARVIS_CHAT_HISTORY_MESSAGES. Values below two
// are ignored because history is stored as complete user/assistant pairs.
func historyMessageLimit() int {
	limit := maxHistoryMessages
	if raw := os.Getenv("JARVIS_CHAT_HISTORY_MESSAGES"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= 2 {
			limit = parsed
		}
	}
	return limit
}

// Recent returns a copy of owner's history (never nil, so callers can pass
// it straight to the brain).
func (h *historyStore) Recent(owner string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]string, len(h.turns[owner]))
	copy(out, h.turns[owner])
	return out
}

// Append adds one exchange (user turn + assistant turn) and prunes to both
// the word budget and the configured message limit.
func (h *historyStore) Append(owner string, content, answer string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	turns := append(h.turns[owner], content, answer)
	pruneHistory(&turns, h.maxWords)
	pruneHistoryMessages(&turns, h.maxMessages)
	h.turns[owner] = turns
}

// pruneHistoryMessages keeps at most maxMessages entries without breaking
// the alternating user/assistant pairs used by Chat and buildMessages.
func pruneHistoryMessages(history *[]string, maxMessages int) {
	h := *history
	for len(h) > maxMessages && len(h) >= 2 {
		h = h[2:]
	}
	*history = h
}
