package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// The Chat page tests (card m9-7f) use chatClient, below. The Client
// interface gained ChatSessions, ChatSend and ChatEvents, so every
// other stub in the package grows the three no-op answers here (the
// secretspage_test.go pattern): none of the other pages call them.

func (fakeClient) ChatSessions(context.Context) ([]ChatSession, error) { return nil, nil }
func (fakeClient) ChatSend(context.Context, string, string) (string, error) {
	return "", nil
}
func (fakeClient) ChatEvents(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}

func (overviewClient) ChatSessions(context.Context) ([]ChatSession, error) { return nil, nil }
func (overviewClient) ChatSend(context.Context, string, string) (string, error) {
	return "", nil
}
func (overviewClient) ChatEvents(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}

func (waitingClient) ChatSessions(context.Context) ([]ChatSession, error) { return nil, nil }
func (waitingClient) ChatSend(context.Context, string, string) (string, error) {
	return "", nil
}
func (waitingClient) ChatEvents(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}

func (queueClient) ChatSessions(context.Context) ([]ChatSession, error) { return nil, nil }
func (queueClient) ChatSend(context.Context, string, string) (string, error) {
	return "", nil
}
func (queueClient) ChatEvents(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}

func (connsClient) ChatSessions(context.Context) ([]ChatSession, error) { return nil, nil }
func (connsClient) ChatSend(context.Context, string, string) (string, error) {
	return "", nil
}
func (connsClient) ChatEvents(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}

func (loginStub) ChatSessions(context.Context) ([]ChatSession, error) { return nil, io.EOF }
func (loginStub) ChatSend(context.Context, string, string) (string, error) {
	return "", io.EOF
}
func (loginStub) ChatEvents(context.Context, string) (io.ReadCloser, error) {
	return nil, io.EOF
}

func (c *actionClient) ChatSessions(context.Context) ([]ChatSession, error) { return nil, nil }
func (c *actionClient) ChatSend(context.Context, string, string) (string, error) {
	return "", nil
}
func (c *actionClient) ChatEvents(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}

func (c *taskClient) ChatSessions(context.Context) ([]ChatSession, error) { return nil, nil }
func (c *taskClient) ChatSend(context.Context, string, string) (string, error) {
	return "", nil
}
func (c *taskClient) ChatEvents(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}

func (c *modelsClient) ChatSessions(context.Context) ([]ChatSession, error) { return nil, nil }
func (c *modelsClient) ChatSend(context.Context, string, string) (string, error) {
	return "", nil
}
func (c *modelsClient) ChatEvents(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}

func (c *historyClient) ChatSessions(context.Context) ([]ChatSession, error) { return nil, nil }
func (c *historyClient) ChatSend(context.Context, string, string) (string, error) {
	return "", nil
}
func (c *historyClient) ChatEvents(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}

func (c *configClient) ChatSessions(context.Context) ([]ChatSession, error) { return nil, nil }
func (c *configClient) ChatSend(context.Context, string, string) (string, error) {
	return "", nil
}
func (c *configClient) ChatEvents(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}

func (c *secretsClient) ChatSessions(context.Context) ([]ChatSession, error) { return nil, nil }
func (c *secretsClient) ChatSend(context.Context, string, string) (string, error) {
	return "", nil
}
func (c *secretsClient) ChatEvents(context.Context, string) (io.ReadCloser, error) {
	return nil, errors.New("not in this test")
}

// chatClient is a Client whose ChatSessions answer the test controls
// and which records what ChatSend and ChatEvents were called with (card
// m9-7f). Every other method answers empty: the Chat page calls only
// the three.
type chatClient struct {
	sessions []ChatSession
	listErr  error
	sendErr  error
	events   io.ReadCloser
	eventsID string // the session ChatEvents was called with
	sent     []string
	sendSess []string
}

