package bridge

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/fit"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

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

// newBridge wires a Bridge against a fresh fake Plane and job store. The
// fake already has the webhook registered and the secret stored, so tests
// can sign payloads without calling EnsureWebhook first.
func newBridge(t *testing.T, botEmail string) (*Bridge, *fakePlane, *agentjob.Store, string) {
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
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("agentjob.Open: %v", err)
	}
	dir := t.TempDir()
	b, err := New(Config{
		Plane:        c,
		Store:        store,
		Projects:     []string{"proj-1"},
		ProjectNames: map[string]string{"proj-1": "AAB"},
		WebhookURL:   "http://bridge:8102/webhook/plane",
		SecretFile:   filepath.Join(dir, "secret"),
		BotEmail:     botEmail,
		BoardURL:     srv.URL,
		Workspace:    "testws",
		EventsFile:   filepath.Join(dir, "events.jsonl"),
	})
	if err != nil {
		t.Fatalf("bridge.New: %v", err)
	}
	if err := b.saveSecret("s3cret"); err != nil {
		t.Fatalf("saveSecret: %v", err)
	}
	t.Cleanup(func() { b.Close() })
	return b, f, store, dir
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
	b, _, store, dir := newBridge(t, "bot@x")
	body := eventBody("wi-1", "proj-1", "human@x", "labels")

	if code := postWebhook(t, b, body, ""); code != http.StatusForbidden {
		t.Errorf("missing signature: status %d, want 403", code)
	}
	if code := postWebhook(t, b, body, sign("wrong-secret", body)); code != http.StatusForbidden {
		t.Errorf("wrong signature: status %d, want 403", code)
	}
	if _, err := store.Get("plane-plan_epic-wi-1"); err == nil {
		t.Error("rejected webhook must not queue jobs")
	}
	if n := eventLines(t, dir); n != 0 {
		t.Errorf("rejected webhook wrote %d event lines, want 0", n)
	}
}

// TestHandleWebhookBotEventIgnored is half of the P4 acceptance criterion:
// a bot edit of a trigger item is ignored — no log line, no job.
func TestHandleWebhookBotEventIgnored(t *testing.T) {
	b, f, store, dir := newBridge(t, "jarvis-bot@x")
	f.setItem("proj-1", "wi-1", "epic", "st-backlog", "", 1, "lbl-epic", "lbl-model")

	body := eventBody("wi-1", "proj-1", "Jarvis-Bot@x", "labels") // case-insensitive match
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("bot event: status %d, want 200", code)
	}
	b.Wait()
	if n := eventLines(t, dir); n != 0 {
		t.Errorf("bot event wrote %d event lines, want 0", n)
	}
	if _, err := store.Get("plane-plan_epic-wi-1"); err == nil {
		t.Error("bot event must not queue a job")
	}
}

// TestHandleWebhookHumanEventLogsAndQueues is the other half: a human edit
// of the same item is logged and queues the plan job.
func TestHandleWebhookHumanEventLogsAndQueues(t *testing.T) {
	b, f, store, dir := newBridge(t, "jarvis-bot@x")
	f.setItem("proj-1", "wi-1", "Ship the widget", "st-backlog", "", 7, "lbl-epic", "lbl-model")

	body := eventBody("wi-1", "proj-1", "nathan@x", "labels")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("human event: status %d, want 200", code)
	}
	b.Wait()
	if n := eventLines(t, dir); n != 1 {
		t.Errorf("human event wrote %d event lines, want 1", n)
	}
	job, err := store.Get("plane-plan_epic-wi-1")
	if err != nil {
		t.Fatalf("human edit did not queue the plan job: %v", err)
	}
	if !strings.Contains(job.Title, "plan epic AAB-7") {
		t.Errorf("job title = %q, want a plan epic AAB-7 title", job.Title)
	}
	var inst map[string]any
	if err := json.Unmarshal([]byte(job.Instructions), &inst); err != nil {
		t.Fatalf("job instructions are not JSON: %v", err)
	}
	if inst["model_id"] != "opus" {
		t.Errorf("instructions model_id = %v, want opus", inst["model_id"])
	}
}

// TestPlanningByAssignee queues a plan from a Planning card assigned to
// Fable, with no plan: label.
func TestPlanningByAssignee(t *testing.T) {
	b, f, store, dir := newBridge(t, "jarvis-bot@x")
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
	job, err := store.Get("plane-plan_epic-wi-plan")
	if err != nil {
		t.Fatalf("assignee did not queue the plan job: %v", err)
	}
	var inst map[string]any
	if err := json.Unmarshal([]byte(job.Instructions), &inst); err != nil {
		t.Fatalf("instructions: %v", err)
	}
	if inst["model_id"] != "claude-fable-5-1" {
		t.Errorf("model_id = %v, want claude-fable-5-1", inst["model_id"])
	}
}

