package main

import "sync"

// historyStore is the per-user chat history (mu-5, docs/multi-user.md §4):
// alternating user/assistant turns, kept separately per owner so two users
// talking to their own bots never see each other's history. The legacy
// single-bot behaviour (one shared []string) becomes the default-owner entry.
type historyStore struct {
	mu       sync.Mutex
	turns    map[string][]string
	maxWords int
}

func newHistoryStore() *historyStore {
	return &historyStore{
		turns:    make(map[string][]string),
		maxWords: maxHistoryWords,
	}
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

// Append adds one exchange (user turn + assistant turn) and prunes to the
// word budget, exactly as the shared slice used to.
func (h *historyStore) Append(owner string, content, answer string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	turns := append(h.turns[owner], content, answer)
	pruneHistory(&turns, h.maxWords)
	h.turns[owner] = turns
}
