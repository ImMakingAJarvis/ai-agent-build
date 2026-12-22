package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// planMultipart builds a multipart form body for POST /api/plans.
func planMultipart(t *testing.T, file, content, title, class, priority string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, err := w.CreateFormFile("file", file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	for _, field := range []struct{ key, value string }{
		{"title", title}, {"class", class}, {"priority", priority},
	} {
		if field.value == "" {
			continue
		}
		if err := w.WriteField(field.key, field.value); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, w.FormDataContentType()
}

// uploadPlan POSTs a plan file to /api/plans through the route table.
func uploadPlan(t *testing.T, s *Server, file, content, title, class, priority string) *httptest.ResponseRecorder {
	t.Helper()
	body, ct := planMultipart(t, file, content, title, class, priority)
	req := httptest.NewRequest("POST", "/api/plans", body)
	req.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	return w
}

// planStub stands in for the bus (Server.planEvents): it records what an
// upload published so the shapes can be checked without a broker. The
// fail* fields make one half fail, as a dead broker or a refused queue
// would.
type planStub struct {
	epics    []queue.LoopEvent
	plans    []queue.Message
	failEpic string
	failPlan string
}

func (p *planStub) PublishEpic(_ context.Context, ev queue.LoopEvent) error {
	if p.failEpic != "" {
		return errors.New(p.failEpic)
	}
	p.epics = append(p.epics, ev)
	return nil
}

func (p *planStub) PublishPlan(_ context.Context, m queue.Message) error {
	if p.failPlan != "" {
		return errors.New(p.failPlan)
	}
	p.plans = append(p.plans, m)
	return nil
}

// newPlanServer is a test server with the upload's event seam stubbed, so
// the happy path runs with no broker.
func newPlanServer(t *testing.T) (*Server, *planStub) {
	t.Helper()
	s := newTestServer(t)
	st := &planStub{}
	s.planEvents = st
	return s, st
}

func TestPlanUploadCreatesFileAndJob(t *testing.T) {
	s, bus := newPlanServer(t)

	w := uploadPlan(t, s, "my plan.md", "# do the thing\n- a\n- b\n", "", "", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var resp planUploadResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response: %v (%s)", err, w.Body.String())
	}
	if !planIDRe.MatchString(resp.ID) {
		t.Fatalf("plan id = %q", resp.ID)
	}
	if !strings.HasPrefix(resp.Title, "my plan") {
		t.Fatalf("title = %q", resp.Title)
	}
	if resp.JobStatus != agentjob.Ready {
		t.Fatalf("job status = %q, want ready", resp.JobStatus)
	}

	// The file is stored under <dataDir>/plans/<id>/ with the sanitized name.
	wantPath := filepath.Join(agentjob.DataDir(), "plans", resp.ID, "my-plan.md")
	if resp.Path != wantPath {
		t.Fatalf("path = %q, want %q", resp.Path, wantPath)
	}
	got, err := os.ReadFile(resp.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "# do the thing\n- a\n- b\n" {
		t.Fatalf("file content = %q", got)
	}

	// The plan job is the planning run: its instructions are the
	// planworker.Job JSON the worker's plan handler parses (pf-5 — no LLM
	// round files the plan any more).
	st, err := s.openAgentJobStore()
	if err != nil {
		t.Fatal(err)
	}
	j, err := st.Get(resp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Title != "Plan: my plan.md" {
		t.Fatalf("job title = %q", j.Title)
	}
	if j.Class != agentjob.ClassBuild || j.Priority != planDefaultPriority || j.Source != "plan" {
		t.Fatalf("class/priority/source = %q/%d/%q", j.Class, j.Priority, j.Source)
	}
	pj, err := planworker.Parse(j.Instructions)
	if err != nil {
		t.Fatalf("instructions do not parse as a plan job: %v\n%s", err, j.Instructions)
	}
	if pj.Trigger != planworker.TriggerPlan {
		t.Errorf("trigger = %q, want %q", pj.Trigger, planworker.TriggerPlan)
	}
	if pj.StoreID != resp.ID || pj.EpicJob != resp.EpicID {
		t.Errorf("store_id/epic_job = %q/%q, want %q/%q", pj.StoreID, pj.EpicJob, resp.ID, resp.EpicID)
	}
	if pj.ModelID != resp.Planner || pj.ModelID == "" {
		t.Errorf("model_id = %q, want the settings planner %q", pj.ModelID, resp.Planner)
	}
	if pj.Item.Name != "my plan.md" || !strings.Contains(pj.Item.Description, "do the thing") {
		t.Errorf("epic item = %+v, want the title and the plan's text", pj.Item)
	}
	if strings.Contains(j.Instructions, "plane-epic create") {
		t.Error("plan job still carries the LLM filing recipe")
	}

	// The epic record: filed, tagged, and held so the runner never claims
	// it — it is the plan's parent and the mirror's key, not work.
	epic, err := st.Get(resp.EpicID)
	if err != nil {
		t.Fatalf("epic record: %v", err)
	}
	if epic.Title != "Epic: my plan.md" {
		t.Errorf("epic title = %q", epic.Title)
	}
	if epic.Status != agentjob.Parked || !epic.Held {
		t.Errorf("epic status = %q held=%v, want parked and held", epic.Status, epic.Held)
	}
	if !slices.Contains(epic.Tags, agentjob.TagEpicRecord) {
		t.Errorf("epic tags = %v, want %q among them", epic.Tags, agentjob.TagEpicRecord)
	}
	if !strings.Contains(epic.Instructions, resp.Path) {
		t.Errorf("epic instructions lack the plan path:\n%s", epic.Instructions)
	}

	// One event for the epic record (the listener turns it into the Plane
	// project and epic item) and the plan job on the plan queue.
	if len(bus.epics) != 1 {
		t.Fatalf("published %d epic events, want 1", len(bus.epics))
	}
	ev := bus.epics[0]
	if ev.Type != queue.EvTaskSubmitted || ev.JobID != resp.EpicID {
		t.Errorf("event = %s/%s, want %s/%s", ev.Type, ev.JobID, queue.EvTaskSubmitted, resp.EpicID)
	}
	var p queue.TaskPayload
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		t.Fatalf("epic payload: %v (%s)", err, ev.Payload)
	}
	if !p.EpicRecord {
		t.Error("epic payload is not flagged epic_record")
	}
	if p.Project == nil || p.Project.Name != "my plan.md" {
		t.Errorf("epic payload project = %+v, want the plan's name", p.Project)
	}
	if !strings.Contains(p.Summary, "do the thing") {
		t.Errorf("epic payload summary is not the plan text: %q", p.Summary)
	}
	if len(bus.plans) != 1 {
		t.Fatalf("published %d plan jobs, want 1", len(bus.plans))
	}
	if bus.plans[0].ID != resp.ID || bus.plans[0].Kind != queue.KindAgent {
		t.Errorf("plan message = %s/%s, want %s/%s", bus.plans[0].ID, bus.plans[0].Kind, resp.ID, queue.KindAgent)
	}
	if bus.plans[0].Instructions != j.Instructions {
		t.Error("the queued plan job is not the ingested one")
	}
}

// TestPlanUploadUsesDefaultPlanner is the pf-3 card's test, carried onto
// pf-5's planworker job: with the plan-flow settings' default planner set
// to claude-sonnet-5-5 the plan job's model is that planner (never the
// hardcoded local bot), and both the planworker effort and the job's
// reasoning effort come from PlannerEffort.
func TestPlanUploadUsesDefaultPlanner(t *testing.T) {
	s, _ := newPlanServer(t)

	cfg := settings.Default()
	cfg.DefaultPlanner = "claude-sonnet-5-5"
	cfg.PlannerEffort = "low"
	if err := settings.Save(s.settingsPath, cfg); err != nil {
		t.Fatal(err)
	}

	w := uploadPlan(t, s, "plan.md", "x", "", "", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var resp planUploadResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	st, _ := s.openAgentJobStore()
	j, err := st.Get(resp.ID)
	if err != nil {
		t.Fatal(err)
	}
	pj, err := planworker.Parse(j.Instructions)
	if err != nil {
		t.Fatalf("instructions do not parse as a plan job: %v", err)
	}
	if pj.ModelID != "claude-sonnet-5-5" {
		t.Errorf("model_id = %q, want claude-sonnet-5-5 (DefaultPlanner)", pj.ModelID)
	}
	if pj.Effort != "low" {
		t.Errorf("planworker effort = %q, want low (PlannerEffort)", pj.Effort)
	}
	if strings.Contains(j.Instructions, "jarvis-bot2") {
		t.Errorf("plan job still names jarvis-bot2:\n%s", j.Instructions)
	}
	if j.ReasoningEffort != "low" {
		t.Fatalf("reasoning effort = %q, want low (PlannerEffort)", j.ReasoningEffort)
	}
}

// TestPlanUploadPlannerFallback: an unset default planner falls back to
// the settings default, never to an empty model.
func TestPlanUploadPlannerFallback(t *testing.T) {
	s, _ := newPlanServer(t)

	cfg := settings.Default()
	cfg.DefaultPlanner = ""
	if err := settings.Save(s.settingsPath, cfg); err != nil {
		t.Fatal(err)
	}

	w := uploadPlan(t, s, "plan.md", "x", "", "", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var resp planUploadResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	st, _ := s.openAgentJobStore()
	j, err := st.Get(resp.ID)
	if err != nil {
		t.Fatal(err)
	}
	pj, err := planworker.Parse(j.Instructions)
	if err != nil {
		t.Fatalf("instructions do not parse as a plan job: %v", err)
	}
	if want := settings.Default().DefaultPlanner; pj.ModelID != want {
		t.Errorf("model_id = %q, want the settings default %q", pj.ModelID, want)
	}
}

func TestPlanUploadOptions(t *testing.T) {
	s, _ := newPlanServer(t)

	w := uploadPlan(t, s, "plan.txt", "x", "My Plan", agentjob.ClassFix, "5")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var resp planUploadResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	st, _ := s.openAgentJobStore()
	j, err := st.Get(resp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Title != "Plan: My Plan" {
		t.Fatalf("title = %q", j.Title)
	}
	if j.Class != agentjob.ClassFix || j.Priority != 5 {
		t.Fatalf("class/priority = %q/%d", j.Class, j.Priority)
	}
}

func TestPlanUploadRejections(t *testing.T) {
	s := newTestServer(t)

	// No file field at all.
	body, ct := planMultipart(t, "", "content", "", "", "")
	req := httptest.NewRequest("POST", "/api/plans", body)
	req.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("no file: status = %d", w.Code)
	}

	// Bad class and bad priority.
	if w := uploadPlan(t, s, "p.md", "x", "", "bogus", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad class: status = %d", w.Code)
	}
	if w := uploadPlan(t, s, "p.md", "x", "", "", "-3"); w.Code != http.StatusBadRequest {
		t.Fatalf("negative priority: status = %d", w.Code)
	}

	// Oversized file (past the 20 MB cap): rejected with the cap's
	// message, no job and no file left behind.
	big := strings.Repeat("x", int(maxPlanBytes)+1)
	if w := uploadPlan(t, s, "big.md", big, "", "", ""); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized: status = %d, body %s", w.Code, w.Body.String())
	} else if !strings.Contains(w.Body.String(), "plan file exceeds the 20 MB limit") {
		t.Fatalf("oversized body = %q", w.Body.String())
	}
	entries, _ := os.ReadDir(filepath.Join(agentjob.DataDir(), "plans"))
	if len(entries) != 0 {
		t.Fatalf("plans dir left %d entries after 413", len(entries))
	}
}

// TestUploadPlanHandlerOK pins the extraction: a small plan uploaded
// through the HTTP handler still produces the same file, the same jobs on
// the store and the same two events as before uploadPlan was split out of
// handlePlanUpload.
func TestUploadPlanHandlerOK(t *testing.T) {
	s, bus := newPlanServer(t)

	w := uploadPlan(t, s, "extract check.md", "# extracted\n- step one\n", "Extract Check", "", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var resp planUploadResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !planIDRe.MatchString(resp.ID) {
		t.Fatalf("plan id = %q", resp.ID)
	}
	if resp.Title != "Extract Check" || resp.File != "extract-check.md" {
		t.Fatalf("title/file = %q/%q", resp.Title, resp.File)
	}
	if resp.Size != int64(len("# extracted\n- step one\n")) {
		t.Fatalf("size = %d", resp.Size)
	}

	// The same file on disk: <dataDir>/plans/<id>/<sanitized name>.
	wantPath := filepath.Join(agentjob.DataDir(), "plans", resp.ID, "extract-check.md")
	if resp.Path != wantPath {
		t.Fatalf("path = %q, want %q", resp.Path, wantPath)
	}
	got, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "# extracted\n- step one\n" {
		t.Fatalf("file content = %q", got)
	}

	// The same jobs: the plan job ready and stamped with the uploader,
	// the epic record parked, held and tagged.
	st, err := s.openAgentJobStore()
	if err != nil {
		t.Fatal(err)
	}
	j, err := st.Get(resp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Title != "Plan: Extract Check" || j.Status != agentjob.Ready {
		t.Fatalf("plan job = %+v", j)
	}
	if j.Owner == "" {
		t.Error("plan job has no uploader stamp")
	}
	epic, err := st.Get(resp.EpicID)
	if err != nil {
		t.Fatal(err)
	}
	if epic.Status != agentjob.Parked || !epic.Held || !slices.Contains(epic.Tags, agentjob.TagEpicRecord) {
		t.Fatalf("epic record = %+v", epic)
	}

	// The same two events on the bus: the epic record's task.submitted
	// and the plan job on the plan queue.
	if len(bus.epics) != 1 || bus.epics[0].JobID != resp.EpicID {
		t.Fatalf("epic events = %+v", bus.epics)
	}
	if len(bus.plans) != 1 || bus.plans[0].ID != resp.ID {
		t.Fatalf("plan messages = %+v", bus.plans)
	}
}

// TestUploadPlanCapIsMaxPlanBytes pins the cap the upload shares:
// maxPlanBytes (20 MB) is its single source, checked once inside
// uploadPlan. A ~70 KB plan — the size the MCP plan_upload tool will
// refuse on its own (docs/work-board/jobs-mcp-plan.md, jmc-6 corrected:
// the tool's 60 KB limit is not the endpoint's file cap) — is well under
// it and uploads through the handler; an over-cap body is rejected by
// the extracted method with the handler's existing message.
func TestUploadPlanCapIsMaxPlanBytes(t *testing.T) {
	s, _ := newPlanServer(t)

	// ~70 KB through the handler: under the cap, uploads fine.
	w := uploadPlan(t, s, "seventy.md", strings.Repeat("x", 70*1024), "", "", "")
	if w.Code != http.StatusOK {
		t.Fatalf("70 KB upload: status = %d, body %s", w.Code, w.Body.String())
	}

	// Over the cap: the method reports the same 413 text the handler prints.
	_, err := s.uploadPlan(context.Background(), "", "big.md",
		[]byte(strings.Repeat("x", int(maxPlanBytes)+1)), "T", agentjob.ClassBuild, planDefaultPriority)
	var pe *planUploadError
	if !errors.As(err, &pe) {
		t.Fatalf("over-cap upload: err = %v", err)
	}
	if pe.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", pe.Status)
	}
	if pe.Msg != "plan file exceeds the 20 MB limit" {
		t.Fatalf("message = %q", pe.Msg)
	}
}

func TestPlanList(t *testing.T) {
	s, _ := newPlanServer(t)

	// Empty store: JSON is [], HTML is the empty state.
	req := httptest.NewRequest("GET", "/api/plans", nil)
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "[]") {
		t.Fatalf("empty list: status = %d, body %s", w.Code, w.Body.String())
	}

	first := uploadPlan(t, s, "alpha plan.md", "one", "", "", "")
	second := uploadPlan(t, s, "beta plan.txt", "two", "Beta", "", "")
	if first.Code != http.StatusOK || second.Code != http.StatusOK {
		t.Fatalf("uploads: %d, %d", first.Code, second.Code)
	}
	type idOnly struct {
		ID string `json:"id"`
	}
	var firstResp, secondResp idOnly
	json.Unmarshal(first.Body.Bytes(), &firstResp)
	json.Unmarshal(second.Body.Bytes(), &secondResp)

	req = httptest.NewRequest("GET", "/api/plans", nil)
	w = httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	var plans []planInfo
	if err := json.Unmarshal(w.Body.Bytes(), &plans); err != nil {
		t.Fatalf("list: %v (%s)", err, w.Body.String())
	}
	if len(plans) != 2 {
		t.Fatalf("plans = %d, want 2", len(plans))
	}
	// Newest first.
	if plans[0].ID != secondResp.ID || plans[1].ID != firstResp.ID {
		t.Fatalf("order = [%s %s], want [%s %s]", plans[0].ID, plans[1].ID, secondResp.ID, firstResp.ID)
	}
	if plans[0].Title != "Beta" || plans[0].JobStatus != agentjob.Ready || plans[0].File != "beta-plan.txt" {
		t.Fatalf("first plan = %+v", plans[0])
	}
	if plans[1].File != "alpha-plan.md" || plans[1].UploadedAt == "" {
		t.Fatalf("second plan = %+v", plans[1])
	}
	// UploadedAt is RFC3339 UTC so the page can render it in the viewer's
	// timezone (standing rule: never raw UTC) — the same wire format the
	// queue endpoints emit.
	if _, err := time.Parse(time.RFC3339, plans[1].UploadedAt); err != nil {
		t.Errorf("UploadedAt %q is not RFC3339: %v", plans[1].UploadedAt, err)
	}

	// The HTML fragment renders both titles.
	req = httptest.NewRequest("GET", "/html/plans-section", nil)
	w = httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("html: status = %d", w.Code)
	}
	for _, want := range []string{"Beta", "alpha-plan.md"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("html lacks %q:\n%s", want, w.Body.String())
		}
	}
	// The Uploaded column is a data-ts span that qLocaliseTimes() rewrites to
	// the viewer's timezone; it carries the RFC3339 value, never a raw
	// server-formatted "2006-01-02 15:04" string.
	body := w.Body.String()
	if !strings.Contains(body, `data-ts="`+plans[1].UploadedAt+`"`) {
		t.Errorf("html Uploaded column lacks a data-ts span with the RFC3339 value %q:\n%s", plans[1].UploadedAt, body)
	}
	if !strings.Contains(body, `title="`+plans[1].UploadedAt+`"`) {
		t.Errorf("html Uploaded column lacks the absolute-value tooltip:\n%s", body)
	}
}

// TestPlanUploadParksJobsWhenTheBoardMirrorFails is the upload's failure
// path: nothing on the bus means nothing on the board, so the plan job is
// parked rather than queued for a loop that would run the JSON as an agent
// round. The owner retries once Plane and the broker are reachable.
func TestPlanUploadParksJobsWhenTheBoardMirrorFails(t *testing.T) {
	s, bus := newPlanServer(t)
	bus.failEpic = "rabbitmq is not connected"

	w := uploadPlan(t, s, "my plan.md", "the plan", "", "", "")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (body %s)", w.Code, w.Body.String())
	}
	if len(bus.plans) != 0 {
		t.Errorf("queued %d plan jobs, want 0", len(bus.plans))
	}
	st, _ := s.openAgentJobStore()
	found := 0
	for _, pre := range []string{"plan-my-plan-", "epic-my-plan-"} {
		entries, err := os.ReadDir(filepath.Join(agentjob.DataDir(), "jobs"))
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), pre) {
				continue
			}
			n++
			j, err := st.Get(e.Name())
			if err != nil {
				t.Fatal(err)
			}
			if j.Status != agentjob.Parked || !j.Held {
				t.Errorf("job %s = %q held=%v, want parked and held", e.Name(), j.Status, j.Held)
			}
		}
		if n != 1 {
			t.Errorf("%s* jobs = %d, want 1", pre, n)
		}
		found += n
	}
	if found != 2 {
		t.Errorf("filed %d jobs, want 2 (the epic record and the plan job)", found)
	}
}