// TestHandleWebhookOtherProjectNotChecked: events for other projects are
// logged but never run the trigger check.
func TestHandleWebhookOtherProjectNotChecked(t *testing.T) {
	b, f, store, dir := newBridge(t, "jarvis-bot@x")
	f.setItem("proj-1", "wi-9", "epic", "st-backlog", "", 1, "lbl-epic", "lbl-model")

	body := eventBody("wi-9", "proj-other", "nathan@x", "labels")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("other-project event: status %d, want 200", code)
	}
	b.Wait()
	if n := eventLines(t, dir); n != 1 {
		t.Errorf("event lines = %d, want 1 (logged but not acted on)", n)
	}
	if _, err := store.Get("plane-plan_epic-wi-9"); err == nil {
		t.Error("other-project item must not queue a job")
	}
}

// TestCatchUpQueuesTriggerJobs covers the catch-up acceptance criterion:
// trigger items that exist when the bridge starts are queued, and a second
// catch-up queues nothing (idempotent).
func TestCatchUpQueuesTriggerJobs(t *testing.T) {
	b, f, store, _ := newBridge(t, "jarvis-bot@x")
	// in trigger states:
	f.setItem("proj-1", "epic-1", "Big epic", "st-backlog", "", 1, "lbl-epic", "lbl-model")
	f.setItem("proj-1", "sub-1", "Sub task", "st-ready", "epic-1", 2)
	// not in trigger states:
	f.setItem("proj-1", "plain-1", "Plain backlog item", "st-backlog", "", 3)                   // no labels
	f.setItem("proj-1", "noplan-1", "Epic without plan label", "st-backlog", "", 4, "lbl-epic") // no plan:<model>
	f.setItem("proj-1", "orphan-1", "Ready but no parent", "st-ready", "", 5)                   // not a sub-item

	n, err := b.CatchUp(context.Background())
	if err != nil {
		t.Fatalf("CatchUp: %v", err)
	}
	if n != 2 {
		t.Fatalf("CatchUp queued %d jobs, want 2", n)
	}
	for _, id := range []string{"plane-plan_epic-epic-1", "plane-run_task-sub-1"} {
		if _, err := store.Get(id); err != nil {
			t.Errorf("missing job %s: %v", id, err)
		}
	}
	for _, id := range []string{"plane-plan_epic-plain-1", "plane-plan_epic-noplan-1", "plane-run_task-orphan-1"} {
		if _, err := store.Get(id); err == nil {
			t.Errorf("job %s should not exist (not a trigger state)", id)
		}
	}

	// second catch-up (e.g. restart) queues nothing new
	n, err = b.CatchUp(context.Background())
	if err != nil {
		t.Fatalf("second CatchUp: %v", err)
	}
	if n != 0 {
		t.Errorf("second CatchUp queued %d jobs, want 0 (idempotent)", n)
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

// TestNewRequiresConfig guards the constructor validation.
func TestNewRequiresConfig(t *testing.T) {
	store, _ := agentjob.Open(t.TempDir())
	base := func() Config {
		return Config{
			Plane:      nil,
			Store:      store,
			Projects:   []string{"p"},
			WebhookURL: "http://x",
			SecretFile: t.TempDir() + "/s",
		}
	}
	if _, err := New(base()); err == nil {
		t.Error("New without Plane should fail")
	}
	c := base()
	c.Store = nil
	if _, err := New(c); err == nil {
		t.Error("New without Store should fail")
	}
	c = base()
	c.Projects = nil
	if _, err := New(c); err == nil {
		t.Error("New without Projects should fail")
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

// TestPlanningJobQueuedPostsFitComment covers A4 end to end: when a
// planning job is queued, the bridge reads (mocked) live memory, checks
// the planned model's registry requirements, and posts the verdict as a
// comment on the item.
func TestPlanningJobQueuedPostsFitComment(t *testing.T) {
	b, f, store, dir := newBridge(t, "jarvis-bot@x")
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

	if _, err := store.Get("plane-plan_epic-wi-1"); err != nil {
		t.Fatalf("planning job not queued: %v", err)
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

	// a redelivered webhook queues nothing and posts no second comment
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("replayed webhook: status %d, want 200", code)
	}
	b.Wait()
	if cs := f.Comments(); len(cs) != 1 {
		t.Errorf("comments after replay = %d, want 1 (idempotent)", len(cs))
	}
}

// fakeLocationQueue records the run_task messages the bridge routes to
// the location queues (the bridge's LocationQueuePublisher in tests).
type fakeLocationQueue struct {
	mu        sync.Mutex
	published []queue.Message
	err       error
}

func (q *fakeLocationQueue) PublishLocation(ctx context.Context, loc string, m queue.Message) error {
	// Mirror the real publisher's contract: loc is a location ("cpu"),
	// which it maps to a queue itself — a lane name ("jobs.cpu") is
	// rejected. This is what caught the bridge double-converting.
	if _, ok := queue.LocationQueueFor(loc); !ok {
		return fmt.Errorf("location %q has no box queue", loc)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.err != nil {
		return q.err
	}
	q.published = append(q.published, m)
	return nil
}

func (q *fakeLocationQueue) count() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.published)
}

func (q *fakeLocationQueue) at(i int) queue.Message {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.published[i]
}

// newRunBridge wires a bridge for run_task tests: a registry with the
// test model (gpu home, cpu fallback) and a fake location queue.
func newRunBridge(t *testing.T) (*Bridge, *fakePlane, *agentjob.Store, *fakeLocationQueue) {
	t.Helper()
	b, f, store, dir := newBridge(t, "jarvis-bot@x")
	modelsFile := filepath.Join(dir, "models.yaml")
	writeTestRegistry(t, modelsFile, "opus", 20, 80)
	b.cfg.ModelsFile = modelsFile
	b.cfg.FitSource = fixedReadings{fit.Readings{FreeVRAMGB: 10, FreeRAMGB: 100}}
	lq := &fakeLocationQueue{}
	b.cfg.LocationQueue = lq
	return b, f, store, lq
}

// TestRunTaskJobPlacement: a Ready sub-item with a model: label is
// placed (10 GiB free VRAM < 20 needed, so the cpu fallback wins),
// published to the cpu location queue, and stored — with no fit comment
// (those go with planning jobs only).
func TestRunTaskJobPlacement(t *testing.T) {
	b, f, store, lq := newRunBridge(t)
	f.setItem("proj-1", "sub-1", "Sub task", "st-ready", "epic-1", 2, "lbl-exec")
	body := eventBody("sub-1", "proj-1", "nathan@x", "state")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()

	j, err := store.Get("plane-run_task-sub-1")
	if err != nil {
		t.Fatalf("run task job not queued: %v", err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("job status %q, want %q", j.Status, agentjob.Ready)
	}
	if cs := f.Comments(); len(cs) != 0 {
		t.Errorf("run task posted %d comments, want 0: %+v", len(cs), cs)
	}
	if lq.count() != 1 {
		t.Fatalf("location queue published %d messages, want 1", lq.count())
	}
	m := lq.at(0)
	if m.Type != queue.JobsCPUQueue {
		t.Errorf("published to %q, want %q", m.Type, queue.JobsCPUQueue)
	}
	if m.ID != "plane-run_task-sub-1" || m.Kind != queue.KindAgent {
		t.Errorf("message id/kind = %q/%q, want plane-run_task-sub-1/agent", m.ID, m.Kind)
	}
	if !strings.Contains(m.Instructions, `"trigger": "run_task"`) {
		t.Errorf("instructions missing the run_task trigger: %s", m.Instructions)
	}
	if f.itemState("proj-1", "sub-1") != "st-ready" {
		t.Errorf("card state %q, want unchanged Ready", f.itemState("proj-1", "sub-1"))
	}

	// a redelivered webhook is a no-op (the store entry exists)
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("replayed webhook: status %d, want 200", code)
	}
	b.Wait()
	if lq.count() != 1 {
		t.Errorf("replay published again (now %d), want 1", lq.count())
	}
}

// TestRunTaskInvalidOverrideBlocks: a run:<loc> label the model's
// placement does not allow blocks the card with a comment instead of
// queueing anything (the runner would refuse it anyway).
func TestRunTaskInvalidOverrideBlocks(t *testing.T) {
	b, f, store, lq := newRunBridge(t)
	f.setItem("proj-1", "sub-1", "Sub task", "st-ready", "epic-1", 2, "lbl-exec", "lbl-run-igpu")
	body := eventBody("sub-1", "proj-1", "nathan@x", "state")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()

	if f.itemState("proj-1", "sub-1") != "st-blocked" {
		t.Fatalf("card state %q, want Blocked", f.itemState("proj-1", "sub-1"))
	}
	if lq.count() != 0 {
		t.Errorf("location queue published %d messages, want 0", lq.count())
	}
	cs := f.Comments()
	if len(cs) != 1 {
		t.Fatalf("comments = %d, want 1: %+v", len(cs), cs)
	}
	if !strings.Contains(cs[0].html, "bridge: blocked —") ||
		!strings.Contains(cs[0].html, "pinned to gpu, cpu") {
		t.Errorf("block comment missing reason: %s", cs[0].html)
	}
	j, err := store.Get("plane-run_task-sub-1")
	if err != nil {
		t.Fatalf("blocked run job not stored: %v", err)
	}
	if j.Status != agentjob.Done || !strings.HasPrefix(j.Summary, "blocked: ") {
		t.Errorf("job %s %q, want done with a blocked: summary", j.Status, j.Summary)
	}

	// Nathan moves the card back to Ready without fixing the labels:
	// the catch-up re-blocks it, but the same-reason comment is not
	// repeated.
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
}

// TestRunTaskNoModelLabelBlocks: a Ready sub-item without a model: label
// cannot be placed — it is blocked, not queued.
func TestRunTaskNoModelLabelBlocks(t *testing.T) {
	b, f, store, lq := newRunBridge(t)
	f.setItem("proj-1", "sub-1", "Sub task", "st-ready", "epic-1", 2)
	body := eventBody("sub-1", "proj-1", "nathan@x", "state")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()

	if f.itemState("proj-1", "sub-1") != "st-blocked" {
		t.Fatalf("card state %q, want Blocked", f.itemState("proj-1", "sub-1"))
	}
	if lq.count() != 0 {
		t.Errorf("location queue published %d messages, want 0", lq.count())
	}
	j, err := store.Get("plane-run_task-sub-1")
	if err != nil {
		t.Fatalf("blocked run job not stored: %v", err)
	}
	if !strings.Contains(j.Summary, "no model: label") {
		t.Errorf("summary %q, want the no-model reason", j.Summary)
	}
}

// TestRunTaskRetriggersFinished: a finished store entry (a dep-waiting
// run settles skipped) on a card that is still Ready is refreshed and
// republished on the next catch-up; a second catch-up then sees an
// in-flight (ready) entry and is a no-op.
func TestRunTaskRetriggersFinished(t *testing.T) {
	b, f, store, lq := newRunBridge(t)
	f.setItem("proj-1", "sub-1", "Sub task", "st-ready", "epic-1", 2, "lbl-exec")

	// a previous run settled skipped (it was waiting on a dep)
	spec := agentjob.Spec{ID: "plane-run_task-sub-1", Title: "old run",
		Instructions: `{"trigger":"run_task"}`, Source: "plane-bridge",
		CreatedAt: time.Now().UTC()}
	if _, err := store.Ingest(spec); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if err := store.SetStatus("plane-run_task-sub-1", agentjob.State{
		Status: agentjob.Skipped, Summary: "waiting on deps",
	}); err != nil {
		t.Fatalf("set skipped: %v", err)
	}

	if _, err := b.CatchUp(context.Background()); err != nil {
		t.Fatalf("catch-up: %v", err)
	}
	if lq.count() != 1 {
		t.Fatalf("catch-up published %d messages, want 1 (re-trigger)", lq.count())
	}
	j, err := store.Get("plane-run_task-sub-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("status %q, want ready after re-trigger", j.Status)
	}
	if j.Title == "old run" {
		t.Errorf("refresh did not replace the spec")
	}

	// ready reads as in flight: no second publish
	if _, err := b.CatchUp(context.Background()); err != nil {
		t.Fatalf("catch-up: %v", err)
	}
	if lq.count() != 1 {
		t.Errorf("second catch-up published again (now %d), want 1", lq.count())
	}
}

// TestRunTaskPublishFailureRetriggers: a queue publish failure settles
// the entry failed (not ready — a ready entry would read as in flight
// and never re-run); once the publisher is healthy, the catch-up
// re-triggers it.
func TestRunTaskPublishFailureRetriggers(t *testing.T) {
	b, f, store, lq := newRunBridge(t)
	f.setItem("proj-1", "sub-1", "Sub task", "st-ready", "epic-1", 2, "lbl-exec")
	lq.mu.Lock()
	lq.err = errors.New("broker down")
	lq.mu.Unlock()

	body := eventBody("sub-1", "proj-1", "nathan@x", "state")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()

	j, err := store.Get("plane-run_task-sub-1")
	if err != nil {
		t.Fatalf("run job not stored: %v", err)
	}
	if j.Status != agentjob.Failed || !strings.Contains(j.Error, "queue publish failed") {
		t.Errorf("job %s %q, want failed with a publish error", j.Status, j.Error)
	}
	if f.itemState("proj-1", "sub-1") != "st-ready" {
		t.Errorf("card state %q, want still Ready (placement succeeded)", f.itemState("proj-1", "sub-1"))
	}

	lq.mu.Lock()
	lq.err = nil
	lq.mu.Unlock()
	if _, err := b.CatchUp(context.Background()); err != nil {
		t.Fatalf("catch-up: %v", err)
	}
	if lq.count() != 1 {
		t.Fatalf("re-trigger published %d messages, want 1", lq.count())
	}
	j, err = store.Get("plane-run_task-sub-1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("status %q, want ready after re-trigger", j.Status)
	}
}

// TestFitCommentSkippedOnProblems: a missing models file never blocks or
// fails the queue — the job goes in, the comment is dropped.
func TestFitCommentSkippedOnProblems(t *testing.T) {
	b, f, store, _ := newBridge(t, "jarvis-bot@x")
	b.cfg.ModelsFile = filepath.Join(t.TempDir(), "missing.yaml")
	b.cfg.FitSource = fixedReadings{fit.Readings{FreeVRAMGB: 10, FreeRAMGB: 100}}

	f.setItem("proj-1", "wi-1", "Ship the widget", "st-backlog", "", 7, "lbl-epic", "lbl-model")
	body := eventBody("wi-1", "proj-1", "nathan@x", "labels")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()

	if _, err := store.Get("plane-plan_epic-wi-1"); err != nil {
		t.Fatalf("planning job not queued despite missing models file: %v", err)
	}
	if cs := f.Comments(); len(cs) != 0 {
		t.Errorf("missing models file still posted %d comments", len(cs))
	}
}

// TestCatchUpCoversAllWatchedProjects verifies the multi-project behavior:
// one project per epic means the catch-up must sweep every watched
// project, and job titles carry the project's own identifier.
func TestCatchUpCoversAllWatchedProjects(t *testing.T) {
	b, f, store, _ := newBridge(t, "jarvis-bot@x")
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
		t.Fatalf("CatchUp queued %d jobs, want 2 (one per project)", n)
	}
	jobA, err := store.Get("plane-plan_epic-epic-a")
	if err != nil {
		t.Fatalf("missing job for proj-1 item: %v", err)
	}
	if !strings.Contains(jobA.Title, "AAB-1") {
		t.Errorf("job title = %q, want AAB-1 in it", jobA.Title)
	}
	jobB, err := store.Get("plane-plan_epic-epic-b")
	if err != nil {
		t.Fatalf("missing job for proj-2 item: %v", err)
	}
	if !strings.Contains(jobB.Title, "T2I-1") {
		t.Errorf("job title = %q, want T2I-1 in it", jobB.Title)
	}
	var instB map[string]any
	if err := json.Unmarshal([]byte(jobB.Instructions), &instB); err != nil {
		t.Fatalf("job instructions are not JSON: %v", err)
	}
	board, _ := instB["board"].(map[string]any)
	if board["project"] != "T2I" {
		t.Errorf("instructions board.project = %v, want T2I", board["project"])
	}
}

// FakePlanQueue is a PlanQueuePublisher for tests: it records what the
// bridge tried to publish and plays back a fixed outcome.
type FakePlanQueue struct {
	mu        sync.Mutex
	Published []queue.Message
	Behind    int
	Err       error
}

func (q *FakePlanQueue) PublishPlan(_ context.Context, m queue.Message) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.Err != nil {
		return 0, q.Err
	}
	q.Published = append(q.Published, m)
	return q.Behind, nil
}

func (q *FakePlanQueue) published() []queue.Message {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]queue.Message(nil), q.Published...)
}

