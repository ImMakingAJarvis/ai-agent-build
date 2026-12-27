package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

//go:embed static
var staticFS embed.FS

const (
	maxSessions = 5
	maxFails    = 5
	failWindow  = 10 * time.Minute
	heartbeat   = 20 * time.Second
)

type attempts struct {
	n     int
	since time.Time
}

type server struct {
	addr    string // host:port of sshd
	hostKey ssh.PublicKey

	mu       sync.Mutex
	sessions map[string]*session
	opening  int
	fails    map[string]attempts
}

func newServer(addr string, hostKey ssh.PublicKey) *server {
	return &server{addr: addr, hostKey: hostKey, sessions: map[string]*session{}, fails: map[string]attempts{}}
}

func (s *server) handler() http.Handler {
	sub, _ := fs.Sub(staticFS, "static")
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(sub))
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("GET /api/stream", s.withSession(s.stream))
	mux.HandleFunc("POST /api/input", s.withSession(s.input))
	mux.HandleFunc("POST /api/resize", s.withSession(s.resize))
	mux.HandleFunc("POST /api/close", s.withSession(s.close))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if r.Method == http.MethodPost && !sameOrigin(r) {
			fail(w, http.StatusForbidden, "cross-site request refused")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// sameOrigin: every browser sends Origin on a POST.
func sameOrigin(r *http.Request) bool {
	u, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && u.Scheme == "https" && u.Host == r.Host
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// reserve counts the try before it is made, so parallel guesses do not slip
// past the limit. A good login clears the count.
func (s *server) reserve(ip string) (code int, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, a := range s.fails {
		if now.Sub(a.since) > failWindow {
			delete(s.fails, k)
		}
	}
	a := s.fails[ip]
	if a.n >= maxFails {
		return http.StatusTooManyRequests, "Too many failed logins. Try again in 10 minutes."
	}
	if len(s.sessions)+s.opening >= maxSessions {
		return http.StatusServiceUnavailable, "Too many terminals are open. Close one first."
	}
	if a.n == 0 {
		a.since = now
	}
	a.n++
	s.fails[ip] = a
	s.opening++
	return 0, ""
}

type size struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

func (z size) ok() bool { return z.Cols > 0 && z.Cols <= 1000 && z.Rows > 0 && z.Rows <= 1000 }

func (s *server) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		User     string `json:"user"`
		Password string `json:"password"`
		size
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in) != nil || in.User == "" || in.Password == "" || !in.size.ok() {
		fail(w, http.StatusBadRequest, "Enter a user name and a password.")
		return
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if code, msg := s.reserve(ip); code != 0 {
		fail(w, code, msg)
		return
	}
	ses, err := s.open(in.User, in.Password, in.size)
	s.mu.Lock()
	s.opening--
	if err == nil {
		s.sessions[ses.token] = ses
		delete(s.fails, ip)
	}
	s.mu.Unlock()
	if err != nil {
		log.Printf("login failed: user %q from %s: %v", in.User, ip, err)
		if strings.Contains(err.Error(), "unable to authenticate") {
			fail(w, http.StatusUnauthorized, "Wrong user name or password.")
			return
		}
		fail(w, http.StatusBadGateway, "Could not open a shell on the box: "+err.Error())
		return
	}
	log.Printf("login: user %q from %s", in.User, ip)
	go func() {
		ses.sh.Wait()
		s.end(ses, "the shell exited")
	}()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"token": ses.token})
}

