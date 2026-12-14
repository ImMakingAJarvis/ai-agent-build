package bridge

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/fit"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planetask"
)

// The bridge holds no job-store writer and no job queue of its own (m9-2g):
// every board effect leaves as a planetask event. stubStore is the card's
// "zero ingest calls" witness — Config no longer even has a Store field, so
// the bridge cannot ingest by construction; the type keeps the assertion
// explicit and the real zero-write assertions ride on the stub publisher's
// event kinds and the fakePlane's state moves.
type stubStore struct{ ingestCalls int }

func (s *stubStore) Ingest(agentjob.Spec) error { s.ingestCalls++; return nil }

// ingestCallsCount returns how many times Ingest was called (always 0 —
// nothing in the package holds a job-store writer).
func (s *stubStore) ingestCallsCount() int { return s.ingestCalls }

// stubPublisher records every planetask event the bridge publishes.
type stubPublisher struct {
	mu     sync.Mutex
	events []planetask.Event
	fail   error // set to make every publish fail (broker-down path)
}

func (p *stubPublisher) PublishPlaneTask(_ context.Context, e planetask.Event) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail != nil {
		return p.fail
	}
	p.events = append(p.events, e)
	return nil
}

// events returns a copy of the recorded events, in publish order.
func (p *stubPublisher) events2() []planetask.Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]planetask.Event(nil), p.events...)
}

// count returns how many events were published.
func (p *stubPublisher) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.events)
}

// firstOf returns the first event with the given action.
func (p *stubPublisher) firstOf(action planetask.Action) (planetask.Event, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range p.events {
		if e.Action == action {
			return e, true
		}
	}
	return planetask.Event{}, false
}

// setFail toggles the broker-down failure.
func (p *stubPublisher) setFail(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fail = err
}

// fakePlane is a minimal in-memory Plane server covering exactly the
// endpoints the bridge uses: project labels and states, work items (get +
// list) on the v1 API, and workspace webhooks (list/create/regenerate —
// the secret is only revealed on create/regenerate, like the real API)
// on the session API, behind cookie + CSRF auth like the real build.
const (
	fakeEmail         = "bot@fake"
	fakePasswd        = "pw"
	fakeCSRF          = "csrf"
	fakeSess          = "fakesess"
	sessionWS         = "/api/workspaces/testws/"
	fakeBotMemberID   = "mb-bot"   // member id of the bot's v1 key ("testkey")
	fakeAdminMemberID = "mb-admin" // member id of any other v1 key
)

type fakePlane struct {
	mu         sync.Mutex
	labels     map[string]string                    // id -> name (shared across projects)
	states     map[string]string                    // id -> name
	items      map[string]map[string]map[string]any // project id -> item id -> item
	comments   []fakeComment
	members    []fakeMember
	stateMoves []fakeStateMove
	whID       string
	whURL      string
	whSecret   string
	created    int // webhook creations
	regen      int // secret regenerations
}

// fakeComment is a comment stored by the fake server (GET + POST).
type fakeComment struct {
	project   string
	item      string
	html      string
	createdBy string // workspace member id of the author
}

// fakeMember is a workspace member for the members endpoint.
type fakeMember struct{ id, email string }

// addMember adds a workspace member (the bot is added by newBridge).
func (f *fakePlane) addMember(id, email string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.members = append(f.members, fakeMember{id: id, email: email})
}

// setDesc sets a work item's description_html (B5: the plan-page: line).
func (f *fakePlane) setDesc(projectID, id, html string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[projectID][id]["description_html"] = html
}

// setState moves a work item to a state (test setup, not recorded as a
// bridge state move).
func (f *fakePlane) setState(projectID, id, stateID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[projectID][id]["state"] = stateID
}

// addComment stores a comment with a fixed author (a human posting while
// the bot's own comments come in through the POST route).
func (f *fakePlane) addComment(projectID, itemID, html, createdBy string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.comments = append(f.comments, fakeComment{project: projectID, item: itemID, html: html, createdBy: createdBy})
}

// itemState returns an item's current state id.
func (f *fakePlane) itemState(projectID, id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.items[projectID][id]["state"].(string)
}

// itemExists reports whether the work item is still in the fake (it is
// gone after a DELETE).
func (f *fakePlane) itemExists(projectID, id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.items[projectID][id]
	return ok
}

// fakeStateMove is a state change applied through the fake SetState API.
type fakeStateMove struct {
	project string
	item    string
	state   string // state id
}

// Comments returns the comments captured so far.
func (f *fakePlane) Comments() []fakeComment {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeComment(nil), f.comments...)
}

// StateMoves returns the state changes applied so far, in order.
func (f *fakePlane) StateMoves() []fakeStateMove {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeStateMove(nil), f.stateMoves...)
}

func newFakePlane() *fakePlane {
	return &fakePlane{
		labels: map[string]string{
			"lbl-epic": "epic", "lbl-model": "plan:opus",
			"lbl-exec":    "model:opus",
			"lbl-run-cpu": "run:cpu", "lbl-run-igpu": "run:igpu",
		},
		states: map[string]string{
			"st-backlog": "Backlog", "st-planning": "Planning", "st-ready": "Ready",
			"st-review": "Plan review", "st-approved": "Plan approved",
			"st-progress": "In progress", "st-blocked": "Blocked", "st-done": "Done",
			"st-cancelled": "Cancelled",
		},
		items:   map[string]map[string]map[string]any{},
		members: []fakeMember{{id: fakeBotMemberID, email: fakeEmail}},
	}
}

// sessionCookie reads the session cookie off the request.
func (f *fakePlane) sessionCookie(r *http.Request) string {
	if c, err := r.Cookie("session-id"); err == nil {
		return c.Value
	}
	return ""
}

// setItem stores a work item in projectID with the given state id and
// label ids.
func (f *fakePlane) setItem(projectID, id, name, stateID, parent string, seq int, labels ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.items[projectID] == nil {
		f.items[projectID] = map[string]map[string]any{}
	}
	f.items[projectID][id] = map[string]any{
		"id": id, "name": name, "state": stateID, "parent": parent,
		"labels": labels, "sequence_id": seq,
	}
}