// TestPlanJobPublishesToFrontOfBackgroundQueue covers B1: the planning
// job is published at the front of the background queue with the plan
// priority, the epic moves to Planning, and the epic gets a queue-
// position comment. A redelivered webhook re-runs none of it.
func TestPlanJobPublishesToFrontOfBackgroundQueue(t *testing.T) {
	b, f, store, _ := newBridge(t, "jarvis-bot@x")
	fq := &FakePlanQueue{Behind: 2}
	b.cfg.PlanQueue = fq

	f.setItem("proj-1", "wi-1", "Ship the widget", "st-backlog", "", 7, "lbl-epic", "lbl-model")
	body := eventBody("wi-1", "proj-1", "nathan@x", "labels")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()

	// the store job, with the effort defaulting to high
	job, err := store.Get("plane-plan_epic-wi-1")
	if err != nil {
		t.Fatalf("planning job not queued: %v", err)
	}
	var inst map[string]any
	if err := json.Unmarshal([]byte(job.Instructions), &inst); err != nil {
		t.Fatalf("instructions not JSON: %v", err)
	}
	if inst["model_id"] != "opus" || inst["effort"] != "high" {
		t.Errorf("instructions model_id/effort = %v/%v, want opus/high", inst["model_id"], inst["effort"])
	}

	// one publish, with the shape the worker's ingest path expects
	pubs := fq.published()
	if len(pubs) != 1 {
		t.Fatalf("queue publishes = %d, want 1: %+v", len(pubs), pubs)
	}
	m := pubs[0]
	if m.ID != job.ID || m.Type != queue.BackgroundQueue || m.Priority != queue.PlanEpicPriority {
		t.Errorf("published id/type/priority = %s/%s/%d, want %s/%s/%d",
			m.ID, m.Type, m.Priority, job.ID, queue.BackgroundQueue, queue.PlanEpicPriority)
	}
	if m.Kind != queue.KindAgent || m.Class != agentjob.ClassBackground {
		t.Errorf("published kind/class = %s/%s, want %s/%s", m.Kind, m.Class, queue.KindAgent, agentjob.ClassBackground)
	}
	if m.ReasoningEffort != queue.EffortHigh {
		t.Errorf("published reasoning_effort = %q, want %s", m.ReasoningEffort, queue.EffortHigh)
	}
	if !strings.Contains(m.Title, "plan epic AAB-7") {
		t.Errorf("published title = %q, want it to name the epic", m.Title)
	}

	// the epic moved to Planning
	moves := f.StateMoves()
	if len(moves) != 1 || moves[0].item != "wi-1" || moves[0].state != "st-planning" {
		t.Errorf("state moves = %+v, want wi-1 -> st-planning", moves)
	}

	// the position comment (no models file, so no fit comment alongside)
	cs := f.Comments()
	if len(cs) != 1 {
		t.Fatalf("comments = %d, want 1: %+v", len(cs), cs)
	}
	if !strings.Contains(cs[0].html, "front of the background queue") {
		t.Errorf("position comment missing the queue: %s", cs[0].html)
	}
	if !strings.Contains(cs[0].html, "2 jobs behind") {
		t.Errorf("position comment missing the count: %s", cs[0].html)
	}

	// a redelivered webhook re-runs nothing
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("replayed webhook: status %d, want 200", code)
	}
	b.Wait()
	if n := len(fq.published()); n != 1 {
		t.Errorf("queue publishes after replay = %d, want 1 (idempotent)", n)
	}
	if n := len(f.StateMoves()); n != 1 {
		t.Errorf("state moves after replay = %d, want 1 (idempotent)", n)
	}
	if n := len(f.Comments()); n != 1 {
		t.Errorf("comments after replay = %d, want 1 (idempotent)", n)
	}
}

