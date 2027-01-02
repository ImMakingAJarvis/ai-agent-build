package main

import (
	"bufio"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/hermes"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// historyEntry is one role/content turn plus its engine token count. Keeping
// the role makes a failed, unanswered user message safe to retain: the next
// chat turn does not have to invent an assistant reply for it.
type historyEntry struct {
	Role    string
	Content string
	Tokens  int
}

// historyStore is the per-user chat history (mu-5, docs/multi-user.md §4).
// The durable Markdown log is the source of truth across restarts; the
// in-memory suffix is a rolling window of at least maxHistoryTokens content
// tokens, rather than a fixed number of turns or words.
type historyStore struct {
	mu        sync.Mutex
	turns     map[string][]historyEntry
	maxTokens int
	// countTokens is injectable for tests. Production uses the primary
	// engine's /v1/tokenize method; the default is a local fallback for
	// tests and for engines without that endpoint.
	countTokens func(string) (int, error)
}

func newHistoryStore() *historyStore {
	return &historyStore{
		turns:       make(map[string][]historyEntry),
		maxTokens:   historyTokenBudget(),
		countTokens: estimateTokens,
	}
}

func historyTokenBudget() int {
	if value := os.Getenv("JARVIS_CHAT_HISTORY_TOKENS"); value != "" {
		if n, err := strconv.Atoi(value); err == nil && n > 0 {
			return n
		}
	}
	return maxHistoryTokens
}

// estimateTokens is only a fallback when /v1/tokenize is unavailable. It is
// deliberately not used by the production daemon, which installs the
// engine client's Tokenize method.
func estimateTokens(content string) (int, error) {
	if content == "" {
		return 0, nil
	}
	return (utf8.RuneCountInString(content) + 3) / 4, nil
}

func (h *historyStore) tokenCount(content string) int {
	if h.countTokens != nil {
		if n, err := h.countTokens(content); err == nil && n >= 0 {
			return n
		}
	}
	n, _ := estimateTokens(content)
	return n
}

// Recent returns a copy of owner's role-aware history (never nil, so callers
// can pass it straight to the brain).
func (h *historyStore) Recent(owner string) []hermes.HistoryEntry {
	owner = users.Resolve(owner)
	h.mu.Lock()
	defer h.mu.Unlock()
	entries := h.turns[owner]
	out := make([]hermes.HistoryEntry, len(entries))
	for i, entry := range entries {
		out[i] = hermes.HistoryEntry{Role: entry.Role, Content: entry.Content}
	}
	return out
}

// Append retains the legacy whole-exchange helper for tests and other
// callers. The daemon uses AppendMessage and AppendAnswer so an incoming DM
// is retained even when classification or the brain fails.
func (h *historyStore) Append(owner, content, answer string) {
	owner = users.Resolve(owner)
	userTokens := h.tokenCount(content)
	answerTokens := h.tokenCount(answer)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.turns[owner] = append(h.turns[owner],
		historyEntry{Role: "user", Content: content, Tokens: userTokens},
		historyEntry{Role: "assistant", Content: answer, Tokens: answerTokens})
	h.pruneLocked(owner)
}

// AppendMessage records an incoming owner message immediately.
func (h *historyStore) AppendMessage(owner, content string) {
	owner = users.Resolve(owner)
	tokens := h.tokenCount(content)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.turns[owner] = append(h.turns[owner], historyEntry{
		Role: "user", Content: content, Tokens: tokens,
	})
	h.pruneLocked(owner)
}

// AppendAnswer records an assistant answer when one was produced.
func (h *historyStore) AppendAnswer(owner, answer string) {
	owner = users.Resolve(owner)
	tokens := h.tokenCount(answer)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.turns[owner] = append(h.turns[owner], historyEntry{
		Role: "assistant", Content: answer, Tokens: tokens,
	})
	h.pruneLocked(owner)
}

// pruneLocked keeps the newest suffix that still contains at least the
// requested token budget. It removes oldest complete exchanges only when the
// remaining suffix would still meet that minimum; a single oversized turn is
// always kept so the current message is never lost.
func (h *historyStore) pruneLocked(owner string) {
	entries := h.turns[owner]
	total := 0
	for _, entry := range entries {
		total += entry.Tokens
	}
	for total > h.maxTokens && len(entries) > 1 {
		remove := 1
		if entries[0].Role == "user" && len(entries) > 1 && entries[1].Role == "assistant" {
			remove = 2
		}
		nextTotal := total
		for _, entry := range entries[:remove] {
			nextTotal -= entry.Tokens
		}
		if nextTotal < h.maxTokens {
			break
		}
		entries = entries[remove:]
		total = nextTotal
	}
	// Never start with an assistant reply left over from an older prune.
	for len(entries) > 0 && entries[0].Role == "assistant" {
		total -= entries[0].Tokens
		entries = entries[1:]
	}
	h.turns[owner] = entries
}

// Load replays the daily Discord Markdown logs into per-user history. It is
// called once at daemon startup, before any bot can handle a message. Only
// the newest suffix needed to reach the token budget is tokenized, so a long
// old log does not cause one HTTP request per historical message.
func (h *historyStore) Load(dir string) error {
	if dir == "" {
		return nil
	}
	files, err := filepath.Glob(filepath.Join(dir, "discord-*.md"))
	if err != nil {
		return err
	}
	grouped := make(map[string][]historyEntry)
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			log.Printf("jarvis-chat: conversation history %s: %v", name, err)
			continue
		}
		entries := parseConversationLog(f)
		f.Close()
		for _, entry := range entries {
			owner := users.Resolve(entry.Owner)
			grouped[owner] = append(grouped[owner], historyEntry{
				Role: entry.Role, Content: entry.Content,
			})
		}
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	for owner, entries := range grouped {
		h.turns[owner] = h.recentFromLog(entries)
	}
	return nil
}

