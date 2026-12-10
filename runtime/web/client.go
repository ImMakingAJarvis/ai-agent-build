// client.go is the loopd API client the web shell pages read through
// (card ELR-126, M4.8c): the bearer token is added server side, so the
// browser never holds it. The Overview and Waiting types mirror the JSON
// of the read endpoints (card ELR-125, M4.8b); Events returns the
// /v1/events body as a stream (M4.1d).
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Slot is one warm engine slot of /v1/overview: the slot id and the job
// it serves ("" when the slot is idle).
type Slot struct {
	Slot int    `json:"slot"`
	Job  string `json:"job"`
}

// NextJob is one next-ready loop job of /v1/overview.
type NextJob struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Priority int    `json:"priority"`
}

// Model is one model the engine serves: the model name and the engine
// slot it is loaded in.
type Model struct {
	Name string `json:"name"`
	Slot int    `json:"slot"`
}

// Alert is one current problem /v1/overview reports: the display weight,
// the one line and the condition's start (RFC3339, empty when it has no
// known start).
type Alert struct {
	Level string `json:"level"`
	Text  string `json:"text"`
	Since string `json:"since"`
}

// Overview mirrors the JSON of GET /v1/overview (card ELR-125, M4.8b).
type Overview struct {
	Slots   []Slot      `json:"slots"`
	Waiting map[string]int `json:"waiting"`
	Next    []NextJob   `json:"next"`
	Models  []Model     `json:"models"`
	Alerts  []Alert     `json:"alerts"`
}

// Snapshot is the context snapshot a waiting job saved: the snapshot
// file, its size and which compression tier it is.
type Snapshot struct {
	File   string `json:"file"`
	Tokens int    `json:"tokens"`
	Bytes  int    `json:"bytes"`
	Tier   string `json:"tier"`
}

// WaitTask is one task row of /v1/waiting: the job, when it began waiting
// and for how many whole seconds, and its snapshot — nil when the job
// saved none.
type WaitTask struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	WaitingSince string    `json:"waiting_since"`
	Seconds      int       `json:"seconds"`
	Snapshot     *Snapshot `json:"snapshot"`
}

// WaitGroup is one group of /v1/waiting: a wait reason and its tasks
// (empty when none wait for it).
type WaitGroup struct {
	Reason string     `json:"reason"`
	Tasks  []WaitTask `json:"tasks"`
}

// Waiting mirrors the JSON of GET /v1/waiting (card ELR-125, M4.8b): one
// group per wait reason, in the fixed order, empty groups included.
type Waiting struct {
	Groups []WaitGroup `json:"groups"`
}

// QueueItem is one ready task of the GET /v1/queue answer (card m5-6g):
// where it stands in the order and why, plus the job's title from the
// store (empty when the job is gone).
type QueueItem struct {
	ID        string  `json:"id"`
	Title     string  `json:"title"`
	Class     string  `json:"class"`
	Reason    string  `json:"reason"`
	Position  int     `json:"position"`
	Base      int     `json:"base"`
	Pin       int     `json:"pin"`
	Effective float64 `json:"effective"`
	Starts    bool    `json:"starts"`
}

// BacklogItem is one parked job of the GET /v1/queue answer (card
// m5-6h): the job that is out of the ready order, why it is (Kind:
// "held", "blocked", "nightly" or "parked") and Since (always empty:
// the store has no parked-at time).
type BacklogItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Class  string `json:"class"`
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	Since  string `json:"since"`
}

// Queue mirrors the JSON of GET /v1/queue (cards m5-6g/m5-6h): the ready
// order and the backlog.
type Queue struct {
	Queue   []QueueItem   `json:"queue"`
	Backlog []BacklogItem `json:"backlog"`
}

// ConnNode is one node of the topology graph (card m9-6e); the fields
// mirror the JSON of GET /v1/connections (card m9-6d): Type is "loopd",
// "engine", "workspace", "store" or "plugin", Name the display name,
// Detail the one line under it, and Since (RFC3339) / LastEvent the
// node's up-since and last event — the broker SubInfo identity a plugin
// node carries. Both may be empty.
type ConnNode struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Name      string `json:"name"`
	Detail    string `json:"detail"`
	Since     string `json:"since"`
	LastEvent string `json:"last_event"`
}

// Edge is one link of the topology graph, from node ID to node ID.
type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Conns mirrors the JSON of GET /v1/connections (card m9-6d): the
// graph's nodes and edges.
type Conns struct {
	Nodes []ConnNode `json:"nodes"`
	Edges []Edge     `json:"edges"`
}