// TestPlanJobEffortLabel covers B1's effort: label — effort:low rides
// into the job, and an unknown value falls back to the PLAN.md default
// (high) instead of reaching the model.
func TestPlanJobEffortLabel(t *testing.T) {
	b, f, store, _ := newBridge(t, "jarvis-bot@x")
	fq := &FakePlanQueue{}
	b.cfg.PlanQueue = fq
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
		"plane-plan_epic-wi-low":   queue.EffortLow,
		"plane-plan_epic-wi-weird": queue.EffortHigh,
	}
	for id, want := range wantEffort {
		job, err := store.Get(id)
		if err != nil {
			t.Fatalf("missing job %s: %v", id, err)
		}
		var inst map[string]any
		if err := json.Unmarshal([]byte(job.Instructions), &inst); err != nil {
			t.Fatalf("instructions not JSON: %v", err)
		}
		if inst["effort"] != want {
			t.Errorf("%s instructions effort = %v, want %s", id, inst["effort"], want)
		}
	}
	got := map[string]string{}
	for _, m := range fq.published() {
		got[m.ID] = m.ReasoningEffort
	}
	for id, want := range wantEffort {
		if got[id] != want {
			t.Errorf("published %s reasoning_effort = %q, want %s", id, got[id], want)
		}
	}
}