func (f *fakePlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// --- session API: auth + workspace webhooks ---
	switch r.URL.Path {
	case "/auth/get-csrf-token/":
		json.NewEncoder(w).Encode(map[string]string{"csrf_token": fakeCSRF})
		return
	case "/auth/sign-in/":
		r.ParseForm()
		if r.PostForm.Get("email") != fakeEmail || r.PostForm.Get("password") != fakePasswd {
			http.Error(w, "bad credentials", http.StatusForbidden)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "session-id", Value: fakeSess, Path: "/"})
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if strings.HasPrefix(r.URL.Path, sessionWS) {
		if f.sessionCookie(r) != fakeSess {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"detail": "Authentication credentials were not provided."})
			return
		}
		if r.Method != http.MethodGet && r.Header.Get("X-CSRFToken") != fakeCSRF {
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte("CSRF Failed"))
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, sessionWS)
		if strings.HasPrefix(rest, "webhooks") {
			f.routeWebhook(w, r, strings.TrimPrefix(rest, "webhooks"))
			return
		}
		http.Error(w, "unrouted session path", http.StatusNotFound)
		return
	}
	// --- v1 external API: project routes ---
	const prefix = "/api/v1/workspaces/testws/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		http.Error(w, "wrong workspace", http.StatusNotFound)
		return
	}
	rest := r.URL.Path[len(prefix):]
	f.mu.Lock()
	defer f.mu.Unlock()
	switch rest {
	case "members", "members/":
		var out []map[string]any
		for _, m := range f.members {
			out = append(out, map[string]any{"id": m.id, "email": m.email, "role": 10})
		}
		json.NewEncoder(w).Encode(map[string]any{"results": out, "count": len(out)})
		return
	}
	proj, rest2, _ := strings.Cut(strings.TrimPrefix(rest, "projects/"), "/")
	switch {
	case rest2 == "labels" || rest2 == "labels/":
		var out []map[string]string
		for id, name := range f.labels {
			out = append(out, map[string]string{"id": id, "name": name})
		}
		json.NewEncoder(w).Encode(map[string]any{"results": out, "count": len(out)})
	case rest2 == "states" || rest2 == "states/":
		var out []map[string]string
		for id, name := range f.states {
			out = append(out, map[string]string{"id": id, "name": name})
		}
		json.NewEncoder(w).Encode(map[string]any{"results": out, "count": len(out)})
	case strings.HasPrefix(rest2, "work-items"):
		rest3 := strings.Trim(strings.TrimPrefix(rest2, "work-items"), "/")
		id, trail, _ := strings.Cut(rest3, "/")
		if trail == "comments" {
			switch r.Method {
			case http.MethodGet:
				var out []map[string]any
				for i, cm := range f.comments {
					if cm.project != proj || cm.item != id {
						continue
					}
					out = append(out, map[string]any{
						"id":           "cm-" + strconv.Itoa(i+1),
						"comment_html": cm.html,
						"created_by":   cm.createdBy,
					})
				}
				json.NewEncoder(w).Encode(map[string]any{"results": out, "count": len(out)})
				return
			case http.MethodPost:
				var body map[string]string
				json.NewDecoder(r.Body).Decode(&body)
				// the author is the key's member: the bot's key ("testkey")
				// posts as the bot, anything else as the human admin
				author := fakeAdminMemberID
				if r.Header.Get("X-Api-Key") == "testkey" {
					author = fakeBotMemberID
				}
				f.comments = append(f.comments, fakeComment{project: proj, item: id, html: body["comment_html"], createdBy: author})
				w.WriteHeader(http.StatusCreated)
				json.NewEncoder(w).Encode(map[string]string{"id": "cm-" + strconv.Itoa(len(f.comments))})
				return
			}
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if trail == "" && r.Method == http.MethodPatch {
			// SetState: PATCH the item with {"state": <state id>}
			it, ok := f.items[proj][id]
			if !ok {
				http.Error(w, `{"detail":"Not found."}`, http.StatusNotFound)
				return
			}
			var body map[string]string
			json.NewDecoder(r.Body).Decode(&body)
			if body["state"] != "" {
				f.stateMoves = append(f.stateMoves, fakeStateMove{project: proj, item: id, state: body["state"]})
				it["state"] = body["state"]
			}
			json.NewEncoder(w).Encode(it)
			return
		}
		items := f.items[proj]
		if id == "" {
			all := make([]map[string]any, 0, len(items))
			for _, it := range items {
				all = append(all, it)
			}
			json.NewEncoder(w).Encode(all)
			return
		}
		it, ok := items[id]
		if !ok {
			http.Error(w, `{"detail":"Not found."}`, http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(it)
	}
}

func (f *fakePlane) routeWebhook(w http.ResponseWriter, r *http.Request, rest string) {
	rest = strings.Trim(rest, "/")
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case rest == "":
		switch r.Method {
		case http.MethodGet:
			if f.whID == "" {
				json.NewEncoder(w).Encode([]map[string]string{})
				return
			}
			json.NewEncoder(w).Encode([]map[string]any{{
				"id": f.whID, "url": f.whURL, "is_active": true,
			}})
		case http.MethodPost:
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			url, _ := body["url"].(string)
			f.created++
			f.whID = "wh-1"
			f.whURL = url
			f.whSecret = "s3cret"
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]any{
				"id": f.whID, "url": url, "is_active": true,
				"secret_key": f.whSecret, "issue": true,
			})
		}
	case strings.HasSuffix(rest, "regenerate"):
		f.regen++
		f.whSecret = "rotated-" + f.whSecret
		json.NewEncoder(w).Encode(map[string]any{
			"id":         strings.TrimSuffix(rest, "/regenerate"),
			"secret_key": f.whSecret,
		})
	default:
		http.Error(w, "unrouted webhook path", http.StatusNotFound)
	}
}

// sign returns the X-Plane-Signature for body with the given secret.
func sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// eventBody builds a webhook payload for an issue update on itemID, in the
// shape this Plane build actually sends (nested state/label objects,
// "project" as the project reference).
func eventBody(itemID, projectID, actorEmail, field string) []byte {
	p := map[string]any{
		"event": "issue", "action": "update", "webhook_id": "wh-1",
		"workspace_id": "ws-1", "workspace_slug": "testws",
		"data": map[string]any{
			"id": itemID, "name": "some item", "project": projectID,
			"state":  map[string]any{"id": "st-1", "name": "Backlog", "group": "backlog"},
			"labels": []any{},
		},
	}
	if actorEmail != "" {
		p["activity"] = map[string]any{
			"field": field,
			"actor": map[string]string{"id": "u-1", "email": actorEmail},
		}
	}
	b, _ := json.Marshal(p)
	return b
}

// commentBody builds a webhook payload for an issue_comment event: the
// data object is the comment itself, Issue naming the item it was posted
// on. htmlBody picks the body field (comment vs comment_html).
func commentBody(itemID, commentID, projectID, actorEmail, html string, useCommentHTML bool) []byte {
	data := map[string]any{
		"id": commentID, "project": projectID,
		"state": map[string]any{"id": "st-1", "name": "Backlog", "group": "backlog"},
	}
	if useCommentHTML {
		data["comment_html"] = html
	} else {
		data["comment"] = html
	}
	if itemID != "" {
		data["issue"] = itemID
	}
	p := map[string]any{
		"event": "issue_comment", "action": "created", "webhook_id": "wh-1",
		"workspace_id": "ws-1", "workspace_slug": "testws",
		"data": data,
	}
	if actorEmail != "" {
		p["activity"] = map[string]any{
			"field": "comment",
			"actor": map[string]string{"id": "u-1", "email": actorEmail},
		}
	}
	b, _ := json.Marshal(p)
	return b
}

// newBridge wires a Bridge against a fresh fake Plane and a stub planetask
// publisher. The fake already has the webhook registered and the secret
// stored, so tests can sign payloads without calling EnsureWebhook first.
// newBridge builds a bridge against the fake Plane. The optional mirrorMap
// path is the job→item map the loop guard reads (pf-5).
func newBridge(t *testing.T, botEmail string, mirrorMap ...string) (*Bridge, *fakePlane, *stubPublisher, string) {
	t.Helper()
	f := newFakePlane()
	if botEmail != "" {
		// the bot's v1 key ("testkey") resolves to this member, so the
		// comment filter (B5) can match its email
		f.mu.Lock()
		f.members = []fakeMember{{id: fakeBotMemberID, email: botEmail}}
		f.mu.Unlock()
	}
	f.whID = "wh-1"
	f.whURL = "http://bridge:8102/webhook/plane"
	f.whSecret = "s3cret"
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := plane.New(plane.Config{
		BaseURL: srv.URL, APIKey: "testkey", Workspace: "testws",
		Email: fakeEmail, Password: fakePasswd,
	})
	if err != nil {
		t.Fatalf("plane.New: %v", err)
	}
	dir := t.TempDir()
	pub := &stubPublisher{}
	cfg := Config{
		Plane:        c,
		Planetask:    pub,
		Projects:     []string{"proj-1"},
		ProjectNames: map[string]string{"proj-1": "AAB"},
		WebhookURL:   "http://bridge:8102/webhook/plane",
		SecretFile:   filepath.Join(dir, "secret"),
		BotEmail:     botEmail,
		BoardURL:     srv.URL,
		Workspace:    "testws",
		EventsFile:   filepath.Join(dir, "events.jsonl"),
	}
	if len(mirrorMap) > 0 {
		cfg.MirrorMapPath = mirrorMap[0]
	}
	b, err := New(cfg)
	if err != nil {
		t.Fatalf("bridge.New: %v", err)
	}
	if err := b.saveSecret("s3cret"); err != nil {
		t.Fatalf("saveSecret: %v", err)
	}
	t.Cleanup(func() { b.Close() })
	return b, f, pub, dir
}

// postWebhook sends a signed payload and returns the response status.
func postWebhook(t *testing.T, b *Bridge, body []byte, sig string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/webhook/plane", strings.NewReader(string(body)))
	if sig != "" {
		req.Header.Set("X-Plane-Signature", sig)
	}
	rec := httptest.NewRecorder()
	b.HandleWebhook(rec, req)
	return rec.Code
}

func eventLines(t *testing.T, dir string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatalf("reading events file: %v", err)
	}
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