// HistoryJob is one finished job of GET /v1/history (card m9-6g),
// mirroring the JSON of the api.HistoryJob record (card m9-6c): the id
// and title, the state ("done" or "failed"), the driver that ran it, the
// pull request it landed (empty when it has none) and the started and
// finished stamps (RFC3339).
type HistoryJob struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Driver   string `json:"driver"`
	PRURL    string `json:"pr_url"`
	Started  string `json:"started"`
	Finished string `json:"finished"`
}

// History mirrors the JSON of GET /v1/history (card m9-6c): the finished
// jobs, most recent first. Jobs is always an array, never null.
type History struct {
	Jobs []HistoryJob `json:"jobs"`
}

// ConfigDoc mirrors the JSON of GET /v1/config (card m9-6i): the
// config file's yaml, whether it parses and validates (Valid), and the
// first error when it does not (Err, empty when Valid).
type ConfigDoc struct {
	Yaml  string `json:"yaml"`
	Valid bool   `json:"valid"`
	Err   string `json:"error"`
}

// ErrNotFound marks the answer of a read for an id the API does not
// know (card m9-6f): GET /v1/tasks/{id} and friends answer 404, and the
// Task page renders its not-found state for it instead of an error
// banner. Callers test it with errors.Is.
var ErrNotFound = errors.New("not found")

// TaskJob is the job record of GET /v1/tasks/{id} (card m9-6f): the
// fields the Task page's header renders — id, title, state (Status),
// class, priority, driver, the driver that last ran it, the warm slot
// (nil when the job is not slotted) and the created stamp (RFC3339).
type TaskJob struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Class     string `json:"class"`
	Priority  int    `json:"priority"`
	Driver    string `json:"driver"`
	RanWith   string `json:"ran_with"`
	CreatedAt string `json:"created_at"`
	WarmSlot  *int   `json:"warm_slot"`
}

// TaskOp is one operation of the task (card m9-6f): the op's id, the
// tool it runs, its state and when it started (RFC3339, empty when it
// has not started). The API's op record carries no class and no finish
// time, so the page's ops table renders these fields.
type TaskOp struct {
	ID        string `json:"id"`
	Tool      string `json:"tool"`
	Status    string `json:"status"`
	StartedAt string `json:"started_at"`
}

// Task mirrors the JSON of GET /v1/tasks/{id} (card m9-6f): the job's
// spec and state plus its ops.
type Task struct {
	Job TaskJob  `json:"job"`
	Ops []TaskOp `json:"ops"`
}

// Message is one line of the conversation log (card m9-6f): the seq,
// the role, the content and when it was written (RFC3339). Content is
// raw JSON — a quoted string for user and system messages, an object
// for assistant ones (the reply plus its tool calls) — the page renders
// what it can of each shape.
type Message struct {
	Seq     int             `json:"seq"`
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	At      string          `json:"at"`
}

// Approval is one approval of the task (card m9-6f): the id, the op it
// covers, the request (raw JSON), the state and the hash that binds the
// decision to the exact call. The Task page's panel lists the pending
// ones and posts the hash back with the decision.
type Approval struct {
	ID      string          `json:"id"`
	OpID    string          `json:"op_id"`
	Request json.RawMessage `json:"request"`
	Status  string          `json:"status"`
	Hash    string          `json:"hash"`
}

// ChatMessage is one message of a chat session (card m9-7f): the role
// ("user" or "assistant"), the text and when it was written (RFC3339).
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	At      string `json:"at"`
}

// ChatTask is one task a chat session created through submit_task
// (card m9-7c's TaskRef): the new task's id and title, so the Chat
// page's strip links each one to its task page.
type ChatTask struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// ChatSession is one entry of GET /v1/chat (card m9-7f, the chat API of
// card m9-7d): the session id, the engine slot its lease holds, when it
// was created, how many messages its history holds, the last messages
// (the API sends the last ten) and the tasks it created.
type ChatSession struct {
	ID       string        `json:"id"`
	Slot     int           `json:"slot"`
	Created  string        `json:"created"`
	Messages int           `json:"messages"`
	Last     []ChatMessage `json:"last"`
	Tasks    []ChatTask    `json:"tasks"`
}

// httpClient is the Client backed by loopd's HTTP API.
type httpClient struct {
	base   string
	token  string
	http   *http.Client
}

// NewHTTPClient builds a Client for loopd's API at baseURL with the
// bearer token (card ELR-126, M4.8c). A nil hc uses http.DefaultClient.
func NewHTTPClient(baseURL, token string, hc *http.Client) Client {
	if hc == nil {
		hc = http.DefaultClient
	}
	return &httpClient{base: baseURL, token: token, http: hc}
}

func (c *httpClient) Overview(ctx context.Context) (Overview, error) {
	var ov Overview
	err := c.get(ctx, "/v1/overview", &ov)
	return ov, err
}

func (c *httpClient) Waiting(ctx context.Context) (Waiting, error) {
	var wt Waiting
	err := c.get(ctx, "/v1/waiting", &wt)
	return wt, err
}