// TestPlanJobPublishFailureFallsBackToStore covers B1's broker-down
// path: the queue publish fails, the job still lands in the store, the
// epic still moves to Planning, and no position comment is posted (the
// job is not actually in the queue).
func TestPlanJobPublishFailureFallsBackToStore(t *testing.T) {
	b, f, store, _ := newBridge(t, "jarvis-bot@x")
	b.cfg.PlanQueue = &FakePlanQueue{Err: errors.New("broker down")}

	f.setItem("proj-1", "wi-1", "Ship the widget", "st-backlog", "", 7, "lbl-epic", "lbl-model")
	body := eventBody("wi-1", "proj-1", "nathan@x", "labels")
	if code := postWebhook(t, b, body, sign("s3cret", body)); code != http.StatusOK {
		t.Fatalf("webhook: status %d, want 200", code)
	}
	b.Wait()

	if _, err := store.Get("plane-plan_epic-wi-1"); err != nil {
		t.Fatalf("planning job missing from store: %v", err)
	}
	if moves := f.StateMoves(); len(moves) != 1 || moves[0].state != "st-planning" {
		t.Errorf("state moves = %+v, want wi-1 -> st-planning", moves)
	}
	if cs := f.Comments(); len(cs) != 0 {
		t.Errorf("failed publish still posted %d comments, want 0", len(cs))
	}
}

