package main

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	replayMax   = 256 << 10        // output kept for a reconnecting phone
	detachGrace = 15 * time.Minute // a shell nobody is watching ends after this
)

// session is one login shell. Its output goes into a bounded buffer that a
// stream reads from by offset, so a phone that sleeps or changes network can
// come back to the same shell, and a slow reader never blocks the shell.
type session struct {
	token string
	who   string
	cl    *ssh.Client
	sh    *ssh.Session
	in    io.WriteCloser

	inMu sync.Mutex // keeps input requests whole

	mu       sync.Mutex
	buf      []byte
	base     int64         // offset of buf[0]
	changed  chan struct{} // closed and replaced on every change
	viewer   int           // number of the newest stream; older ones stop
	watching bool
	left     time.Time // when the last stream ended
	ended    bool
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *session) wake() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// Write takes the shell's output.
func (s *session) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, p...)
	if over := len(s.buf) - replayMax; over > 0 {
		s.buf = append([]byte(nil), s.buf[over:]...)
		s.base += int64(over)
	}
	s.wake()
	return len(p), nil
}

// attach makes the caller the only viewer and returns its number, where to
// start reading, and how many bytes are replay.
func (s *session) attach() (viewer int, pos int64, replay int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.viewer++
	s.watching = true
	s.wake()
	return s.viewer, s.base, len(s.buf)
}

func (s *session) detach(viewer int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.viewer == viewer {
		s.watching = false
		s.left = time.Now()
	}
}

// next returns the output from pos on. With none, it returns the channel to
// wait on. ok is false once this viewer is done.
func (s *session) next(viewer int, pos int64) (out []byte, newPos int64, wait <-chan struct{}, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.viewer != viewer {
		return nil, pos, nil, false
	}
	if pos < s.base {
		pos = s.base
	}
	if end := s.base + int64(len(s.buf)); pos < end {
		return append([]byte(nil), s.buf[pos-s.base:]...), end, nil, true
	}
	return nil, pos, s.changed, !s.ended
}

func (s *session) finish() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ended {
		s.ended = true
		s.wake()
	}
}

func (s *session) abandoned(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.watching && now.Sub(s.left) > detachGrace
}