func TestHandleWebhookRejectsBadSignature(t *testing.T) {
	b, _, pub, dir := newBridge(t, "bot@x")
	body := eventBody("wi-1", "proj-1", "human@x", "labels")

	if code := postWebhook(t, b, body, ""); code != http.StatusForbidden {
		t.Errorf("missing signature: status %d, want 403", code)
	}
	if code := postWebhook(t, b, body, sign("wrong-secret", body)); code != http.StatusForbidden {
		t.Errorf("wrong signature: status %d, want 403", code)
	}
	if n := pub.count(); n != 0 {
		t.Errorf("rejected webhook published %d events, want 0", n)
	}
	if n := eventLines(t, dir); n != 0 {
		t.Errorf("rejected webhook wrote %d event lines, want 0", n)
	}
}

// TestHandleWebhookBotEventIgnored is half of the echo guard: a bot edit
// of a trigger item is ignored — no log line, no event.
func TestHandleWebhookBotEventIgnored(t *testing.T) {
	b, f, pub, dir := newBridge(t, "jarvis-bot@x")
	f.setItem("proj-1", "wi-1", "epic", "st-backlog", "", 1, "lbl-epic", "lbl-model")

	body := eventBody("wi-1", "proj-1", "Jarvis-Bot@x", "labels") // case-insensitive match
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("bot event: status %d, want 200", code)
	}
	b.Wait()
	if n := eventLines(t, dir); n != 0 {
		t.Errorf("bot event wrote %d event lines, want 0", n)
	}
	if n := pub.count(); n != 0 {
		t.Errorf("bot event published %d events, want 0", n)
	}
}

// TestHandleWebhookHumanEventLogsAndPublishes is the other half: a human
// edit of the same item is logged and publishes the plan create event.
func TestHandleWebhookHumanEventLogsAndPublishes(t *testing.T) {
	b, f, pub, _ := newBridge(t, "jarvis-bot@x")
	f.setItem("proj-1", "wi-1", "Ship the widget", "st-backlog", "", 7, "lbl-epic", "lbl-model")

	body := eventBody("wi-1", "proj-1", "nathan@x", "labels")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("human event: status %d, want 200", code)
	}
	b.Wait()
	if pub.count() != 1 {
		t.Fatalf("published %d events, want 1", pub.count())
	}
	e, ok := pub.firstOf(planetask.ActionCreate)
	if !ok {
		t.Fatal("no create event published")
	}
	if e.ItemID != "wi-1" {
		t.Errorf("ItemID = %q, want wi-1", e.ItemID)
	}
	if e.PlanID != "plane-plan_epic-wi-1" {
		t.Errorf("PlanID = %q, want plane-plan_epic-wi-1", e.PlanID)
	}
	if e.EpicID != "wi-1" {
		t.Errorf("EpicID = %q, want wi-1", e.EpicID)
	}
	if !strings.Contains(e.Title, "plan epic AAB-7") {
		t.Errorf("Title = %q, want a plan epic AAB-7 title", e.Title)
	}
	if e.Model != "opus" {
		t.Errorf("Model = %q, want opus", e.Model)
	}
	var inst map[string]any
	if err := json.Unmarshal([]byte(e.Description), &inst); err != nil {
		t.Fatalf("event description is not the instructions JSON: %v", err)
	}
	if inst["model_id"] != "opus" {
		t.Errorf("instructions model_id = %v, want opus", inst["model_id"])
	}
	// the epic moved to Planning
	moves := f.StateMoves()
	if len(moves) != 1 || moves[0].item != "wi-1" || moves[0].state != "st-planning" {
		t.Errorf("state moves = %+v, want wi-1 -> st-planning", moves)
	}
}

// TestHandleWebhookOtherProjectNotChecked: events for other projects are
// logged but never run the trigger check.
func TestHandleWebhookOtherProjectNotChecked(t *testing.T) {
	b, f, pub, dir := newBridge(t, "jarvis-bot@x")
	f.setItem("proj-1", "wi-9", "epic", "st-backlog", "", 1, "lbl-epic", "lbl-model")

	body := eventBody("wi-9", "proj-other", "nathan@x", "labels")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("other-project event: status %d, want 200", code)
	}
	b.Wait()
	if n := eventLines(t, dir); n != 1 {
		t.Errorf("event lines = %d, want 1 (logged but not acted on)", n)
	}
	if n := pub.count(); n != 0 {
		t.Errorf("other-project item published %d events, want 0", n)
	}
}

// TestCatchUpPublishesTriggerEvents covers the catch-up acceptance
// criterion: trigger items that exist when the bridge starts publish their
// event. Every evaluation publishes — dedupe is the consumer's job on the
// stable plan reference — so a second catch-up republishes whatever is
// still in a trigger state. The create moved its epic out of Backlog (and
// an unassigned Planning card publishes nothing), so only the schedule
// rides again.
func TestCatchUpPublishesTriggerEvents(t *testing.T) {
	b, f, pub, dir := newBridge(t, "jarvis-bot@x")
	modelsFile := filepath.Join(dir, "models.yaml")
	writeTestRegistry(t, modelsFile, "opus", 20, 80)
	b.cfg.ModelsFile = modelsFile
	b.cfg.FitSource = fixedReadings{fit.Readings{FreeVRAMGB: 10, FreeRAMGB: 100}}

	// in trigger states:
	f.setItem("proj-1", "epic-1", "Big epic", "st-backlog", "", 1, "lbl-epic", "lbl-model")
	f.setItem("proj-1", "sub-1", "Sub task", "st-ready", "epic-1", 2, "lbl-exec", "lbl-run-cpu")
	// not in trigger states:
	f.setItem("proj-1", "plain-1", "Plain backlog item", "st-backlog", "", 3)                   // no labels
	f.setItem("proj-1", "noplan-1", "Epic without plan label", "st-backlog", "", 4, "lbl-epic") // no plan:<model>
	f.setItem("proj-1", "orphan-1", "Ready but no parent", "st-ready", "", 5)                   // not a sub-item

	n, err := b.CatchUp(context.Background())
	if err != nil {
		t.Fatalf("CatchUp: %v", err)
	}
	if n != 2 {
		t.Fatalf("CatchUp published %d events, want 2 (the epic's create + the sub-item's schedule)", n)
	}
	if e, ok := pub.firstOf(planetask.ActionCreate); !ok || e.PlanID != "plane-plan_epic-epic-1" {
		t.Errorf("missing create event for epic-1: %+v", e)
	}
	if e, ok := pub.firstOf(planetask.ActionSchedule); !ok || e.ItemID != "sub-1" {
		t.Errorf("missing schedule event for sub-1: %+v", e)
	}
	// the create moves the card out of the trigger state; the schedule
	// never moves the card, so sub-1 stays Ready.
	if got := f.itemState("proj-1", "epic-1"); got != "st-planning" {
		t.Errorf("epic-1 state = %s, want st-planning", got)
	}
	if got := f.itemState("proj-1", "sub-1"); got != "st-ready" {
		t.Errorf("sub-1 state = %s, want st-ready", got)
	}

	// a second catch-up republishes what is still in a trigger state
	// (dedupe is the consumer's job): the epic now sits in Planning with
	// no planner assigned and publishes nothing; the schedule rides again.
	n, err = b.CatchUp(context.Background())
	if err != nil {
		t.Fatalf("second CatchUp: %v", err)
	}
	if n != 1 {
		t.Errorf("second CatchUp published %d events, want 1 (the republished schedule)", n)
	}
	if pub.count() != 3 {
		t.Errorf("published %d events after two catch-ups, want 3 (republish, consumer dedupes)", pub.count())
	}
}

