package web

// The tests of card m9-6m's session store (auth.go): a session expires
// after its ttl, Valid is false for an unknown token, Clear drops one,
// and expired entries are cleaned out of the map on read.

import (
	"testing"
	"time"
)

func TestSessionsIssueAndValid(t *testing.T) {
	s := NewSessions(time.Hour)
	tok := s.Issue()
	if len(tok) != 64 {
		t.Errorf("Issue() = %q, want 64 hex chars (32 bytes)", tok)
	}
	if !s.Valid(tok) {
		t.Error("a freshly issued token is not valid")
	}
	// Two issues are distinct — a second browser cannot ride the first's cookie.
	if other := s.Issue(); other == tok {
		t.Error("Issue returned the same value twice")
	}
}

func TestSessionsUnknownToken(t *testing.T) {
	s := NewSessions(time.Hour)
	s.Issue()
	if s.Valid("0000000000000000000000000000000000000000000000000000000000000000") {
		t.Error("an unknown token validated")
	}
	if s.Valid("") {
		t.Error("the empty token validated")
	}
}

func TestSessionsExpireAfterTTL(t *testing.T) {
	s := NewSessions(20 * time.Millisecond)
	tok := s.Issue()
	if !s.Valid(tok) {
		t.Fatal("the token is not valid inside its ttl")
	}
	time.Sleep(60 * time.Millisecond)
	if s.Valid(tok) {
		t.Error("the token is still valid after its ttl")
	}
}

func TestSessionsClear(t *testing.T) {
	s := NewSessions(time.Hour)
	tok := s.Issue()
	s.Clear(tok)
	if s.Valid(tok) {
		t.Error("a cleared token still validates")
	}
	// Clearing an unknown token is harmless.
	s.Clear("never-issued")
}

func TestSessionsCleanExpiredOnRead(t *testing.T) {
	s := NewSessions(10 * time.Millisecond)
	for i := 0; i < 5; i++ {
		s.Issue()
	}
	time.Sleep(40 * time.Millisecond)
	s.Valid("whatever") // the read purges the five expired entries
	s.mu.Lock()
	n := len(s.sessions)
	s.mu.Unlock()
	if n != 0 {
		t.Errorf("the store kept %d expired entries after a read", n)
	}
}
