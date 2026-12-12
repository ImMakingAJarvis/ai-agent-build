// approver_test.go covers the Discord approver (card ELR-115, M4.4e):
// an approval.requested frame on the event stream reaches the owner as
// a question with the Approve and Deny buttons, the owner's press POSTs
// the decision with the stored hash and decided_by discord:<id>, a press
// from anyone else is ignored, an approval.reminder frame asks again,
// the message text is the stream's (already redacted) data, and any
// link in the message uses the box's LAN address, never localhost.
package approver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// recordedAsk is one Ask the fake sender got.
type recordedAsk struct {
	Text    string
	Buttons []string
}

// fakeAnswer is one scripted reply to an Ask: the choice pressed by the
// Discord user with id By; Err stands for "no press" (the ask was
// interrupted).
type fakeAnswer struct {
	Choice string
	By     string
	Err    error
}

// fakeSender records the asks it gets and answers them in order from
// Answers, repeating the last one.
type fakeSender struct {
	mu      sync.Mutex
	asks    []recordedAsk
	Answers []fakeAnswer
}

func (f *fakeSender) Ask(ctx context.Context, text string, buttons []string) (string, string, error) {
	f.mu.Lock()
	f.asks = append(f.asks, recordedAsk{Text: text, Buttons: append([]string{}, buttons...)})
	var a fakeAnswer
	if len(f.Answers) > 0 {
		a = f.Answers[0]
		if len(f.Answers) > 1 {
			f.Answers = f.Answers[1:]
		}
	}
	f.mu.Unlock()
	return a.Choice, a.By, a.Err
}

func (f *fakeSender) asksSnapshot() []recordedAsk {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedAsk{}, f.asks...)
}

// post is one POST /v1/tasks/{id}/approvals the fake loopd got.
type post struct {
	Path string
	Body map[string]string
	Auth string
}

// fakeLoopd fakes the two loopd endpoints the approver talks to:
// GET /v1/events streams the frames pushed on its channel (SSE format)
// and POST /v1/tasks/{id}/approvals records the decision body.
type fakeLoopd struct {
	srv       *httptest.Server
	frames    chan string
	connected chan struct{}
	mu        sync.Mutex
	posts     []post
}

func newFakeLoopd(t *testing.T) *fakeLoopd {
	t.Helper()
	f := &fakeLoopd{frames: make(chan string), connected: make(chan struct{})}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeLoopd) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/events":
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-f.connected:
		default:
			close(f.connected)
		}
		// The loop ends when the client goes away (the request context
		// is done), not when the channel closes: a blocked range would
		// keep this handler alive and hang Server.Close in the cleanup.
		for {
			select {
			case <-r.Context().Done():
				return
			case frame := <-f.frames:
				io.WriteString(w, frame)
				w.(http.Flusher).Flush()
			}
		}
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/approvals"):
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.posts = append(f.posts, post{Path: r.URL.Path, Body: body, Auth: r.Header.Get("Authorization")})
		f.mu.Unlock()
		io.WriteString(w, `{"changed":true}`)
	default:
		http.NotFound(w, r)
	}
}

// sendFrame pushes one SSE frame onto the stream.
func (f *fakeLoopd) sendFrame(t *testing.T, typ string, d approvalData) {
	t.Helper()
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case f.frames <- "id: 1\nevent: " + typ + "\ndata: " + string(b) + "\n\n":
	case <-time.After(2 * time.Second):
		t.Fatal("frame not taken: the approver is not following the stream")
	}
}