// recentFromLog selects the newest entries until the rolling window reaches
// the minimum token budget. The entry that crosses the budget is retained,
// which is what makes this a minimum rather than a lossy maximum.
func (h *historyStore) recentFromLog(entries []historyEntry) []historyEntry {
	if len(entries) == 0 {
		return nil
	}
	reverse := make([]historyEntry, 0, len(entries))
	total := 0
	for i := len(entries) - 1; i >= 0; {
		entry := entries[i]
		entry.Tokens = h.tokenCount(entry.Content)
		reverse = append(reverse, entry)
		total += entry.Tokens
		i--
		// An assistant reply and its preceding user turn are one exchange
		// for replay purposes; never return an orphaned assistant alone.
		if entry.Role == "assistant" && i >= 0 && entries[i].Role == "user" {
			previous := entries[i]
			previous.Tokens = h.tokenCount(previous.Content)
			reverse = append(reverse, previous)
			total += previous.Tokens
			i--
		}
		if total >= h.maxTokens {
			break
		}
	}
	out := make([]historyEntry, len(reverse))
	for i := range reverse {
		out[len(reverse)-1-i] = reverse[i]
	}
	return out
}

type conversationEntry struct {
	Owner   string
	Role    string
	Content string
}

var conversationHeader = regexp.MustCompile(`^\[([^\]]+)\] (Nathan|Jarvis|Jarvis\[user:[^\]]+\]|user:[^\]]+):(.*)$`)
var auditHeader = regexp.MustCompile(`^\[[^\]]+\] (Audit|Audit\(user:[^\]]+\)):(.*)$`)

// parseConversationLog reads both the old combined exchange format and the
// new separate user/assistant entries. Content may span lines; a header is
// recognized only at the start of a line. Blank separators are trimmed when
// an entry is flushed.
//
// An untagged "Jarvis:" belongs to the default owner, except in the old
// format, which wrote a question and its reply together under one timestamp:
// there it belongs to the user above it. Inheriting across timestamps would
// give a member who wrote in between the reply meant for the default owner.
func parseConversationLog(r io.Reader) []conversationEntry {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 1024), 1024*1024)
	var out []conversationEntry
	var current *conversationEntry
	lastUserOwner, lastUserAt := "", ""
	skippingAudit := false
	flush := func() {
		if current != nil {
			current.Content = strings.TrimSpace(current.Content)
			if current.Content != "" {
				out = append(out, *current)
			}
		}
		current = nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		if auditHeader.MatchString(line) {
			flush()
			skippingAudit = true
			continue
		}
		match := conversationHeader.FindStringSubmatch(line)
		if match != nil {
			skippingAudit = false
			flush()
			at, speaker := match[1], match[2]
			content := strings.TrimPrefix(match[3], " ")
			if speaker == "Jarvis" || strings.HasPrefix(speaker, "Jarvis[user:") {
				owner := users.DefaultOwner
				if at == lastUserAt {
					owner = lastUserOwner
				}
				if strings.HasPrefix(speaker, "Jarvis[user:") {
					owner = strings.TrimSuffix(strings.TrimPrefix(speaker, "Jarvis["), "]")
					owner = strings.TrimPrefix(owner, "user:")
				}
				current = &conversationEntry{Owner: owner, Role: "assistant", Content: content}
				continue
			}
			owner := speaker
			if speaker == "Nathan" {
				owner = users.DefaultOwner
			} else {
				owner = strings.TrimPrefix(speaker, "user:")
			}
			lastUserOwner, lastUserAt = owner, at
			current = &conversationEntry{Owner: owner, Role: "user", Content: content}
			continue
		}
		if skippingAudit {
			continue
		}
		if current != nil {
			if current.Content == "" {
				current.Content = line
			} else {
				current.Content += "\n" + line
			}
		}
	}
	flush()
	return out
}
