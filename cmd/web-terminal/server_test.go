package main

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func signer(t *testing.T) ssh.Signer {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// fakeSSHD takes the password "right" and echoes what it is sent. "exit" ends
// the shell; a resize prints the new size.
func fakeSSHD(t *testing.T, key ssh.Signer) string {
	t.Helper()
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if string(p) == "right" {
			return nil, nil
		}
		return nil, errors.New("no")
	}}
	cfg.AddHostKey(key)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, creqs, err := nc.Accept()
					if err != nil {
						return
					}
					go func() {
						for r := range creqs {
							if r.Type == "window-change" {
								var w struct{ Cols, Rows, X, Y uint32 }
								ssh.Unmarshal(r.Payload, &w)
								io.WriteString(ch, "size "+strconv.Itoa(int(w.Cols))+"\n")
							}
							if r.WantReply {
								r.Reply(true, nil)
							}
						}
					}()
					go func() {
						sc := bufio.NewScanner(ch)
						for sc.Scan() {
							if sc.Text() == "exit" {
								ch.SendRequest("exit-status", false, ssh.Marshal(struct{ S uint32 }{0}))
								break
							}
							io.WriteString(ch, "echo "+sc.Text()+"\n")
						}
						ch.Close()
					}()
				}
			}()
		}
	}()
	return ln.Addr().String()
}

type client struct {
	t     *testing.T
	ts    *httptest.Server
	token string
}

func start(t *testing.T) (*server, *client) {
	t.Helper()
	key := signer(t)
	s := newServer(fakeSSHD(t, key), key.PublicKey())
	ts := httptest.NewTLSServer(s.handler())
	t.Cleanup(func() { ts.CloseClientConnections(); ts.Close() })
	return s, &client{t: t, ts: ts}
}

func (c *client) post(path, origin, body string) (int, string) {
	c.t.Helper()
	r, _ := http.NewRequest("POST", c.ts.URL+path, strings.NewReader(body))
	r.Header.Set("Origin", origin)
	r.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.ts.Client().Do(r)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (c *client) login(password string) int {
	c.t.Helper()
	code, body := c.post("/api/login", c.ts.URL, `{"user":"u","password":"`+password+`","cols":80,"rows":24}`)
	var d struct{ Token string }
	json.Unmarshal([]byte(body), &d)
	if d.Token != "" {
		c.token = d.Token
	}
	return code
}

func (c *client) stream() *http.Response {
	c.t.Helper()
	r, _ := http.NewRequest("GET", c.ts.URL+"/api/stream", nil)
	r.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.ts.Client().Do(r)
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func until(t *testing.T, r io.Reader, want string) {
	t.Helper()
	got := make(chan string, 1)
	go func() {
		var b bytes.Buffer
		p := make([]byte, 1024)
		for !strings.Contains(b.String(), want) {
			n, err := r.Read(p)
			b.Write(p[:n])
			if err != nil {
				break
			}
		}
		got <- b.String()
	}()
	select {
	case s := <-got:
		if !strings.Contains(s, want) {
			t.Fatalf("stream ended with %q, want %q", s, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no %q within 5 s", want)
	}
}

func TestShellSurvivesReconnect(t *testing.T) {
	_, c := start(t)
	if code := c.login("right"); code != 200 {
		t.Fatalf("login = %d", code)
	}
	first := c.stream()
	c.post("/api/input", c.ts.URL, "one\n")
	until(t, first.Body, "echo one")
	c.post("/api/resize", c.ts.URL, `{"cols":44,"rows":20}`)
	until(t, first.Body, "size 44")

	second := c.stream() // the phone comes back: old output again, then new
	if n, _ := strconv.Atoi(second.Header.Get("X-Replay-Bytes")); n != len("echo one\nsize 44\n") {
		t.Errorf("X-Replay-Bytes = %d", n)
	}
	until(t, second.Body, "echo one")
	if _, err := io.ReadAll(first.Body); err != nil {
		t.Errorf("the older stream should end cleanly: %v", err)
	}
	c.post("/api/input", c.ts.URL, "two\n")
	until(t, second.Body, "echo two")

	c.post("/api/input", c.ts.URL, "exit\n")
	if _, err := io.ReadAll(second.Body); err != nil {
		t.Errorf("stream after exit: %v", err)
	}
	if code := c.stream().StatusCode; code != 401 {
		t.Errorf("stream of an ended shell = %d, want 401", code)
	}
}

func TestLoginLimit(t *testing.T) {
	_, c := start(t)
	for i := range maxFails {
		if code := c.login("wrong"); code != 401 {
			t.Fatalf("wrong password %d = %d, want 401", i, code)
		}
	}
	if code := c.login("right"); code != 429 {
		t.Errorf("login after %d failures = %d, want 429", maxFails, code)
	}
}

func TestRefusals(t *testing.T) {
	s, c := start(t)
	good := `{"user":"u","password":"right","cols":80,"rows":24}`
	for _, origin := range []string{"", "https://evil.example", strings.Replace(c.ts.URL, "https", "http", 1)} {
		if code, _ := c.post("/api/login", origin, good); code != 403 {
			t.Errorf("origin %q = %d, want 403", origin, code)
		}
	}
	for _, path := range []string{"/api/input", "/api/resize", "/api/close"} {
		if code, _ := c.post(path, c.ts.URL, "x"); code != 401 {
			t.Errorf("%s without a session = %d, want 401", path, code)
		}
	}
	s.hostKey = signer(t).PublicKey() // another machine answers
	if code, _ := c.post("/api/login", c.ts.URL, good); code != 502 {
		t.Errorf("wrong host key = %d, want 502", code)
	}
}

func open(s *server) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

func TestReapEndsAbandonedShells(t *testing.T) {
	s, c := start(t)
	c.login("right")
	s.reap(time.Now().Add(detachGrace - time.Minute))
	if open(s) != 1 {
		t.Fatal("ended too early")
	}
	s.reap(time.Now().Add(detachGrace + time.Minute))
	if open(s) != 0 {
		t.Error("an abandoned shell is still open")
	}
}

func TestOldOutputIsBounded(t *testing.T) {
	ses := &session{changed: make(chan struct{})}
	v, _, _ := ses.attach()
	for range 5 {
		ses.Write(bytes.Repeat([]byte("x"), replayMax/2))
	}
	out, pos, _, ok := ses.next(v, 0)
	if len(out) != replayMax || pos != int64(replayMax/2*5) || !ok {
		t.Errorf("next = %d bytes, pos %d, ok %v", len(out), pos, ok)
	}
}