func (c *chatClient) Overview(context.Context) (Overview, error) { return Overview{}, nil }
func (c *chatClient) Waiting(context.Context) (Waiting, error)   { return Waiting{}, nil }
func (c *chatClient) Events(context.Context) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
func (c *chatClient) Queue(context.Context) (Queue, error) { return Queue{}, nil }
func (c *chatClient) Order(context.Context, []string) error       { return nil }
func (c *chatClient) Hold(context.Context, string, string) error  { return nil }
func (c *chatClient) Release(context.Context, string) error       { return nil }
func (c *chatClient) SetClass(context.Context, string, string) error { return nil }
func (c *chatClient) Connections(context.Context) (Conns, error)     { return Conns{}, nil }
func (c *chatClient) Task(context.Context, string) (Task, error)     { return Task{}, nil }
func (c *chatClient) TaskMessages(context.Context, string) ([]Message, error) {
	return nil, nil
}
func (c *chatClient) TaskApprovals(context.Context, string) ([]Approval, error) {
	return nil, nil
}
func (c *chatClient) Decide(context.Context, string, string, string, string) error {
	return nil
}
func (c *chatClient) History(context.Context, int) (History, error) { return History{}, nil }
func (c *chatClient) ConfigDoc(context.Context) (ConfigDoc, error)  { return ConfigDoc{}, nil }
func (c *chatClient) SaveConfig(context.Context, string) error      { return nil }
func (c *chatClient) SecretsList(context.Context) ([]SecretInfo, error) { return nil, nil }
func (c *chatClient) SecretsAdd(context.Context, string, string) error  { return nil }
func (c *chatClient) SecretsRemove(context.Context, string) error       { return nil }
func (c *chatClient) ChatSessions(context.Context) ([]ChatSession, error) {
	return c.sessions, c.listErr
}
func (c *chatClient) ChatSend(_ context.Context, session, message string) (string, error) {
	c.sendSess = append(c.sendSess, session)
	c.sent = append(c.sent, message)
	if c.sendErr != nil {
		return "", c.sendErr
	}
	if session == "" {
		return "chat-new1", nil
	}
	return session, nil
}
func (c *chatClient) ChatEvents(_ context.Context, session string) (io.ReadCloser, error) {
	c.eventsID = session
	if c.events == nil {
		return nil, errors.New("no stream in this test")
	}
	return c.events, nil
}

const loopAddr = "127.0.0.1:44444"