// open logs in to sshd with the password. The password is not kept.
func (s *server) open(user, password string, z size) (*session, error) {
	conn, err := net.DialTimeout("tcp", s.addr, 10*time.Second)
	if err != nil {
		return nil, err
	}
	conn.SetDeadline(time.Now().Add(20 * time.Second))
	c, chans, reqs, err := ssh.NewClientConn(conn, s.addr, &ssh.ClientConfig{
		User:              user,
		Auth:              []ssh.AuthMethod{ssh.Password(password)},
		HostKeyCallback:   ssh.FixedHostKey(s.hostKey),
		HostKeyAlgorithms: []string{s.hostKey.Type()},
	})
	if err != nil {
		conn.Close()
		return nil, err
	}
	cl := ssh.NewClient(c, chans, reqs)
	ses, err := shell(cl, z)
	if err != nil {
		cl.Close()
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	ses.who = user
	return ses, nil
}

func shell(cl *ssh.Client, z size) (*session, error) {
	sh, err := cl.NewSession()
	if err != nil {
		return nil, err
	}
	if err := sh.RequestPty("xterm-256color", z.Rows, z.Cols, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
		return nil, fmt.Errorf("pty: %w", err)
	}
	in, err := sh.StdinPipe()
	if err != nil {
		return nil, err
	}
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	ses := &session{token: token, cl: cl, sh: sh, in: in, changed: make(chan struct{}), left: time.Now()}
	sh.Stdout, sh.Stderr = ses, ses
	return ses, sh.Shell()
}

func (s *server) end(ses *session, why string) {
	s.mu.Lock()
	_, live := s.sessions[ses.token]
	delete(s.sessions, ses.token)
	s.mu.Unlock()
	ses.cl.Close()
	ses.finish()
	if live {
		log.Printf("session of %q ended: %s", ses.who, why)
	}
}

// reap ends the shells nobody came back to.
func (s *server) reap(now time.Time) {
	s.mu.Lock()
	var gone []*session
	for _, ses := range s.sessions {
		if ses.abandoned(now) {
			gone = append(gone, ses)
		}
	}
	s.mu.Unlock()
	for _, ses := range gone {
		s.end(ses, "nobody was watching it")
	}
}

func (s *server) withSession(h func(http.ResponseWriter, *http.Request, *session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		s.mu.Lock()
		ses := s.sessions[token]
		s.mu.Unlock()
		if ses == nil {
			fail(w, http.StatusUnauthorized, "This terminal has ended.")
			return
		}
		h(w, r, ses)
	}
}

// stream sends the kept output, then everything new until the shell ends or
// another stream takes over. X-Replay-Bytes says how much of it is old. A NUL,
// which terminals ignore, goes out when the shell is quiet so the page can
// tell a dead connection from a quiet one.
func (s *server) stream(w http.ResponseWriter, r *http.Request, ses *session) {
	viewer, pos, replay := ses.attach()
	defer ses.detach(viewer)
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Replay-Bytes", strconv.Itoa(replay))
	send := func(b []byte) bool {
		rc.SetWriteDeadline(time.Now().Add(15 * time.Second))
		_, err := w.Write(b)
		return err == nil && rc.Flush() == nil
	}
	if !send(nil) {
		return
	}
	for {
		out, next, wait, ok := ses.next(viewer, pos)
		if len(out) > 0 {
			if !send(out) {
				return
			}
			pos = next
			continue
		}
		if !ok {
			return
		}
		select {
		case <-wait:
		case <-r.Context().Done():
			return
		case <-time.After(heartbeat):
			if !send([]byte{0}) {
				return
			}
		}
	}
}

func (s *server) input(w http.ResponseWriter, r *http.Request, ses *session) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		fail(w, http.StatusRequestEntityTooLarge, "That is too much text at once.")
		return
	}
	ses.inMu.Lock()
	_, err = ses.in.Write(b)
	ses.inMu.Unlock()
	if err != nil && !errors.Is(err, io.EOF) {
		fail(w, http.StatusGone, "This terminal has ended.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) resize(w http.ResponseWriter, r *http.Request, ses *session) {
	var z size
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&z) != nil || !z.ok() {
		fail(w, http.StatusBadRequest, "bad size")
		return
	}
	ses.sh.WindowChange(z.Rows, z.Cols)
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) close(w http.ResponseWriter, _ *http.Request, ses *session) {
	s.end(ses, "closed from the page")
	w.WriteHeader(http.StatusNoContent)
}