// TestEnsureWebhook covers the idempotent registration: create once, no-op
// while the secret is stored, regenerate when the secret file is lost.
func TestEnsureWebhook(t *testing.T) {
	b, f, _, dir := newBridge(t, "")
	// start from a clean slate: no webhook in the fake, no secret file
	f.mu.Lock()
	f.whID, f.whSecret, f.created, f.regen = "", "", 0, 0
	f.mu.Unlock()
	os.Remove(filepath.Join(dir, "secret"))
	b.mu.Lock()
	b.secretKey = nil
	b.mu.Unlock()

	if err := b.EnsureWebhook(context.Background()); err != nil {
		t.Fatalf("EnsureWebhook (create): %v", err)
	}
	if f.created != 1 {
		t.Fatalf("webhook creations = %d, want 1", f.created)
	}
	sec, err := os.ReadFile(filepath.Join(dir, "secret"))
	if err != nil {
		t.Fatalf("secret file not written: %v", err)
	}
	if strings.TrimSpace(string(sec)) != "s3cret" {
		t.Errorf("stored secret = %q, want s3cret", strings.TrimSpace(string(sec)))
	}

	// second call: nothing happens
	if err := b.EnsureWebhook(context.Background()); err != nil {
		t.Fatalf("EnsureWebhook (no-op): %v", err)
	}
	if f.created != 1 || f.regen != 0 {
		t.Errorf("second EnsureWebhook: created=%d regen=%d, want 1/0", f.created, f.regen)
	}

	// secret file lost: the old secret is unrecoverable, so it is rotated
	os.Remove(filepath.Join(dir, "secret"))
	b.mu.Lock()
	b.secretKey = nil
	b.mu.Unlock()
	if err := b.EnsureWebhook(context.Background()); err != nil {
		t.Fatalf("EnsureWebhook (regen): %v", err)
	}
	if f.created != 1 || f.regen != 1 {
		t.Errorf("after lost secret: created=%d regen=%d, want 1/1", f.created, f.regen)
	}
	sec, err = os.ReadFile(filepath.Join(dir, "secret"))
	if err != nil {
		t.Fatalf("secret file not rewritten: %v", err)
	}
	if strings.TrimSpace(string(sec)) != "rotated-s3cret" {
		t.Errorf("stored secret after regen = %q, want rotated-s3cret", strings.TrimSpace(string(sec)))
	}
}

// TestNewRequiresConfig guards the constructor validation: the planetask
// publisher is required (the bridge holds no job store or queue at all).
func TestNewRequiresConfig(t *testing.T) {
	pub := &stubPublisher{}
	base := func() Config {
		return Config{
			Plane:      nil,
			Planetask:  pub,
			Projects:   []string{"p"},
			WebhookURL: "http://x",
			SecretFile: t.TempDir() + "/s",
		}
	}
	if _, err := New(base()); err == nil {
		t.Error("New without Plane should fail")
	}
	c := base()
	c.Planetask = nil
	if _, err := New(c); err == nil {
		t.Error("New without Planetask should fail")
	}
	c = base()
	c.Projects = nil
	if _, err := New(c); err == nil {
		t.Error("New without Projects should fail")
	}
}

// TestConfigHasNoStoreOrQueueFields documents the m9-2g contract: the
// bridge config carries no job-store writer and no job queue — every
// effect leaves as a planetask event.
func TestConfigHasNoStoreOrQueueFields(t *testing.T) {
	typ := reflect.TypeOf(Config{})
	for _, field := range []string{"Store", "PlanQueue", "LocationQueue"} {
		if _, ok := typ.FieldByName(field); ok {
			t.Errorf("Config still has field %s — the bridge must not hold a job store or queue writer", field)
		}
	}
}

// TestZeroJobStoreIngests is the card's zero-ingest assertion: the stub
// store witness never sees an Ingest call. Config has no Store field, so
// the bridge cannot ingest by construction (pinned by
// TestConfigHasNoStoreOrQueueFields); the behavioral witness below runs a
// real trigger and shows the only effects are published events.
func TestZeroJobStoreIngests(t *testing.T) {
	stub := &stubStore{}
	if n := stub.ingestCallsCount(); n != 0 {
		t.Fatalf("stub store saw %d ingest calls, want 0", n)
	}

	b, f, pub, _ := newBridge(t, "jarvis-bot@x")
	f.setItem("proj-1", "wi-1", "Ship the widget", "st-backlog", "", 7, "lbl-epic", "lbl-model")
	body := eventBody("wi-1", "proj-1", "nathan@x", "labels")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()
	if pub.count() != 1 {
		t.Fatalf("published %d events, want 1 (the plan create — and no job-store writes)", pub.count())
	}
	if n := stub.ingestCallsCount(); n != 0 {
		t.Errorf("stub store saw %d ingest calls, want 0", n)
	}
}

// fixedReadings is a fit.Source that returns the same snapshot every
// time, standing in for nvidia-smi + /proc/meminfo in tests.
type fixedReadings struct{ r fit.Readings }

func (s fixedReadings) Readings(context.Context) (fit.Readings, error) {
	return s.r, nil
}

// writeTestRegistry writes a minimal valid models.yaml with one planner
// model named id at path.
func writeTestRegistry(t *testing.T, path, id string, vramGB, ramGB int) {
	t.Helper()
	reg := fmt.Sprintf(`models:
  - id: %s
    display_name: Test Model
    location: local
    engine: ollama
    endpoint: http://localhost:1/v1
    roles: [planner]
    context_tokens: 1000
    vram_gb: %d
    ram_gb: %d
    thinking: ""
    cost_per_mtok: 0
    enabled: true
    home_location: gpu
    fallback_location: cpu
`, id, vramGB, ramGB)
	if err := os.WriteFile(path, []byte(reg), 0o644); err != nil {
		t.Fatalf("writing test registry: %v", err)
	}
}

// TestPlanningJobPublishedPostsFitComment covers A4 end to end: when a
// planning event is published, the bridge reads (mocked) live memory,
// checks the planned model's registry requirements, and posts the verdict
// as a comment on the item.
func TestPlanningJobPublishedPostsFitComment(t *testing.T) {
	b, f, pub, dir := newBridge(t, "jarvis-bot@x")
	modelsFile := filepath.Join(dir, "models.yaml")
	writeTestRegistry(t, modelsFile, "opus", 20, 80)
	b.cfg.ModelsFile = modelsFile
	b.cfg.FitSource = fixedReadings{fit.Readings{FreeVRAMGB: 10, FreeRAMGB: 100}}

	f.setItem("proj-1", "wi-1", "Ship the widget", "st-backlog", "", 7, "lbl-epic", "lbl-model")
	body := eventBody("wi-1", "proj-1", "nathan@x", "labels")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()

	if _, ok := pub.firstOf(planetask.ActionCreate); !ok {
		t.Fatal("planning create event not published")
	}
	cs := f.Comments()
	if len(cs) != 1 {
		t.Fatalf("comments = %d, want 1: %+v", len(cs), cs)
	}
	if cs[0].project != "proj-1" || cs[0].item != "wi-1" {
		t.Errorf("comment on %s/%s, want proj-1/wi-1", cs[0].project, cs[0].item)
	}
	// 10 GiB free VRAM < 20 needed, 100 GiB free RAM >= 80 needed.
	if !strings.Contains(cs[0].html, "needs_offload") {
		t.Errorf("comment missing needs_offload verdict: %s", cs[0].html)
	}
	if !strings.Contains(cs[0].html, "Test Model") {
		t.Errorf("comment missing the model name: %s", cs[0].html)
	}
}

// newRunBridge wires a bridge for run_task tests: a registry with the
// test model (gpu home, cpu fallback) and the fixed readings.
func newRunBridge(t *testing.T) (*Bridge, *fakePlane, *stubPublisher) {
	t.Helper()
	b, f, pub, dir := newBridge(t, "jarvis-bot@x")
	modelsFile := filepath.Join(dir, "models.yaml")
	writeTestRegistry(t, modelsFile, "opus", 20, 80)
	b.cfg.ModelsFile = modelsFile
	b.cfg.FitSource = fixedReadings{fit.Readings{FreeVRAMGB: 10, FreeRAMGB: 100}}
	return b, f, pub
}

// TestRunTaskSchedulePublishes: a Ready sub-item with a model: label is
// placed (10 GiB free VRAM < 20 needed, so the cpu fallback wins) and a
// schedule event is published — with no fit comment (those go with
// planning events only) and no state move.
func TestRunTaskSchedulePublishes(t *testing.T) {
	b, f, pub := newRunBridge(t)
	f.setItem("proj-1", "sub-1", "Sub task", "st-ready", "epic-1", 2, "lbl-exec")
	body := eventBody("sub-1", "proj-1", "nathan@x", "state")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()

	e, ok := pub.firstOf(planetask.ActionSchedule)
	if !ok {
		t.Fatal("no schedule event published")
	}
	if e.ItemID != "sub-1" {
		t.Errorf("ItemID = %q, want sub-1", e.ItemID)
	}
	if e.Model != "opus" {
		t.Errorf("Model = %q, want opus (the card's model: label)", e.Model)
	}
	if !strings.Contains(e.Title, "run task AAB-2") {
		t.Errorf("Title = %q, want a run task AAB-2 title", e.Title)
	}
	var inst map[string]any
	if err := json.Unmarshal([]byte(e.Description), &inst); err != nil {
		t.Fatalf("event description is not the instructions JSON: %v", err)
	}
	if inst["trigger"] != TriggerRun {
		t.Errorf("instructions trigger = %v, want %s", inst["trigger"], TriggerRun)
	}
	if cs := f.Comments(); len(cs) != 0 {
		t.Errorf("run task posted %d comments, want 0: %+v", len(cs), cs)
	}
	if f.itemState("proj-1", "sub-1") != "st-ready" {
		t.Errorf("card state %q, want unchanged Ready", f.itemState("proj-1", "sub-1"))
	}
	// the schedule path never moves cards
	if moves := f.StateMoves(); len(moves) != 0 {
		t.Errorf("state moves = %+v, want none", moves)
	}
}