// TestChatPageRendersEmpty: no sessions — the page renders the
// new-session state (card m9-7f): the "no session yet" label with an
// empty data-session, the empty-list note, and no task chips.
func TestChatPageRendersEmpty(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/ui/chat", nil)
	req.RemoteAddr = loopAddr
	rec := httptest.NewRecorder()
	testShell(&chatClient{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="chat-session" data-session=""`,
		"no session yet",
		`id="chat-empty"`,
		`href="/ui/chat"`, // the nav's Chat link (layout.html)
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body is missing %q", want)
		}
	}
	if strings.Contains(body, `href="/ui/task/`) {
		t.Error("body carries a task chip with no session")
	}
}

// TestChatPageRendersSession: a session restores with its messages
// (owner and model distinct, every stamp a <time datetime>), its task
// chips linked to the task pages, and the session id in the label.
func TestChatPageRendersSession(t *testing.T) {
	c := &chatClient{sessions: []ChatSession{{
		ID:   "chat-9f3a12",
		Slot: 0,
		Last: []ChatMessage{
			{Role: "user", Content: "Split M9.7 into cards", At: "2026-12-09T10:24:03-08:00"},
			{Role: "assistant", Content: "I split it into <three> cards", At: "2026-12-09T10:24:41-08:00"},
		},
		Tasks: []ChatTask{
			{ID: "t-1", Title: "build the page"},
			{ID: "t-2", Title: "wire the events"},
		},
	}}}
	req := httptest.NewRequest(http.MethodGet, "/ui/chat", nil)
	req.RemoteAddr = loopAddr
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-session="chat-9f3a12"`,
		"Split M9.7 into cards",
		`you &middot; <time datetime="2026-12-09T10:24:03-08:00">`,
		`model &middot; <time datetime="2026-12-09T10:24:41-08:00">`,
		`href="/ui/task/t-1"`,
		`href="/ui/task/t-2"`,
		"build the page",
		"wire the events",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body is missing %q", want)
		}
	}
	// the model's raw text is escaped, not parsed
	if !strings.Contains(body, "I split it into &lt;three&gt; cards") {
		t.Error("the model message is not escaped")
	}
}

// TestChatEventsProxyStreams: GET /ui/chat/events?session= forwards the
// Client's SSE body to the loopback client unchanged (card m9-7f), and
// a request without a session is a 400.
func TestChatEventsProxyStreams(t *testing.T) {
	const sse = "event: chat\ndata: {\"content\":\"hi\",\"done\":false}\n\nevent: chat_done\ndata: {\"session\":\"chat-1\"}\n\n"
	c := &chatClient{events: io.NopCloser(strings.NewReader(sse))}
	req := httptest.NewRequest(http.MethodGet, "/ui/chat/events?session=chat-1", nil)
	req.RemoteAddr = loopAddr
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
	if rec.Body.String() != sse {
		t.Errorf("body = %q, want the SSE body forwarded unchanged", rec.Body.String())
	}
	if c.eventsID != "chat-1" {
		t.Errorf("ChatEvents session = %q, want chat-1", c.eventsID)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/ui/chat/events", nil)
	req2.RemoteAddr = loopAddr
	rec2 := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadRequest {
		t.Errorf("no session: status = %d, want 400", rec2.Code)
	}
}

// TestNonLoopback403: the chat routes reject a forwarded request with
// 403 and a non-loopback peer without a session cookie with the
// 302-to-login of the rest of /ui/ (card m9-7f — the sessionGuard
// applies as everywhere).
func TestNonLoopback403(t *testing.T) {
	c := &chatClient{}
	for _, target := range []string{"/ui/chat", "/ui/chat/events?session=chat-1"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.RemoteAddr = loopAddr
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		rec := httptest.NewRecorder()
		testShell(c).ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("GET %s with X-Forwarded-For: status = %d, want 403", target, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/ui/chat/send",
		strings.NewReader("session=&message=hi"))
	req.RemoteAddr = "111.1.2.27:44444"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/ui/login" {
		t.Errorf("POST /ui/chat/send from the LAN without a cookie: status = %d, Location = %q, want 302 to /ui/login",
			rec.Code, rec.Header().Get("Location"))
	}
	if len(c.sent) != 0 {
		t.Error("ChatSend ran for a request the guard refused")
	}
}

// TestChatSendAction: POST /ui/chat/send is the thin handler — it
// forwards the form's session and message to ChatSend and answers the
// session id as JSON; a missing message is a 400 and a failed send a
// 502, each as {"error": ...}.
func TestChatSendAction(t *testing.T) {
	c := &chatClient{}
	form := url.Values{"session": {}, "message": {"hi"}}
	req := httptest.NewRequest(http.MethodPost, "/ui/chat/send",
		strings.NewReader(form.Encode()))
	req.RemoteAddr = loopAddr
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body := strings.TrimSpace(rec.Body.String()); body != `{"session":"chat-new1"}` {
		t.Errorf("body = %q, want the new session id as JSON", body)
	}
	if len(c.sendSess) != 1 || c.sendSess[0] != "" || len(c.sent) != 1 || c.sent[0] != "hi" {
		t.Errorf("ChatSend called with session %q message %q, want (\"\", \"hi\")",
			c.sendSess, c.sent)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/ui/chat/send",
		strings.NewReader(url.Values{"message": {}}.Encode()))
	req2.RemoteAddr = loopAddr
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec2 := httptest.NewRecorder()
	testShell(c).ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusBadRequest {
		t.Errorf("empty message: status = %d, want 400", rec2.Code)
	}

	c2 := &chatClient{sendErr: errors.New("chat is busy")}
	req3 := httptest.NewRequest(http.MethodPost, "/ui/chat/send",
		strings.NewReader(url.Values{"session": {"chat-1"}, "message": {"hi"}}.Encode()))
	req3.RemoteAddr = loopAddr
	req3.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec3 := httptest.NewRecorder()
	testShell(c2).ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusBadGateway {
		t.Errorf("failed send: status = %d, want 502", rec3.Code)
	}
	if !strings.Contains(rec3.Body.String(), "chat is busy") {
		t.Errorf("body = %q, want the API's error", rec3.Body.String())
	}
}

// TestClientChatMethods: the httpClient's three chat methods (card
// m9-7f): ChatSessions decodes GET /v1/chat, ChatSend posts
// {session, message} to /v1/chat with the bearer token and returns the
// session id the answer carries, ChatEvents streams
// /v1/chat/{session}/events.
func TestClientChatMethods(t *testing.T) {
	const sessionsBody = `[{"id":"chat-1","slot":2,"created":"2026-12-09T10:00:00Z","messages":3,
		"last":[{"role":"user","content":"hi","at":"2026-12-09T10:24:03Z"}],
		"tasks":[{"id":"t-1","title":"the page"}]}]`
	var sawSendBody, sawAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/v1/chat":
			if r.Method == http.MethodGet {
				io.WriteString(w, sessionsBody)
				return
			}
			body, _ := io.ReadAll(r.Body)
			sawSendBody = string(body)
			io.WriteString(w, `{"session":"chat-9","slot":2}`)
		case "/v1/chat/chat-1/events":
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "event: chat_done\ndata: {}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	c := NewHTTPClient(ts.URL, "tok", nil)
	ss, err := c.ChatSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 || ss[0].ID != "chat-1" || ss[0].Slot != 2 || ss[0].Messages != 3 {
		t.Fatalf("sessions = %+v", ss)
	}
	if len(ss[0].Last) != 1 || ss[0].Last[0].Role != "user" || ss[0].Last[0].Content != "hi" {
		t.Errorf("last = %+v", ss[0].Last)
	}
	if len(ss[0].Tasks) != 1 || ss[0].Tasks[0].ID != "t-1" || ss[0].Tasks[0].Title != "the page" {
		t.Errorf("tasks = %+v", ss[0].Tasks)
	}

	id, err := c.ChatSend(context.Background(), "", "split the plan")
	if err != nil {
		t.Fatal(err)
	}
	if id != "chat-9" {
		t.Errorf("session id = %q, want chat-9", id)
	}
	if sawSendBody != `{"session":"","message":"split the plan"}` {
		t.Errorf("POST body = %q", sawSendBody)
	}
	if sawAuth != "Bearer tok" {
		t.Errorf("Authorization = %q, want the bearer token", sawAuth)
	}

	body, err := c.ChatEvents(context.Background(), "chat-1")
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	sse, _ := io.ReadAll(body)
	if !strings.Contains(string(sse), "chat_done") {
		t.Errorf("stream = %q, want the SSE body", sse)
	}
}