func (c *httpClient) Queue(ctx context.Context) (Queue, error) {
	var q Queue
	err := c.get(ctx, "/v1/queue", &q)
	return q, err
}

// Connections reads the topology feed GET /v1/connections (card m9-6d):
// the nodes and edges the Connections and Plugins pages render (m9-6e).
func (c *httpClient) Connections(ctx context.Context) (Conns, error) {
	var cc Conns
	err := c.get(ctx, "/v1/connections", &cc)
	return cc, err
}

// History reads GET /v1/history?limit= (card m9-6g): the finished jobs
// (done and failed), most recent first, at most limit of them.
func (c *httpClient) History(ctx context.Context, limit int) (History, error) {
	var h History
	err := c.get(ctx, fmt.Sprintf("/v1/history?limit=%d", limit), &h)
	return h, err
}

// ConfigDoc reads GET /v1/config (card m9-6i, the Config page's read):
// the config file's yaml with its parse-and-validate verdict. A file
// that fails to parse or validate still answers 200 — Valid is false
// and Err carries the error, so the editor shows what is wrong.
func (c *httpClient) ConfigDoc(ctx context.Context) (ConfigDoc, error) {
	var cd ConfigDoc
	err := c.get(ctx, "/v1/config", &cd)
	return cd, err
}

// SaveConfig posts the whole config file to POST /v1/config (card
// m9-6i): the API parses and validates the text before it replaces the
// file, and a non-2xx answer (a parse or validation failure) returns
// the API's error the page shows as ?error=. A saved change applies on
// restart — the running daemon keeps the config it loaded.
func (c *httpClient) SaveConfig(ctx context.Context, yaml string) error {
	return c.post(ctx, http.MethodPost, "/v1/config", struct {
		YAML string `json:"yaml"`
	}{YAML: yaml})
}

// SecretInfo is one row of the secrets list (card m9-6l): the name, the
// value's size in bytes and the time it was last written. There is no
// value — the Secrets page is write-only by design.
type SecretInfo struct {
	Name    string `json:"name"`
	Bytes   int    `json:"bytes"`
	Updated string `json:"updated"`
}

// secretsListAnswer is the GET /v1/secrets envelope:
// {"secrets": [{name, bytes, updated}, ...]}.
type secretsListAnswer struct {
	Secrets []SecretInfo `json:"secrets"`
}

// SecretsList reads GET /v1/secrets (card m9-6l): the stored secret
// names with sizes and update times, sorted by name — never any value.
func (c *httpClient) SecretsList(ctx context.Context) ([]SecretInfo, error) {
	var ans secretsListAnswer
	if err := c.get(ctx, "/v1/secrets", &ans); err != nil {
		return nil, err
	}
	return ans.Secrets, nil
}

// SecretsAdd posts one secret to POST /v1/secrets (card m9-6l): the
// value travels once and is never returned — the API answers {"ok":
// true}. A rejected name or value comes back as the API's error.
func (c *httpClient) SecretsAdd(ctx context.Context, name, value string) error {
	return c.post(ctx, http.MethodPost, "/v1/secrets", struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}{Name: name, Value: value})
}

// SecretsRemove deletes one secret (DELETE /v1/secrets/{name}, card
// m9-6l). An unknown name is an error carrying the API's 404 text.
func (c *httpClient) SecretsRemove(ctx context.Context, name string) error {
	return c.post(ctx, http.MethodDelete, "/v1/secrets/"+url.PathEscape(name), nil)
}

// Task reads GET /v1/tasks/{id} (card m9-6f): the job's spec and state
// plus its ops — what the Task page's header and ops table render. An
// id the API does not know answers ErrNotFound.
func (c *httpClient) Task(ctx context.Context, id string) (Task, error) {
	var t Task
	err := c.get(ctx, "/v1/tasks/"+id, &t)
	return t, err
}

// TaskMessages reads GET /v1/tasks/{id}/messages (card m9-6f): the
// conversation log, oldest first.
func (c *httpClient) TaskMessages(ctx context.Context, id string) ([]Message, error) {
	var ms []Message
	err := c.get(ctx, "/v1/tasks/"+id+"/messages", &ms)
	return ms, err
}

// TaskApprovals reads GET /v1/tasks/{id}/approvals (card m9-6f): the
// task's approvals — the Task page's panel lists the pending ones.
func (c *httpClient) TaskApprovals(ctx context.Context, id string) ([]Approval, error) {
	var as []Approval
	err := c.get(ctx, "/v1/tasks/"+id+"/approvals", &as)
	return as, err
}