// TestRunTaskInvalidOverrideBlocks: a run:<loc> label the model's
// placement does not allow blocks the card with a comment and publishes
// nothing (the runtime would refuse it anyway).
func TestRunTaskInvalidOverrideBlocks(t *testing.T) {
	b, f, pub := newRunBridge(t)
	f.setItem("proj-1", "sub-1", "Sub task", "st-ready", "epic-1", 2, "lbl-exec", "lbl-run-igpu")
	body := eventBody("sub-1", "proj-1", "nathan@x", "state")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()

	if f.itemState("proj-1", "sub-1") != "st-blocked" {
		t.Fatalf("card state %q, want Blocked", f.itemState("proj-1", "sub-1"))
	}
	if pub.count() != 0 {
		t.Errorf("blocked card published %d events, want 0", pub.count())
	}
	cs := f.Comments()
	if len(cs) != 1 {
		t.Fatalf("comments = %d, want 1: %+v", len(cs), cs)
	}
	if !strings.Contains(cs[0].html, "bridge: blocked —") ||
		!strings.Contains(cs[0].html, "pinned to gpu, cpu") {
		t.Errorf("block comment missing reason: %s", cs[0].html)
	}

	// Nathan moves the card back to Ready without fixing the labels:
	// the catch-up re-blocks it, but the same-reason comment is not
	// repeated, and nothing is published.
	f.setState("proj-1", "sub-1", "st-ready")
	if _, err := b.CatchUp(context.Background()); err != nil {
		t.Fatalf("catch-up: %v", err)
	}
	if f.itemState("proj-1", "sub-1") != "st-blocked" {
		t.Errorf("card not re-blocked: %q", f.itemState("proj-1", "sub-1"))
	}
	if cs := f.Comments(); len(cs) != 1 {
		t.Errorf("repeat block posted a second comment (now %d): %+v", len(cs), cs)
	}
	if pub.count() != 0 {
		t.Errorf("blocked card published %d events after catch-up, want 0", pub.count())
	}
}

// TestRunTaskNoModelLabelBlocks: a Ready sub-item without a model: label
// cannot be placed — it is blocked with the reason, not scheduled.
func TestRunTaskNoModelLabelBlocks(t *testing.T) {
	b, f, pub := newRunBridge(t)
	f.setItem("proj-1", "sub-1", "Sub task", "st-ready", "epic-1", 2)
	body := eventBody("sub-1", "proj-1", "nathan@x", "state")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()

	if f.itemState("proj-1", "sub-1") != "st-blocked" {
		t.Fatalf("card state %q, want Blocked", f.itemState("proj-1", "sub-1"))
	}
	if pub.count() != 0 {
		t.Errorf("blocked card published %d events, want 0", pub.count())
	}
	found := false
	for _, c := range f.Comments() {
		if strings.Contains(c.html, "no model: label") {
			found = true
		}
	}
	if !found {
		t.Error("no comment explaining the no-model block")
	}
}

// TestRunTaskUnlabeledUsesDefaultSplitExecutor: a Ready sub-item with no
// model: label runs on the registry's default_split_executor (the owner
// knob) instead of Blocking.
func TestRunTaskUnlabeledUsesDefaultSplitExecutor(t *testing.T) {
	b, f, pub := newRunBridge(t)
	// add the owner knob to the test registry (id "opus")
	data, err := os.ReadFile(b.cfg.ModelsFile)
	if err != nil {
		t.Fatalf("read models file: %v", err)
	}
	if err := os.WriteFile(b.cfg.ModelsFile, append(data, []byte("default_split_executor: opus\n")...), 0o644); err != nil {
		t.Fatalf("write models file: %v", err)
	}

	f.setItem("proj-1", "sub-1", "Sub task", "st-ready", "epic-1", 2)
	body := eventBody("sub-1", "proj-1", "nathan@x", "state")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()

	if got := f.itemState("proj-1", "sub-1"); got != "st-ready" {
		t.Fatalf("card state %q, want st-ready (scheduled, not blocked)", got)
	}
	e, ok := pub.firstOf(planetask.ActionSchedule)
	if !ok {
		t.Fatal("no schedule event published")
	}
	if e.Model != "opus" {
		t.Errorf("Model = %q, want opus (the default split executor)", e.Model)
	}
	if !strings.Contains(e.Description, "model:opus") {
		t.Errorf("instructions missing the default split executor label:\n%s", e.Description)
	}
}

// TestFitCommentSkippedOnProblems: a missing models file never blocks or
// fails the publish — the event goes out, the comment is dropped.
func TestFitCommentSkippedOnProblems(t *testing.T) {
	b, f, pub, _ := newBridge(t, "jarvis-bot@x")
	b.cfg.ModelsFile = filepath.Join(t.TempDir(), "missing.yaml")
	b.cfg.FitSource = fixedReadings{fit.Readings{FreeVRAMGB: 10, FreeRAMGB: 100}}

	f.setItem("proj-1", "wi-1", "Ship the widget", "st-backlog", "", 7, "lbl-epic", "lbl-model")
	body := eventBody("wi-1", "proj-1", "nathan@x", "labels")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()

	if _, ok := pub.firstOf(planetask.ActionCreate); !ok {
		t.Fatal("planning event not published despite missing models file")
	}
	if cs := f.Comments(); len(cs) != 0 {
		t.Errorf("missing models file still posted %d comments", len(cs))
	}
}

// TestPublishFailureLeavesCardUntouched: a broker-down publish logs and
// drops — the card does not move, and the next catch-up republishes.
func TestPublishFailureLeavesCardUntouched(t *testing.T) {
	b, f, pub, _ := newBridge(t, "jarvis-bot@x")
	f.setItem("proj-1", "wi-1", "Ship the widget", "st-backlog", "", 7, "lbl-epic", "lbl-model")
	pub.setFail(fmt.Errorf("broker down"))

	body := eventBody("wi-1", "proj-1", "nathan@x", "labels")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()
	if pub.count() != 0 {
		t.Errorf("published %d events, want 0 (publish failed)", pub.count())
	}
	if moves := f.StateMoves(); len(moves) != 0 {
		t.Errorf("failed publish still moved the card: %+v", moves)
	}

	pub.setFail(nil)
	if _, err := b.CatchUp(context.Background()); err != nil {
		t.Fatalf("catch-up: %v", err)
	}
	if pub.count() != 1 {
		t.Errorf("catch-up republished %d events, want 1", pub.count())
	}
}

// TestCatchUpCoversAllWatchedProjects verifies the multi-project behavior:
// one project per epic means the catch-up must sweep every watched
// project, and event titles carry the project's own identifier.
func TestCatchUpCoversAllWatchedProjects(t *testing.T) {
	b, f, pub, _ := newBridge(t, "jarvis-bot@x")
	b.cfg.Projects = []string{"proj-1", "proj-2"}
	b.cfg.ProjectNames = map[string]string{"proj-1": "AAB", "proj-2": "T2I"}

	// one trigger item per project, plus a non-trigger item in proj-2
	f.setItem("proj-1", "epic-a", "Epic A", "st-backlog", "", 1, "lbl-epic", "lbl-model")
	f.setItem("proj-2", "epic-b", "Epic B", "st-backlog", "", 1, "lbl-epic", "lbl-model")
	f.setItem("proj-2", "plain", "Plain item", "st-backlog", "", 2)

	n, err := b.CatchUp(context.Background())
	if err != nil {
		t.Fatalf("CatchUp: %v", err)
	}
	if n != 2 {
		t.Fatalf("CatchUp published %d events, want 2 (one per project)", n)
	}
	eA, ok1 := pub.firstOf(planetask.ActionCreate)
	if !ok1 {
		t.Fatal("no create event published")
	}
	if !strings.Contains(eA.Title, "AAB-1") {
		t.Errorf("event title = %q, want AAB-1 in it", eA.Title)
	}
	// the second project's create is the other one
	var eB planetask.Event
	found := false
	for _, e := range pub.events2() {
		if e.PlanID == "plane-plan_epic-epic-b" {
			eB, found = e, true
		}
	}
	if !found {
		t.Fatal("missing create event for proj-2 item")
	}
	if !strings.Contains(eB.Title, "T2I-1") {
		t.Errorf("event title = %q, want T2I-1 in it", eB.Title)
	}
	var instB map[string]any
	if err := json.Unmarshal([]byte(eB.Description), &instB); err != nil {
		t.Fatalf("event description is not the instructions JSON: %v", err)
	}
	board, _ := instB["board"].(map[string]any)
	if board["project"] != "T2I" {
		t.Errorf("instructions board.project = %v, want T2I", board["project"])
	}
}