// TestInstructionsDescription: the plan job's contract carries the epic's
// description as plain text (the B3 plan prompt reads it).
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
// review) to Ready and queues a run_task job for each. Cards Nathan has
// moved on and children of other epics are left alone.
func TestApprovalMovesSubItemsToReady(t *testing.T) {
	b, f, store, dir := newBridge(t, "jarvis-bot@x")
	modelsFile := filepath.Join(dir, "models.yaml")
	writeTestRegistry(t, modelsFile, "opus", 20, 80)
	b.cfg.ModelsFile = modelsFile
	b.cfg.FitSource = fixedReadings{fit.Readings{FreeVRAMGB: 10, FreeRAMGB: 100}}
	lq := &fakeLocationQueue{}
	b.cfg.LocationQueue = lq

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
		t.Fatalf("CheckItem queued %d jobs, want 2 (one run_task per approved sub-item)", n)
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
	for _, id := range []string{"plane-run_task-sub-1", "plane-run_task-sub-2"} {
		if _, err := store.Get(id); err != nil {
			t.Errorf("missing run_task job %s: %v", id, err)
		}
	}
	if _, err := store.Get("plane-run_task-sub-3"); err == nil {
		t.Error("in-progress sub-item must not queue a run_task job")
	}

	// A re-delivered check moves and queues nothing (idempotent).
	n, err = b.CheckItem(context.Background(), "proj-1", "epic-1")
	if err != nil {
		t.Fatalf("second CheckItem: %v", err)
	}
	if n != 0 {
		t.Errorf("second CheckItem queued %d jobs, want 0", n)
	}
}