// TestPlanUploadParksPlanJobWhenTheQueueRefuses: the epic is mirrored, the
// plan run is not queued — same park, so the loop cannot fall back to an
// agent round on the plan job's instructions.
func TestPlanUploadParksPlanJobWhenTheQueueRefuses(t *testing.T) {
	s, bus := newPlanServer(t)
	bus.failPlan = "queue refused"

	w := uploadPlan(t, s, "my plan.md", "the plan", "", "", "")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (body %s)", w.Code, w.Body.String())
	}
	if len(bus.epics) != 1 {
		t.Errorf("published %d epic events, want 1", len(bus.epics))
	}
	st, _ := s.openAgentJobStore()
	entries, err := os.ReadDir(filepath.Join(agentjob.DataDir(), "jobs"))
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "plan-my-plan-") {
			continue
		}
		found++
		j, err := st.Get(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if j.Status != agentjob.Parked || !j.Held {
			t.Errorf("job %s = %q held=%v, want parked and held", e.Name(), j.Status, j.Held)
		}
	}
	if found != 1 {
		t.Errorf("found %d plan jobs, want 1", found)
	}
}

// TestReadPlanTextCapsTheText checks the cap: the prompt carries the plan,
// so a file bigger than the cap is cut on a rune boundary and says where
// the rest lives. The file on disk is untouched.
func TestReadPlanTextCapsTheText(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "big.md")
	body := strings.Repeat("a-plan-line\n", planMaxTextBytes/12+100)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readPlanText(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "did not fit the prompt") || !strings.Contains(got, p) {
		t.Errorf("truncated text does not name the file:\n%.120s", got)
	}
	if len(got) > planMaxTextBytes+256 {
		t.Errorf("text = %d bytes, want at most the cap plus the notice", len(got))
	}
	if utf8.RuneCountInString(got) < len(got)/2 {
		t.Errorf("text was cut mid-rune")
	}
	fi, _ := os.Stat(p)
	if fi.Size() != int64(len(body)) {
		t.Errorf("file on disk is %d bytes, want the whole %d", fi.Size(), len(body))
	}
}