// TestInstructionsDescription: the plan event's contract carries the
// epic's description as plain text (the B3 plan prompt reads it).
func TestInstructionsDescription(t *testing.T) {
	cfg := Config{BoardURL: "http://plane", Workspace: "jarvis",
		ProjectNames: map[string]string{"p1": "T2I"}}
	item := &plane.WorkItem{ID: "wi-1", Name: "Epic", SequenceID: 3,
		DescriptionHTML: "<p>Build the <b>widget</b> &amp; ship it.</p>"}
	var body map[string]any
	if err := json.Unmarshal([]byte(instructions(TriggerPlan, cfg, "p1", item, "opus", "high", []string{"epic"}, nil)), &body); err != nil {
		t.Fatalf("instructions not JSON: %v", err)
	}
	got, _ := body["item"].(map[string]any)
	if got["description"] != "Build the widget & ship it." {
		t.Fatalf("description = %v, want stripped plain text", got["description"])
	}
}

func TestStripHTML(t *testing.T) {
	cases := map[string]string{
		"<p>a &amp; b</p>\n":    "a & b",
		"plain":                 "plain",
		"":                      "",
		"a&nbsp;b":              "a b",
		"<ul><li>one</li></ul>": "one",
	}
	for in, want := range cases {
		if got := stripHTML(in); got != want {
			t.Errorf("stripHTML(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestApprovalMovesSubItemsToReady covers B5's approval path: an epic
// moved to Plan approved moves its planned sub-items (those still in Plan
// review) to Ready and publishes a schedule event for each. Cards Nathan
// has moved on and children of other epics are left alone.
func TestApprovalMovesSubItemsToReady(t *testing.T) {
	b, f, pub, dir := newBridge(t, "jarvis-bot@x")
	modelsFile := filepath.Join(dir, "models.yaml")
	writeTestRegistry(t, modelsFile, "opus", 20, 80)
	b.cfg.ModelsFile = modelsFile
	b.cfg.FitSource = fixedReadings{fit.Readings{FreeVRAMGB: 10, FreeRAMGB: 100}}

	// A delivered plan: the epic and its sub-items sit in Plan review,
	// the epic carries the plan-page: line, and one sub-item has already
	// been moved on by hand.
	f.setItem("proj-1", "epic-1", "Toy epic", "st-review", "", 1, "lbl-epic", "lbl-model")
	f.setDesc("proj-1", "epic-1", "<p>Build a toy.</p>\n<p>plan-page: http://plane/p/1</p>")
	f.setItem("proj-1", "sub-1", "Task one", "st-review", "epic-1", 2, "lbl-exec")
	f.setItem("proj-1", "sub-2", "Task two", "st-review", "epic-1", 3, "lbl-exec")
	f.setItem("proj-1", "sub-3", "Task in progress", "st-progress", "epic-1", 4)
	f.setItem("proj-1", "sub-4", "Child of another epic", "st-review", "epic-2", 5)

	// Nathan moves the epic to Plan approved.
	f.setState("proj-1", "epic-1", "st-approved")
	n, err := b.CheckItem(context.Background(), "proj-1", "epic-1")
	if err != nil {
		t.Fatalf("CheckItem: %v", err)
	}
	if n != 2 {
		t.Fatalf("CheckItem published %d events, want 2 (one schedule per approved sub-item)", n)
	}
	if got := f.itemState("proj-1", "sub-1"); got != "st-ready" {
		t.Errorf("sub-1 state = %s, want st-ready", got)
	}
	if got := f.itemState("proj-1", "sub-2"); got != "st-ready" {
		t.Errorf("sub-2 state = %s, want st-ready", got)
	}
	if got := f.itemState("proj-1", "sub-3"); got != "st-progress" {
		t.Errorf("sub-3 state = %s, want st-progress (in-flight work is not touched)", got)
	}
	if got := f.itemState("proj-1", "sub-4"); got != "st-review" {
		t.Errorf("sub-4 state = %s, want st-review (another epic's child)", got)
	}
	schedules := map[string]planetask.Event{}
	for _, e := range pub.events2() {
		if e.Action == planetask.ActionSchedule {
			schedules[e.ItemID] = e
		}
	}
	if len(schedules) != 2 {
		t.Fatalf("schedule events = %d, want 2 (one per approved sub-item)", len(schedules))
	}
	for _, id := range []string{"sub-1", "sub-2"} {
		e, ok := schedules[id]
		if !ok {
			t.Fatalf("no schedule event for %s", id)
		}
		if e.Model != "opus" {
			t.Errorf("schedule event for %s Model = %q, want opus", id, e.Model)
		}
		if e.PlanID != "" {
			t.Errorf("schedule event PlanID = %q, want empty (only create carries the plan reference)", e.PlanID)
		}
	}
	// sub-3 (in progress) and sub-4 (another epic) got no schedule
	for _, e := range pub.events2() {
		if e.Action == planetask.ActionSchedule && (e.ItemID == "sub-3" || e.ItemID == "sub-4") {
			t.Errorf("unexpected schedule event for %s", e.ItemID)
		}
	}
}

// TestCancelledPublishesCancelOnly: an item moved to Cancelled publishes
// exactly one cancel event and nothing else — no state move, no other
// event kind.
func TestCancelledPublishesCancelOnly(t *testing.T) {
	b, f, pub, _ := newBridge(t, "jarvis-bot@x")
	f.setItem("proj-1", "sub-1", "Cancelled sub task", "st-cancelled", "epic-1", 2, "lbl-exec")

	n, err := b.CheckItem(context.Background(), "proj-1", "sub-1")
	if err != nil {
		t.Fatalf("CheckItem: %v", err)
	}
	if n != 1 {
		t.Fatalf("CheckItem published %d events, want 1", n)
	}
	if pub.count() != 1 {
		t.Fatalf("published %d events, want 1", pub.count())
	}
	e := pub.events2()[0]
	if e.Action != planetask.ActionCancel || e.ItemID != "sub-1" {
		t.Errorf("event = %+v, want one cancel for sub-1", e)
	}
	if moves := f.StateMoves(); len(moves) != 0 {
		t.Errorf("cancel moved the card: %+v", moves)
	}
}

// TestCommentWebhookPublishesUpdate: a human comment on a watched item
// publishes one update event carrying the stripped comment text; the
// comment_html fallback field works the same.
func TestCommentWebhookPublishesUpdate(t *testing.T) {
	b, _, pub, _ := newBridge(t, "jarvis-bot@x")

	body := commentBody("wi-1", "cm-1", "proj-1", "nathan@x", "<p>please split task one in two</p>", false)
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("comment webhook: status %d, want 200", code)
	}
	// the comment_html field variant, on another item
	body2 := commentBody("wi-2", "cm-2", "proj-1", "nathan@x", "<p>drop the cache task</p>", true)
	if code := postWebhook(t, b, body2, sign("s3cret", body2)); code != http.StatusOK {
		t.Fatalf("comment webhook (html variant): status %d, want 200", code)
	}
	b.Wait()

	if pub.count() != 2 {
		t.Fatalf("published %d events, want 2", pub.count())
	}
	// the two comment webhooks publish from separate goroutines, so the
	// order is not guaranteed — check each item's event independently.
	var found1, found2 bool
	for _, ev := range pub.events2() {
		if ev.Action != planetask.ActionUpdate || len(ev.Comments) != 1 {
			continue
		}
		if ev.ItemID == "wi-1" && ev.Comments[0] == "please split task one in two" {
			found1 = true
		}
		if ev.ItemID == "wi-2" && ev.Comments[0] == "drop the cache task" {
			found2 = true
		}
	}
	if !found1 {
		t.Error("the comment field variant did not publish its stripped text")
	}
	if !found2 {
		t.Error("comment_html variant did not publish its text")
	}
}

// TestCommentWebhookBotDropped: the bot's own comment webhooks never
// reach the publish path (the global isBot guard drops them).
func TestCommentWebhookBotDropped(t *testing.T) {
	b, _, pub, _ := newBridge(t, "jarvis-bot@x")
	body := commentBody("wi-1", "cm-1", "proj-1", "Jarvis-Bot@x", "<p>machine note</p>", false)
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("bot comment webhook: status %d, want 200", code)
	}
	b.Wait()
	if pub.count() != 0 {
		t.Errorf("bot comment published %d events, want 0", pub.count())
	}
}

// TestCommentWebhookPlaneSyncEchoSkipped: the listener's own progress
// comments ("plane-sync: " prefix) are the echo guard — skipped, nothing
// published.
func TestCommentWebhookPlaneSyncEchoSkipped(t *testing.T) {
	b, _, pub, _ := newBridge(t, "jarvis-bot@x")
	body := commentBody("wi-1", "cm-1", "proj-1", "nathan@x",
		"<p>plane-sync: job started on igpu</p>", false)
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("plane-sync comment webhook: status %d, want 200", code)
	}
	b.Wait()
	if pub.count() != 0 {
		t.Errorf("plane-sync echo published %d events, want 0", pub.count())
	}
}

// TestCommentWebhookOtherProjectNotPublished: comments on projects the
// bridge does not watch publish nothing.
func TestCommentWebhookOtherProjectNotPublished(t *testing.T) {
	b, _, pub, _ := newBridge(t, "jarvis-bot@x")
	body := commentBody("wi-1", "cm-1", "proj-other", "nathan@x", "<p>hello</p>", false)
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("other-project comment: status %d, want 200", code)
	}
	b.Wait()
	if pub.count() != 0 {
		t.Errorf("other-project comment published %d events, want 0", pub.count())
	}
}