// TestReplanQueuesJobWithComments covers B5's re-plan path: an epic with a
// delivered plan (the plan-page: line) moved back to Planning queues a
// replan_epic job carrying the human comments as feedback — the bot's own
// comments are filtered out by member id.
func TestReplanQueuesJobWithComments(t *testing.T) {
	b, f, store, _ := newBridge(t, "jarvis-bot@x")
	fq := &FakePlanQueue{}
	b.cfg.PlanQueue = fq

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
		t.Fatalf("CheckItem queued %d jobs, want 1 (the re-plan)", n)
	}
	job, err := store.Get("plane-replan_epic-epic-1")
	if err != nil {
		t.Fatalf("re-plan job not queued: %v", err)
	}
	var inst map[string]any
	if err := json.Unmarshal([]byte(job.Instructions), &inst); err != nil {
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

	// The re-plan publishes to the front of the background queue, as a
	// first plan does, and gets its position comment.
	pubs := fq.published()
	if len(pubs) != 1 {
		t.Fatalf("queue publishes = %d, want 1: %+v", len(pubs), pubs)
	}
	if pubs[0].ID != job.ID || pubs[0].Priority != queue.PlanEpicPriority || pubs[0].Kind != queue.KindAgent {
		t.Errorf("published id/priority/kind = %s/%d/%s, want %s/%d/%s",
			pubs[0].ID, pubs[0].Priority, pubs[0].Kind, job.ID, queue.PlanEpicPriority, queue.KindAgent)
	}
	if cs := f.Comments(); len(cs) != 4 {
		t.Errorf("comments = %d, want 4 (3 + the position note)", len(cs))
	}
	// The epic stays in Planning — the delivery moves it to Plan review.
	if got := f.itemState("proj-1", "epic-1"); got != "st-planning" {
		t.Errorf("epic state = %s, want st-planning", got)
	}

	// A re-delivered check while the re-plan is in flight queues nothing.
	if _, err := store.Claim("plane-replan_epic-epic-1", "r1", "worker"); err != nil {
		t.Fatalf("claim: %v", err)
	}
	first := job.Instructions
	n, err = b.CheckItem(context.Background(), "proj-1", "epic-1")
	if err != nil {
		t.Fatalf("second CheckItem: %v", err)
	}
	if n != 0 {
		t.Errorf("second CheckItem queued %d jobs, want 0 (re-plan in flight)", n)
	}
	if len(fq.published()) != 1 {
		t.Errorf("queue publishes = %d, want 1 (idempotent)", len(fq.published()))
	}
	again, err := store.Get("plane-replan_epic-epic-1")
	if err != nil {
		t.Fatal(err)
	}
	if again.Instructions != first {
		t.Error("in-flight re-plan's instructions changed")
	}
}

// TestReplanWithoutPlanMarkerNoop: an epic in Planning without a delivered
// plan (its first plan is in flight) is not re-planned.
func TestReplanWithoutPlanMarkerNoop(t *testing.T) {
	b, f, store, _ := newBridge(t, "jarvis-bot@x")
	f.setItem("proj-1", "epic-1", "Toy epic", "st-planning", "", 1, "lbl-epic", "lbl-model")
	f.addComment("proj-1", "epic-1", "<p>feedback</p>", fakeAdminMemberID)

	n, err := b.CheckItem(context.Background(), "proj-1", "epic-1")
	if err != nil {
		t.Fatalf("CheckItem: %v", err)
	}
	if n != 0 {
		t.Fatalf("CheckItem queued %d jobs, want 0 (no delivered plan)", n)
	}
	for _, id := range []string{"plane-replan_epic-epic-1", "plane-plan_epic-epic-1"} {
		if _, err := store.Get(id); err == nil {
			t.Errorf("job %s should not exist", id)
		}
	}
}