// Decide records the owner's decision on one of the task's approvals
// (card m9-6f): POST /v1/tasks/{id}/approvals with the approval's id,
// its hash and "approve" or "deny" — what the API's approvals handler
// expects. A hash that no longer matches the pending call answers an
// error the page shows as ?error=.
func (c *httpClient) Decide(ctx context.Context, id, approvalID, decision, hash string) error {
	return c.post(ctx, http.MethodPost, "/v1/tasks/"+id+"/approvals", struct {
		ApprovalID string `json:"approval_id"`
		Hash       string `json:"hash"`
		Decision   string `json:"decision"`
	}{ApprovalID: approvalID, Hash: hash, Decision: decision})
}

// Order pins the owner's drag: POST /v1/queue/order with the full
// top-to-bottom ids (card m5-6i); nil ids is DELETE /v1/queue/order,
// which clears every pin.
func (c *httpClient) Order(ctx context.Context, ids []string) error {
	if ids == nil {
		return c.post(ctx, http.MethodDelete, "/v1/queue/order", nil)
	}
	return c.post(ctx, http.MethodPost, "/v1/queue/order", struct {
		IDs []string `json:"ids"`
	}{IDs: ids})
}

func (c *httpClient) Hold(ctx context.Context, id, reason string) error {
	return c.post(ctx, http.MethodPost, "/v1/tasks/"+id+"/hold", struct {
		Reason string `json:"reason"`
	}{Reason: reason})
}

func (c *httpClient) Release(ctx context.Context, id string) error {
	return c.post(ctx, http.MethodPost, "/v1/tasks/"+id+"/release", nil)
}

func (c *httpClient) SetClass(ctx context.Context, id, class string) error {
	return c.post(ctx, http.MethodPost, "/v1/tasks/"+id+"/priority", struct {
		Class string `json:"class"`
	}{Class: class})
}

// Events opens the /v1/events stream (card ELR-126, M4.8c) and returns
// its body — the proxy streams it to the browser unchanged. The caller
// closes the body; cancelling the context ends the upstream request.
func (c *httpClient) Events(ctx context.Context) (io.ReadCloser, error) {
	return c.stream(ctx, "/v1/events")
}

// ChatSessions reads GET /v1/chat (card m9-7f): the live chat sessions
// with their last messages and created tasks — what the Chat page
// renders and restores on load.
func (c *httpClient) ChatSessions(ctx context.Context) ([]ChatSession, error) {
	var ss []ChatSession
	err := c.get(ctx, "/v1/chat", &ss)
	return ss, err
}

// ChatSend posts one message to POST /v1/chat (card m9-7f, the chat API
// of card m9-7d) and returns the session id: an empty session starts a
// new one and the answer carries its id. The turn runs server side —
// the answer comes at once and the reply and created tasks stream on
// ChatEvents. The message never carries a token; the bearer stays here.
func (c *httpClient) ChatSend(ctx context.Context, session, message string) (string, error) {
	body, err := json.Marshal(struct {
		Session string `json:"session"`
		Message string `json:"message"`
	}{Session: session, Message: message})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/chat", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		msg := strings.TrimSpace(string(raw))
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			msg = e.Error
		}
		return "", fmt.Errorf("POST /v1/chat: %s", msg)
	}
	var ans struct {
		Session string `json:"session"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ans); err != nil {
		return "", err
	}
	return ans.Session, nil
}

// ChatEvents opens one chat session's event stream, GET
// /v1/chat/{session}/events (card m9-7f): the reply chunks, each
// task_created and the final chat_done of the session. The caller
// closes the body; cancelling the context ends the upstream request.
func (c *httpClient) ChatEvents(ctx context.Context, session string) (io.ReadCloser, error) {
	return c.stream(ctx, "/v1/chat/"+url.PathEscape(session)+"/events")
}

// stream opens one GET of loopd that answers a stream and returns its
// body unchanged (the Events and ChatEvents streams). The caller closes
// the body; a non-200 answer is an error carrying the status and the
// body's first bytes.
func (c *httpClient) stream(ctx context.Context, path string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s: %s", path, resp.Status, body)
	}
	return resp.Body, nil
}

// get does one GET of the loopd API with the bearer token and decodes
// the JSON body into out.
func (c *httpClient) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound {
			return fmt.Errorf("GET %s: %w", path, ErrNotFound)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("GET %s: %s: %s", path, resp.Status, body)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// post does one write to the loopd API with the bearer token (card
// m5-6l): body is JSON-encoded and sent when non-nil (a nil body is a
// bare request, as DELETE /v1/queue/order). A non-2xx answer returns
// an error whose text is the API's {"error"} message (the raw body
// when the answer has no error field).
func (c *httpClient) post(ctx context.Context, method, path string, body any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		msg := strings.TrimSpace(string(raw))
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			msg = e.Error
		}
		return fmt.Errorf("%s %s: %s", method, path, msg)
	}
	return nil
}