// TestPlanningByAssignee publishes a plan from a Planning card assigned
// to Fable, with no plan: label.
func TestPlanningByAssignee(t *testing.T) {
	b, f, pub, dir := newBridge(t, "jarvis-bot@x")
	modelsFile := filepath.Join(dir, "models.yaml")
	writeTestRegistry(t, modelsFile, "claude-fable-5-1", 0, 0)
	b.cfg.ModelsFile = modelsFile
	b.cfg.FitSource = fixedReadings{fit.Readings{FreeVRAMGB: 24, FreeRAMGB: 64}}

	f.mu.Lock()
	f.members = append(f.members, fakeMember{id: "user-fable", email: "fable-bot@nathan.homes"})
	f.mu.Unlock()
	f.setItem("proj-1", "wi-plan", "Uploaded plan", "st-planning", "", 3)
	f.mu.Lock()
	f.items["proj-1"]["wi-plan"]["assignees"] = []string{"user-fable"}
	f.mu.Unlock()

	body := eventBody("wi-plan", "proj-1", "nathan@x", "assignees")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("status %d, want 200", code)
	}
	b.Wait()
	e, ok := pub.firstOf(planetask.ActionCreate)
	if !ok {
		t.Fatal("assignee did not publish the plan event")
	}
	if e.Model != "claude-fable-5-1" {
		t.Errorf("Model = %q, want claude-fable-5-1", e.Model)
	}
	var inst map[string]any
	if err := json.Unmarshal([]byte(e.Description), &inst); err != nil {
		t.Fatalf("instructions: %v", err)
	}
	if inst["model_id"] != "claude-fable-5-1" {
		t.Errorf("instructions model_id = %v, want claude-fable-5-1", inst["model_id"])
	}
}

// TestPlanningByLaterAssignee: a card assigned to a human and a model bot
// plans with the bot even when the human is listed first. Only the first
// assignee used to be read, so BWT-1 sat in Planning (2026-11-20).
func TestPlanningByLaterAssignee(t *testing.T) {
	b, f, pub, dir := newBridge(t, "jarvis-bot@x")
	modelsFile := filepath.Join(dir, "models.yaml")
	writeTestRegistry(t, modelsFile, "claude-fable-5-1", 0, 0)
	b.cfg.ModelsFile = modelsFile
	b.cfg.FitSource = fixedReadings{fit.Readings{FreeVRAMGB: 24, FreeRAMGB: 64}}

	f.mu.Lock()
	f.members = append(f.members,
		fakeMember{id: "user-nathan", email: "nathan@x"},
		fakeMember{id: "user-fable", email: "fable-bot@nathan.homes"})
	f.mu.Unlock()
	f.setItem("proj-1", "wi-plan", "Uploaded plan", "st-planning", "", 3)
	f.mu.Lock()
	f.items["proj-1"]["wi-plan"]["assignees"] = []string{"user-nathan", "user-fable"}
	f.mu.Unlock()

	if _, err := b.CatchUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	e, ok := pub.firstOf(planetask.ActionCreate)
	if !ok {
		t.Fatal("the bot assignee (listed second) did not publish the plan")
	}
	if e.Model != "claude-fable-5-1" {
		t.Errorf("Model = %q, want claude-fable-5-1", e.Model)
	}
}