// TestReplanRepeatedAfterFinished covers the second round of feedback: a
// finished re-plan is refreshed in place — new instructions (the new
// comments), back to ready, published to the front again.
func TestReplanRepeatedAfterFinished(t *testing.T) {
	b, f, store, _ := newBridge(t, "jarvis-bot@x")
	fq := &FakePlanQueue{}
	b.cfg.PlanQueue = fq

	f.setItem("proj-1", "epic-1", "Toy epic", "st-review", "", 1, "lbl-epic", "lbl-model")
	f.setDesc("proj-1", "epic-1", "<p>Build a toy.</p>\n<p>plan-page: http://plane/p/1</p>")
	f.addComment("proj-1", "epic-1", "<p>Split task one in two.</p>", fakeAdminMemberID)
	f.setState("proj-1", "epic-1", "st-planning")
	if n, err := b.CheckItem(context.Background(), "proj-1", "epic-1"); err != nil || n != 1 {
		t.Fatalf("first CheckItem: n=%d err=%v, want 1", n, err)
	}

	// The re-plan finishes; Nathan leaves a second round of feedback and
	// the epic is still in Planning (the new plan has not delivered yet).
	j, err := store.Get("plane-replan_epic-epic-1")
	if err != nil {
		t.Fatal(err)
	}
	j.State.Status = agentjob.Done
	j.State.FinishedAt = "2026-11-02T00:00:00Z"
	if err := store.SetStatus("plane-replan_epic-epic-1", j.State); err != nil {
		t.Fatal(err)
	}
	f.addComment("proj-1", "epic-1", "<p>Still too coarse — one task per file.</p>", fakeAdminMemberID)

	n, err := b.CheckItem(context.Background(), "proj-1", "epic-1")
	if err != nil {
		t.Fatalf("second CheckItem: %v", err)
	}
	if n != 1 {
		t.Fatalf("second CheckItem queued %d jobs, want 1 (the refreshed re-plan)", n)
	}
	j, err = store.Get("plane-replan_epic-epic-1")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("job status = %s, want ready", j.Status)
	}
	var inst map[string]any
	if err := json.Unmarshal([]byte(j.Instructions), &inst); err != nil {
		t.Fatalf("instructions not JSON: %v", err)
	}
	comments, _ := inst["comments"].([]any)
	if len(comments) != 2 {
		t.Fatalf("refreshed comments = %v, want both rounds of feedback", comments)
	}
	if comments[0] != "Split task one in two." || comments[1] != "Still too coarse — one task per file." {
		t.Errorf("refreshed comments = %v, want both, oldest first", comments)
	}
	if len(fq.published()) != 2 {
		t.Errorf("queue publishes = %d, want 2 (the refresh re-publishes)", len(fq.published()))
	}
}

// TestPlanningByLaterAssignee: a card assigned to a human and a model bot
// plans with the bot even when the human is listed first. Only the first
// assignee used to be read, so BWT-1 sat in Planning (2026-11-20).
func TestPlanningByLaterAssignee(t *testing.T) {
	b, f, store, dir := newBridge(t, "jarvis-bot@x")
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
	if _, err := store.Get("plane-plan_epic-wi-plan"); err != nil {
		t.Fatalf("the bot assignee (listed second) did not queue the plan: %v", err)
	}
}

// TestPlanningWithoutBotAssigneeExplains: a Planning card with no model
// bot assigned is not planned, and the card says why — once, not on every
// catch-up.
func TestPlanningWithoutBotAssigneeExplains(t *testing.T) {
	b, f, store, _ := newBridge(t, "jarvis-bot@x")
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
	if _, err := store.Get("plane-plan_epic-wi-plan"); err == nil {
		t.Fatal("a card with no bot assignee was queued")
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

// TestPlanningFailedJobExplains: a card whose plan job failed says so
// instead of sitting in Planning with no sign why.
func TestPlanningFailedJobExplains(t *testing.T) {
	b, f, store, dir := newBridge(t, "jarvis-bot@x")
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

	if _, err := b.CatchUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := store.SetStatus("plane-plan_epic-wi-plan", agentjob.State{Status: agentjob.Failed}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.CatchUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range f.Comments() {
		if c.item == "wi-plan" && strings.Contains(c.html, "jarvis-jobs requeue plane-plan_epic-wi-plan") {
			found = true
		}
	}
	if !found {
		t.Error("no comment explaining the failed plan job")
	}
}

// TestRunTaskUnlabeledUsesDefaultSplitExecutor: a Ready sub-item with no
// model: label runs on the registry's default_split_executor (the owner
// knob) instead of Blocking.
func TestRunTaskUnlabeledUsesDefaultSplitExecutor(t *testing.T) {
	b, f, store, lq := newRunBridge(t)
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
		t.Fatalf("card state %q, want st-ready (queued, not blocked)", got)
	}
	if lq.count() != 1 {
		t.Fatalf("location queue published %d messages, want 1", lq.count())
	}
	j, err := store.Get("plane-run_task-sub-1")
	if err != nil {
		t.Fatalf("run job not stored: %v", err)
	}
	if !strings.Contains(j.Instructions, "model:opus") {
		t.Errorf("instructions missing the default split executor label:\n%s", j.Instructions)
	}
}