// waitPost waits for the first recorded POST.
func (f *fakeLoopd) waitPost(t *testing.T) post {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		f.mu.Lock()
		if len(f.posts) > 0 {
			p := f.posts[0]
			f.mu.Unlock()
			return p
		}
		f.mu.Unlock()
		select {
		case <-deadline:
			t.Fatal("no POST /v1/tasks/{id}/approvals within 2s")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// noPosts confirms no decision POST landed within a short window.
func (f *fakeLoopd) noPosts(t *testing.T) {
	t.Helper()
	time.Sleep(150 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.posts) != 0 {
		t.Fatalf("got %d approval POSTs, want none: %+v", len(f.posts), f.posts)
	}
}

const (
	owner    = "123456789012345678"
	stranger = "999999999999999999"
)

// runApprover starts a.Run against the fake loopd and returns its
// context cancel.
func runApprover(t *testing.T, f *fakeLoopd, a *Approver) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a.LoopdURL = f.srv.URL
	a.Token = "test-token"
	go func() { _ = a.Run(ctx) }()
	select {
	case <-f.connected:
	case <-time.After(2 * time.Second):
		t.Fatal("the approver never connected to /v1/events")
	}
}

func testApproval() approvalData {
	return approvalData{
		Job:        "j1",
		ApprovalID: "ap1",
		Hash:       "abc123hash",
		Summary:    `read_file: {"path":"/etc/passwd"}`,
	}
}

// TestRequestPostedWithButtons: an approval.requested frame reaches the
// owner as a question whose text is the request summary and whose
// buttons are Approve and Deny.
func TestRequestPostedWithButtons(t *testing.T) {
	f := newFakeLoopd(t)
	s := &fakeSender{Answers: []fakeAnswer{{Err: errors.New("no press")}}}
	runApprover(t, f, &Approver{OwnerID: owner, Send: s})

	f.sendFrame(t, "approval.requested", testApproval())
	deadline := time.After(2 * time.Second)
	for {
		if got := s.asksSnapshot(); len(got) == 1 {
			if !strings.Contains(got[0].Text, `read_file: {"path":"/etc/passwd"}`) {
				t.Errorf("ask text = %q, want it to carry the request summary", got[0].Text)
			}
			if len(got[0].Buttons) != 2 || got[0].Buttons[0] != "Approve" || got[0].Buttons[1] != "Deny" {
				t.Errorf("buttons = %v, want [Approve Deny]", got[0].Buttons)
			}
			break
		}
		select {
		case <-deadline:
			t.Fatalf("the request never reached the sender: %v", s.asksSnapshot())
		case <-time.After(10 * time.Millisecond):
		}
	}
	f.noPosts(t)
}

// TestApprovePressCallsEndpointWithHash: the owner's Approve press
// POSTs /v1/tasks/{job}/approvals with the approval id, the stored hash
// and decided_by discord:<owner>.
func TestApprovePressCallsEndpointWithHash(t *testing.T) {
	f := newFakeLoopd(t)
	s := &fakeSender{Answers: []fakeAnswer{{Choice: "Approve", By: owner}}}
	runApprover(t, f, &Approver{OwnerID: owner, Send: s})

	f.sendFrame(t, "approval.requested", testApproval())
	p := f.waitPost(t)
	if p.Path != "/v1/tasks/j1/approvals" {
		t.Errorf("POST path = %q, want /v1/tasks/j1/approvals", p.Path)
	}
	if got := p.Body["approval_id"]; got != "ap1" {
		t.Errorf("approval_id = %q, want ap1", got)
	}
	if got := p.Body["hash"]; got != "abc123hash" {
		t.Errorf("hash = %q, want the stored hash abc123hash", got)
	}
	if got := p.Body["decision"]; got != "approve" {
		t.Errorf("decision = %q, want approve", got)
	}
	if got := p.Body["decided_by"]; got != "discord:"+owner {
		t.Errorf("decided_by = %q, want discord:<owner>", got)
	}
	if got := p.Auth; got != "Bearer test-token" {
		t.Errorf("auth = %q, want the loopd bearer token", got)
	}
}

// TestDenyPressSendsNote: the owner's Deny press POSTs decision deny
// with a note.
func TestDenyPressSendsNote(t *testing.T) {
	f := newFakeLoopd(t)
	s := &fakeSender{Answers: []fakeAnswer{{Choice: "Deny", By: owner}}}
	runApprover(t, f, &Approver{OwnerID: owner, Send: s})

	f.sendFrame(t, "approval.requested", testApproval())
	p := f.waitPost(t)
	if got := p.Body["decision"]; got != "deny" {
		t.Errorf("decision = %q, want deny", got)
	}
	if p.Body["note"] == "" {
		t.Error("note is empty, want a note with the denial")
	}
	if got := p.Body["decided_by"]; got != "discord:"+owner {
		t.Errorf("decided_by = %q, want discord:<owner>", got)
	}
}

// TestPressFromNonOwnerIgnored: a press by a Discord user who is not
// the owner changes nothing — no POST.
func TestPressFromNonOwnerIgnored(t *testing.T) {
	f := newFakeLoopd(t)
	s := &fakeSender{Answers: []fakeAnswer{{Choice: "Approve", By: stranger}}}
	runApprover(t, f, &Approver{OwnerID: owner, Send: s})

	f.sendFrame(t, "approval.requested", testApproval())
	// The ask must have happened…
	deadline := time.After(2 * time.Second)
	for len(s.asksSnapshot()) == 0 {
		select {
		case <-deadline:
			t.Fatal("the request never reached the sender")
		case <-time.After(10 * time.Millisecond):
		}
	}
	// …and the stranger's press must have been ignored.
	f.noPosts(t)
}

// TestReminderPostedAgain: an approval.reminder frame for an approval
// the owner never answered asks the owner again, and the second press
// decides it.
func TestReminderPostedAgain(t *testing.T) {
	f := newFakeLoopd(t)
	s := &fakeSender{Answers: []fakeAnswer{
		{Err: errors.New("no press")},  // the first ask went unanswered
		{Choice: "Approve", By: owner}, // the reminder is answered
	}}
	runApprover(t, f, &Approver{OwnerID: owner, Send: s})

	d := testApproval()
	f.sendFrame(t, "approval.requested", d)
	f.sendFrame(t, "approval.reminder", d)

	p := f.waitPost(t)
	if got := p.Body["approval_id"]; got != "ap1" {
		t.Errorf("approval_id = %q, want ap1", got)
	}
	if got := p.Body["decision"]; got != "approve" {
		t.Errorf("decision = %q, want approve", got)
	}
	if got := len(s.asksSnapshot()); got != 2 {
		t.Errorf("asks = %d, want 2 (the request and the reminder)", got)
	}
}

// TestRequestTextRedacted: the approver posts the stream's data, which
// the API has already passed through the redactor — it never fetches
// raw text elsewhere. A redacted summary on the stream reaches Discord
// redacted.
func TestRequestTextRedacted(t *testing.T) {
	f := newFakeLoopd(t)
	s := &fakeSender{Answers: []fakeAnswer{{Err: errors.New("no press")}}}
	runApprover(t, f, &Approver{OwnerID: owner, Send: s})

	d := testApproval()
	d.Summary = "shell: echo token=[REDACTED]"
	f.sendFrame(t, "approval.requested", d)
	deadline := time.After(2 * time.Second)
	for {
		if got := s.asksSnapshot(); len(got) == 1 {
			if !strings.Contains(got[0].Text, "[REDACTED]") {
				t.Errorf("ask text = %q, want the redacted summary", got[0].Text)
			}
			break
		}
		select {
		case <-deadline:
			t.Fatal("the request never reached the sender")
		case <-time.After(10 * time.Millisecond):
		}
	}
	// The approver only talked to the stream: nothing else to leak from.
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.posts) != 0 {
		t.Errorf("posts = %+v, want none", f.posts)
	}
}

// TestLinkUsesLANAddress: a link in the Discord message uses the box's
// LAN address, never localhost — the message lands on the owner's
// phone, not on the box.
func TestLinkUsesLANAddress(t *testing.T) {
	f := newFakeLoopd(t)
	s := &fakeSender{Answers: []fakeAnswer{{Err: errors.New("no press")}}}
	runApprover(t, f, &Approver{OwnerID: owner, Send: s,
		LinkBase: "http://111.1.2.27:9110"})

	f.sendFrame(t, "approval.requested", testApproval())
	deadline := time.After(2 * time.Second)
	for {
		if got := s.asksSnapshot(); len(got) == 1 {
			if !strings.Contains(got[0].Text, "http://111.1.2.27:9110/v1/tasks/j1") {
				t.Errorf("ask text = %q, want a link on the LAN address", got[0].Text)
			}
			if strings.Contains(got[0].Text, "localhost") || strings.Contains(got[0].Text, "127.0.0.1") {
				t.Errorf("ask text = %q, must not carry localhost or 127.0.0.1", got[0].Text)
			}
			break
		}
		select {
		case <-deadline:
			t.Fatal("the request never reached the sender")
		case <-time.After(10 * time.Millisecond):
		}
	}
	f.noPosts(t)
}