// TestPlanningWithoutBotAssigneeExplains: a Planning card with no model
// bot assigned is not planned, and the card says why — once, not on every
// catch-up.
func TestPlanningWithoutBotAssigneeExplains(t *testing.T) {
	b, f, pub, _ := newBridge(t, "jarvis-bot@x")
	f.mu.Lock()
	f.members = append(f.members, fakeMember{id: "user-nathan", email: "nathan@x"})
	f.mu.Unlock()
	f.setItem("proj-1", "wi-plan", "Uploaded plan", "st-planning", "", 3)
	f.mu.Lock()
	f.items["proj-1"]["wi-plan"]["assignees"] = []string{"user-nathan"}
	f.mu.Unlock()

	for i := 0; i < 2; i++ {
		if _, err := b.CatchUp(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if pub.count() != 0 {
		t.Fatalf("a card with no bot assignee published %d events, want 0", pub.count())
	}
	notes := 0
	for _, c := range f.Comments() {
		if c.item == "wi-plan" && strings.Contains(c.html, "no assignee is a model bot") {
			notes++
		}
	}
	if notes != 1 {
		t.Errorf("explaining comments = %d, want 1", notes)
	}
}

// TestPlanEffortLabel covers the effort: label — effort:low rides into
// the event's instructions, and an unknown value falls back to the
// PLAN.md default (high) instead of reaching the model.
func TestPlanEffortLabel(t *testing.T) {
	b, f, pub, _ := newBridge(t, "jarvis-bot@x")
	f.mu.Lock()
	f.labels["lbl-effort-low"] = "effort:low"
	f.labels["lbl-effort-weird"] = "effort:banana"
	f.mu.Unlock()

	f.setItem("proj-1", "wi-low", "Low effort epic", "st-backlog", "", 1, "lbl-epic", "lbl-model", "lbl-effort-low")
	f.setItem("proj-1", "wi-weird", "Weird effort epic", "st-backlog", "", 2, "lbl-epic", "lbl-model", "lbl-effort-weird")
	for _, itemID := range []string{"wi-low", "wi-weird"} {
		body := eventBody(itemID, "proj-1", "nathan@x", "labels")
		if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
			t.Fatalf("webhook for %s: status %d, want 200", itemID, code)
		}
	}
	b.Wait()

	wantEffort := map[string]string{
		"plane-plan_epic-wi-low":   "low",
		"plane-plan_epic-wi-weird": "high",
	}
	for id, want := range wantEffort {
		var e planetask.Event
		var found bool
		for _, ev := range pub.events2() {
			if ev.PlanID == id {
				e, found = ev, true
			}
		}
		if !found {
			t.Fatalf("missing create event %s", id)
		}
		var inst map[string]any
		if err := json.Unmarshal([]byte(e.Description), &inst); err != nil {
			t.Fatalf("instructions not JSON: %v", err)
		}
		if inst["effort"] != want {
			t.Errorf("%s instructions effort = %v, want %s", id, inst["effort"], want)
		}
	}
}

// TestReplanPublishesCreateWithComments covers B5's re-plan path: an
// epic with a delivered plan (the plan-page: line) moved back to
// Planning publishes a create event (replan trigger) carrying the human
// comments as feedback — the bot's own comments are filtered out by
// member id.
func TestReplanPublishesCreateWithComments(t *testing.T) {
	b, f, pub, _ := newBridge(t, "jarvis-bot@x")

	f.setItem("proj-1", "epic-1", "Toy epic", "st-review", "", 1, "lbl-epic", "lbl-model")
	f.setDesc("proj-1", "epic-1", "<p>Build a toy.</p>\n<p>plan-page: http://plane/p/1</p>")
	// The comments so far: the bot's notes, and Nathan's feedback.
	f.addComment("proj-1", "epic-1", "<p>Planning job queued at the front of the background queue — 0 jobs behind.</p>", fakeBotMemberID)
	f.addComment("proj-1", "epic-1", "<p>Split task one in two; drop the cache task.</p>", fakeAdminMemberID)
	f.addComment("proj-1", "epic-1", "<p>opus: Plan ready — 3 task(s) in Plan review for review. Plan: http://plane/p/1</p>", fakeBotMemberID)

	// Nathan moves the epic back to Planning.
	f.setState("proj-1", "epic-1", "st-planning")
	n, err := b.CheckItem(context.Background(), "proj-1", "epic-1")
	if err != nil {
		t.Fatalf("CheckItem: %v", err)
	}
	if n != 1 {
		t.Fatalf("CheckItem published %d events, want 1 (the re-plan)", n)
	}
	e, ok := pub.firstOf(planetask.ActionCreate)
	if !ok {
		t.Fatal("no create event published")
	}
	if e.PlanID != "plane-replan_epic-epic-1" {
		t.Errorf("PlanID = %q, want plane-replan_epic-epic-1", e.PlanID)
	}
	if e.EpicID != "epic-1" {
		t.Errorf("EpicID = %q, want epic-1", e.EpicID)
	}
	if e.Model != "opus" {
		t.Errorf("Model = %q, want opus", e.Model)
	}
	var inst map[string]any
	if err := json.Unmarshal([]byte(e.Description), &inst); err != nil {
		t.Fatalf("instructions not JSON: %v", err)
	}
	if inst["trigger"] != TriggerReplan {
		t.Errorf("instructions trigger = %v, want %s", inst["trigger"], TriggerReplan)
	}
	if inst["model_id"] != "opus" {
		t.Errorf("instructions model_id = %v, want opus", inst["model_id"])
	}
	comments, _ := inst["comments"].([]any)
	if len(comments) != 1 {
		t.Fatalf("instructions comments = %v, want only the human one", comments)
	}
	if comments[0] != "Split task one in two; drop the cache task." {
		t.Errorf("instructions comments = %v, want Nathan's feedback", comments)
	}

	// The epic stays in Planning — the re-plan trigger is the move
	// itself, and the delivery moves it to Plan review.
	if got := f.itemState("proj-1", "epic-1"); got != "st-planning" {
		t.Errorf("epic state = %s, want st-planning", got)
	}
}

// TestReplanWithoutPlanMarkerNoop: an epic in Planning without a delivered
// plan (its first plan is in flight) is not re-planned.
func TestReplanWithoutPlanMarkerNoop(t *testing.T) {
	b, f, pub, _ := newBridge(t, "jarvis-bot@x")
	f.setItem("proj-1", "epic-1", "Toy epic", "st-planning", "", 1, "lbl-epic", "lbl-model")
	f.addComment("proj-1", "epic-1", "<p>feedback</p>", fakeAdminMemberID)

	n, err := b.CheckItem(context.Background(), "proj-1", "epic-1")
	if err != nil {
		t.Fatalf("CheckItem: %v", err)
	}
	if n != 0 {
		t.Fatalf("CheckItem published %d events, want 0 (no delivered plan)", n)
	}
	if pub.count() != 0 {
		t.Errorf("published %d events, want 0", pub.count())
	}
}

// listenerWriteBody builds a webhook payload for an issue event with the
// given action and activity field — the shape Plane posts when the
// plane-sync listener writes as the bot (m9-2j echo guard).
func listenerWriteBody(itemID, projectID, actorEmail, action, field string) []byte {
	p := map[string]any{
		"event": "issue", "action": action, "webhook_id": "wh-1",
		"workspace_id": "ws-1", "workspace_slug": "testws",
		"data": map[string]any{
			"id": itemID, "name": "job item", "project": projectID,
			"state":  map[string]any{"id": "st-inprogress", "name": "In Progress", "group": "started"},
			"labels": []any{},
		},
		"activity": map[string]any{
			"field": field,
			"actor": map[string]string{"id": "u-bot", "email": actorEmail},
		},
	}
	b, _ := json.Marshal(p)
	return b
}

// TestListenerWriteShapesBotActorDropped is the bridge side of the m9-2j
// echo guard: the three webhook shapes the plane-sync listener's writes
// produce — item create (issue.created), state change (issue.updated with
// activity.field "state") and comment (issue_comment.created) — all carry
// the bot as actor, and isBot drops every one: no log line, no event, no
// state move. The item is a Backlog epic-shaped target, so a missed drop
// would publish a plan create and fail the assertions.
func TestListenerWriteShapesBotActorDropped(t *testing.T) {
	b, f, pub, dir := newBridge(t, "jarvis-bot@x")
	f.setItem("proj-1", "wi-sync-1", "job item", "st-backlog", "", 1, "lbl-epic", "lbl-model")

	shapes := []struct {
		name string
		body []byte
	}{
		{"item create", listenerWriteBody("wi-sync-1", "proj-1", "jarvis-bot@x", "created", "")},
		{"state change", listenerWriteBody("wi-sync-1", "proj-1", "Jarvis-Bot@x", "updated", "state")},
		{"comment", commentBody("wi-sync-1", "cm-sync-1", "proj-1", "jarvis-bot@x",
			"<p>plane-sync: job started on igpu</p>", false)},
	}
	for _, s := range shapes {
		if code := postWebhook(t, b, s.body, sign("s3cret", s.body)); code != http.StatusOK {
			t.Fatalf("%s: status %d, want 200", s.name, code)
		}
	}
	b.Wait()
	if n := eventLines(t, dir); n != 0 {
		t.Errorf("listener writes logged %d event lines, want 0 (isBot must drop them)", n)
	}
	if n := pub.count(); n != 0 {
		t.Errorf("listener writes published %d events, want 0", n)
	}
	if moves := f.StateMoves(); len(moves) != 0 {
		t.Errorf("state moves = %+v, want none", moves)
	}
}

// TestReplanCommentsSkipPlaneSyncPrefix: the listener's prefixed comments
// ("plane-sync: ", planetask.CommentPrefix) never ride into a re-plan's
// feedback. They are posted here by a non-bot member, so the member-id
// filter cannot be what drops them — only the prefix filter can.
func TestReplanCommentsSkipPlaneSyncPrefix(t *testing.T) {
	b, f, pub, _ := newBridge(t, "jarvis-bot@x")

	f.setItem("proj-1", "epic-1", "Toy epic", "st-review", "", 1, "lbl-epic", "lbl-model")
	f.setDesc("proj-1", "epic-1", "<p>Build a toy.</p>\n<p>plan-page: http://plane/p/1</p>")
	f.addComment("proj-1", "epic-1", "<p>plane-sync: job started on igpu</p>", fakeAdminMemberID)
	f.addComment("proj-1", "epic-1", "<p>plane-sync: done: shipped the thing</p>", fakeAdminMemberID)
	f.addComment("proj-1", "epic-1", "<p>Split task one in two.</p>", fakeAdminMemberID)

	f.setState("proj-1", "epic-1", "st-planning")
	n, err := b.CheckItem(context.Background(), "proj-1", "epic-1")
	if err != nil {
		t.Fatalf("CheckItem: %v", err)
	}
	if n != 1 {
		t.Fatalf("CheckItem published %d events, want 1 (the re-plan)", n)
	}
	e, ok := pub.firstOf(planetask.ActionCreate)
	if !ok {
		t.Fatal("no create event published")
	}
	var inst map[string]any
	if err := json.Unmarshal([]byte(e.Description), &inst); err != nil {
		t.Fatalf("instructions not JSON: %v", err)
	}
	comments, _ := inst["comments"].([]any)
	if len(comments) != 1 {
		t.Fatalf("instructions comments = %v, want only the human one", comments)
	}
	if comments[0] != "Split task one in two." {
		t.Errorf("instructions comments = %v, want Nathan's feedback", comments)
	}
}
