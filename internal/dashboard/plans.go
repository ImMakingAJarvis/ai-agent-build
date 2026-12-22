// Package dashboard: plan uploads.
//
// The owner uploads a plan file (markdown or anything else) from the
// dashboard's Plans section. The dashboard stores the file under
// <dataDir>/plans/<plan-id>/ and files it on the board **without a model
// round** (pf-5, docs/plane-to-queue.md): the job store is the source of
// truth, Plane only mirrors.
//
// One upload ingests two jobs — the epic record (<epic-…>, held, tagged
// agentjob.TagEpicRecord) and the plan job (<plan-…>, the planning run) —
// and publishes two events: task.submitted for the epic record, which the
// outward listener (internal/planesync) turns into the Plane project and
// its epic item, and the plan job itself onto the plan queue, where the
// worker's plan handler runs the planner. The plan's tasks are ingested
// as jobs by the deliverer (internal/planworker) and mirrored by the same
// listener.
package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

const (
	// planDefaultPriority places a plan job ahead of the ordinary build
	// jobs (priority 0) in the build band so the worker picks it up
	// promptly; the fix band still runs first (band order).
	planDefaultPriority = 10

	// planListMax is how many plans the list endpoints show, newest first.
	planListMax = 30

	// planMaxTextBytes caps how much of the plan file is carried into the
	// epic record's instructions, the plan job's epic description and the
	// mirrored epic item's text. The planner's prompt carries the epic
	// description, so an uncapped 20 MB upload would not fit any model's
	// context. The file on disk is never truncated.
	planMaxTextBytes = 64 << 10

	// maxPlanBytes caps the size of a single plan file (20 MB). It is the
	// single source of the upload size cap: the HTTP handler reads the
	// multipart file with it applied, and uploadPlan — the one place a
	// plan gets stored, reused by the MCP plan_upload tool — checks the
	// body against it, so the cap exists once.
	maxPlanBytes int64 = 20 << 20
)

// planIDRe matches the job IDs this package creates (plan-<slug>-<unix
// seconds>), so the list endpoints only report plans this dashboard made.
// The slug may contain hyphens; only the last dash separates the timestamp.
var planIDRe = regexp.MustCompile(`^plan-[a-z0-9][a-z0-9-]*-\d+$`)

// planSlugRe strips everything but lowercase alphanumerics out of a plan ID's
// slug.
var planSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

// plansState is the dashboard's plan state: the plans directory.
type plansState struct {
	dir string // <dataDir>/plans
}

// initPlans points the plan state at the plans directory. The directory
// itself is created on the first upload, not at startup.
func initPlans(dataDir string) *plansState {
	return &plansState{dir: filepath.Join(dataDir, "plans")}
}

// planUploadResponse is the body of POST /api/plans.
type planUploadResponse struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	File      string `json:"file"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	JobID     string `json:"job_id"`
	JobStatus string `json:"job_status"`

	// EpicID is the internal job id of the epic record filed with the
	// plan, and EpicStatus its store status (parked: the record is the
	// board's epic, never run).
	EpicID     string `json:"epic_id"`
	EpicStatus string `json:"epic_status"`
	// Planner is the model the plan job names (settings.default_planner).
	Planner string `json:"planner"`
}

// planEvents is what a plan upload puts on the bus (pf-5). The two halves
// go to different places: the epic record's task.submitted on loop.events
// (the listener mirrors it) and the plan job itself at the front of the
// background queue (the worker's plan handler runs it).
//
// The dashboard's implementation (serverEvents) publishes through its
// persistent RabbitMQ connection; the tests install a stub so the upload's
// happy path runs without a broker.
type planEvents interface {
	PublishEpic(ctx context.Context, ev queue.LoopEvent) error
	PublishPlan(ctx context.Context, m queue.Message) error
}

// serverEvents publishes a plan upload's events through the server's
// RabbitMQ connection. A missing connection is an error, never a silent
// no-op: the upload reports it and parks the jobs instead.
type serverEvents struct{ s *Server }

func (e serverEvents) PublishEpic(ctx context.Context, ev queue.LoopEvent) error {
	conn := e.s.rabbit()
	if conn == nil {
		return errors.New("rabbitmq is not connected")
	}
	return conn.PublishLoopEvent(ctx, ev)
}

func (e serverEvents) PublishPlan(ctx context.Context, m queue.Message) error {
	conn := e.s.rabbit()
	if conn == nil {
		return errors.New("rabbitmq is not connected")
	}
	_, err := queue.NewPlanPublisher(conn, queue.BackgroundQueue).PublishPlan(ctx, m)
	return err
}

// eventPublisher returns the server's event publisher, falling back to the
// RabbitMQ-backed one when none was installed (a Server built by hand).
func (s *Server) eventPublisher() planEvents {
	if s.planEvents != nil {
		return s.planEvents
	}
	return serverEvents{s}
}

// planInfo is one uploaded plan as shown by the list endpoints.
type planInfo struct {
	ID         string `json:"id"`
	Owner      string `json:"owner,omitempty"` // whose plan job (mu-3 field); empty = default owner
	Title      string `json:"title"`
	File       string `json:"file"`
	Size       int64  `json:"size"`
	UploadedAt string `json:"uploaded_at"` // RFC3339 UTC; the page renders it locally
	JobStatus  string `json:"job_status"`
}

// handlePlanUpload parses the multipart form of POST /api/plans and
// delegates the upload to Server.uploadPlan, mapping its errors to the
// same statuses and text as before the extraction. Multipart form fields:
//
//	file     the plan file (required)
//	title    plan name (default: the file name)
//	class    fix, build or background (default build)
//	priority priority within the class (default 10)
//
// The plan file and the job share one ID: <dataDir>/plans/<id>/<file> and
// the agent job <id>. The response is the created plan and its job.
func (ps *plansState) handlePlanUpload(s *Server, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		http.Error(w, "bad multipart form: "+err.Error(), http.StatusBadRequest)
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "a file field is required", http.StatusBadRequest)
		return
	}
	defer file.Close()

	// Any directory part the browser included is dropped up front; the
	// on-disk name is then sanitized, while the displayed title keeps the
	// original spacing.
	baseName := filepath.Base(filepath.Clean("/" + header.Filename))
	name := sanitizePlanName(baseName)
	if name == "" {
		http.Error(w, "file name is not usable", http.StatusBadRequest)
		return
	}

	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" {
		title = baseName
	}

	class := strings.TrimSpace(r.FormValue("class"))
	if class == "" {
		class = agentjob.ClassBuild
	}
	switch class {
	case agentjob.ClassFix, agentjob.ClassBuild, agentjob.ClassBackground:
	default:
		http.Error(w, "class must be fix, build or background", http.StatusBadRequest)
		return
	}

	priority := planDefaultPriority
	if p := strings.TrimSpace(r.FormValue("priority")); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			http.Error(w, "priority must be a non-negative number", http.StatusBadRequest)
			return
		}
		priority = n
	}

	// Read the file with the cap applied, so an oversized upload costs at
	// most maxPlanBytes+1 bytes of memory; uploadPlan rejects it there.
	body, err := io.ReadAll(io.LimitReader(file, maxPlanBytes+1))
	if err != nil {
		http.Error(w, "store plan: "+err.Error(), http.StatusInternalServerError)
		return
	}

	res, err := s.uploadPlan(r.Context(), s.viewer(r).ID, header.Filename, body, title, class, priority)
	if err != nil {
		var pe *planUploadError
		if errors.As(err, &pe) {
			http.Error(w, pe.Msg, pe.Status)
			return
		}
		http.Error(w, "store plan: "+err.Error(), http.StatusInternalServerError)
		return
	}
	respondJSON(w, planUploadResponse{
		ID:         res.ID,
		Title:      res.Title,
		File:       res.File,
		Path:       res.Path,
		Size:       res.Size,
		JobID:      res.JobID,
		JobStatus:  res.JobStatus,
		EpicID:     res.EpicID,
		EpicStatus: res.EpicStatus,
		Planner:    res.Planner,
	})
}

// planResult is what a completed plan upload produced: the stored file and
// the jobs filed with the store and the board.
type planResult struct {
	ID         string // the plan job's id; the plan dir is plans/<ID>/
	Title      string
	File       string // the sanitized on-disk file name
	Path       string
	Size       int64
	JobID      string
	JobStatus  string
	EpicID     string
	EpicStatus string
	Planner    string
}

// planUploadError is an uploadPlan failure that carries the HTTP status
// and body text it maps to, so the handler answers exactly as it did
// before the extraction and future callers (the MCP plan_upload tool)
// reuse the same messages.
type planUploadError struct {
	Status int
	Msg    string
}

func (e *planUploadError) Error() string { return e.Msg }

// uploadPlan stores the plan file, files the epic record and the plan job
// on the store, and publishes the upload's two events. It is the whole of
// a plan upload: handlePlanUpload parses the multipart form and calls it,
// and the MCP plan_upload tool calls it the same way.
//
// filename is the upload's original file name (any directory part is
// dropped); body is the complete plan file, checked against maxPlanBytes;
// title, class and priority are the upload's resolved options; owner is
// the uploader's id, stamped on both jobs. Every failure is a
// *planUploadError carrying the status and text the dashboard reports.
func (s *Server) uploadPlan(ctx context.Context, owner, filename string, body []byte, title, class string, priority int) (planResult, error) {
	baseName := filepath.Base(filepath.Clean("/" + filename))
	name := sanitizePlanName(baseName)
	if name == "" {
		return planResult{}, &planUploadError{http.StatusBadRequest, "file name is not usable"}
	}
	if int64(len(body)) > maxPlanBytes {
		return planResult{}, &planUploadError{http.StatusRequestEntityTooLarge,
			fmt.Sprintf("plan file exceeds the %d MB limit", maxPlanBytes>>20)}
	}

	// The plan job and its epic record share the upload's stamp, so the
	// two ids cannot collide with a previous upload of the same name.
	stamp := time.Now().Unix()
	planID := fmt.Sprintf("plan-%s-%d", planSlug(name), stamp)
	epicID := fmt.Sprintf("epic-%s-%d", planSlug(name), stamp)

	st, err := s.openAgentJobStore()
	if err != nil {
		return planResult{}, &planUploadError{http.StatusServiceUnavailable, "job store unavailable"}
	}
	for _, id := range []string{planID, epicID} {
		if _, err := st.Get(id); err == nil {
			// Same file name uploaded within the same second.
			return planResult{}, &planUploadError{http.StatusConflict, "a plan with this name was just uploaded; wait a second and retry"}
		}
	}

	planDir := filepath.Join(s.plans.dir, planID)
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		return planResult{}, &planUploadError{http.StatusInternalServerError, "store plan: " + err.Error()}
	}
	path := filepath.Join(planDir, name)
	if err := os.WriteFile(path, body, 0o666); err != nil {
		os.RemoveAll(planDir)
		return planResult{}, &planUploadError{http.StatusInternalServerError, "store plan: " + err.Error()}
	}

	// The plan's own text: the epic record's body, the plan job's epic
	// description (what the planner reads) and the mirrored epic item's
	// text. Capped; the file on disk keeps all of it.
	planTextBody, err := readPlanText(path)
	if err != nil {
		os.RemoveAll(planDir)
		return planResult{}, &planUploadError{http.StatusInternalServerError, "read plan: " + err.Error()}
	}

	// The planner and the effort are the owner's plan-flow defaults
	// (pf-1, <dataDir>/settings.json) — never hardcoded here.
	cfg, err := settings.Load(s.settingsPath)
	if err != nil {
		os.RemoveAll(planDir)
		return planResult{}, &planUploadError{http.StatusInternalServerError, "plan-flow settings unavailable: " + err.Error()}
	}
	planner, effort := cfg.DefaultPlanner, cfg.PlannerEffort
	if planner == "" {
		planner = settings.Default().DefaultPlanner
	}
	if effort == "" {
		effort = settings.Default().PlannerEffort
	}

	// 1. The epic record — the store-side epic. Held, never run: it is the
	// parent and root of the plan's task jobs, and the key the job→item
	// map mirrors to the epic's Plane item.
	added, err := st.Ingest(agentjob.Spec{
		ID:           epicID,
		Title:        "Epic: " + title,
		Instructions: epicRecordInstructions(path, planTextBody, planID),
		Source:       "plan",
		Owner:        owner, // stamp the uploader (mu-9)
		Class:        class,
		Priority:     priority,
		Tags:         []string{agentjob.TagEpicRecord},
	})
	if err != nil {
		os.RemoveAll(planDir)
		return planResult{}, &planUploadError{http.StatusInternalServerError, "ingest epic record: " + err.Error()}
	}
	if !added {
		// Lost a race with the pre-check above.
		os.RemoveAll(planDir)
		return planResult{}, &planUploadError{http.StatusConflict, "a plan with this name was just uploaded; wait a second and retry"}
	}
	if err := st.Hold(epicID, "epic record: mirrored to Plane, not run"); err != nil {
		os.RemoveAll(planDir)
		return planResult{}, &planUploadError{http.StatusInternalServerError, "hold epic record: " + err.Error()}
	}

	// 2. The plan job: the planning run. Its instructions are the
	// planworker.Job JSON the worker's plan handler parses.
	instructions, err := planJobInstructions(planID, epicID, title, planner, effort, planTextBody)
	if err != nil {
		os.RemoveAll(planDir)
		return planResult{}, &planUploadError{http.StatusInternalServerError, "encode plan job: " + err.Error()}
	}
	added, err = st.Ingest(agentjob.Spec{
		ID:           planID,
		Title:        "Plan: " + title,
		Instructions: instructions,
		Driver:       "local",
		Source:       "plan",
		// The plan worker runs it off the plan queue; no agent lane may
		// claim it (agentjob.PlanWorkerOwned).
		Tags:     []string{agentjob.TagPlanWorker},
		Owner:    owner, // stamp the uploader (mu-9)
		Class:    class,
		Priority: priority,
		// pf-3: the job's own effort is the plan-flow PlannerEffort too.
		ReasoningEffort: queue.CanonicalEffort(effort, "coding"),
	})
	if err != nil {
		os.RemoveAll(planDir)
		return planResult{}, &planUploadError{http.StatusInternalServerError, "ingest plan job: " + err.Error()}
	}
	if !added {
		os.RemoveAll(planDir)
		return planResult{}, &planUploadError{http.StatusConflict, "a plan with this name was just uploaded; wait a second and retry"}
	}

	// 3. The events. Both jobs are in the store by now, so a publish
	// failure parks the plan job instead of queueing work against an epic
	// the board never saw: the owner retries the upload once Plane and the
	// broker are reachable.
	evs := s.eventPublisher()
	payload, err := json.Marshal(queue.TaskPayload{
		Title:      title,
		Summary:    planTextHTML(planTextBody),
		EpicRecord: true,
		Project:    &queue.EpicProject{Name: title},
	})
	if err != nil {
		parkPlanJob(st, planID, "epic event could not be encoded: "+err.Error())
		return planResult{}, &planUploadError{http.StatusBadGateway, "encode epic event: " + err.Error()}
	}
	ev := queue.NewLoopEvent(queue.EvTaskSubmitted, epicID)
	ev.Payload = payload
	if err := evs.PublishEpic(ctx, ev); err != nil {
		parkPlanJob(st, planID, "the board mirror failed: "+err.Error())
		return planResult{}, &planUploadError{http.StatusBadGateway, "file the epic on the board: " + err.Error()}
	}
	msg := queue.Message{
		ID:           planID,
		Type:         queue.BackgroundQueue,
		Priority:     queue.PlanEpicPriority,
		Kind:         queue.KindAgent,
		Class:        class,
		Title:        "Plan: " + title,
		Instructions: instructions,
		Source:       "plan",
		CreatedAt:    time.Now().UTC(),
	}
	if err := evs.PublishPlan(ctx, msg); err != nil {
		parkPlanJob(st, planID, "the plan queue refused the job: "+err.Error())
		return planResult{}, &planUploadError{http.StatusBadGateway, "queue the plan job: " + err.Error()}
	}

	job, _ := st.Get(planID)
	epicStatus := ""
	if epicJob, err := st.Get(epicID); err == nil {
		epicStatus = epicJob.Status
	}
	return planResult{
		ID:         planID,
		Title:      title,
		File:       name,
		Path:       path,
		Size:       int64(len(body)),
		JobID:      planID,
		JobStatus:  job.Status,
		EpicID:     epicID,
		EpicStatus: epicStatus,
		Planner:    planner,
	}, nil
}

// parkPlanJob holds a job the upload could not queue, so the runner never
// picks it up as ordinary work. A store that cannot be reopened is not
// worth failing the request over: the job stays ready and the error is
// already on its way to the owner.
func parkPlanJob(st *agentjob.Store, id, reason string) {
	if err := st.Hold(id, reason); err != nil {
		log.Printf("dashboard: park plan job %s: %v", id, err)
	}
}

// handlePlanList returns the uploaded plans, newest first (capped at
// planListMax), each paired with the status of its plan job.
func (ps *plansState) handlePlanList(s *Server, w http.ResponseWriter, r *http.Request) {
	plans, err := ps.list(s, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	respondJSON(w, plans)
}

// handlePlanListHTML renders the plan list for the dashboard's Plans section
// (hx-get /html/plans-section).
func (ps *plansState) handlePlanListHTML(s *Server, w http.ResponseWriter, r *http.Request) {
	plans, err := ps.list(s, r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "plans-list", plans); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	buf.WriteTo(w)
}

// list reads the plans directory and pairs each plan with its plan job.
// A missing directory is an empty list, not an error.
func (ps *plansState) list(s *Server, r *http.Request) ([]planInfo, error) {
	entries, err := os.ReadDir(ps.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []planInfo{}, nil
		}
		return nil, err
	}
	st, err := s.openAgentJobStore()
	if err != nil {
		return nil, err
	}

	var plans []planInfo
	for _, e := range entries {
		if !e.IsDir() || !planIDRe.MatchString(e.Name()) {
			continue
		}
		p := planInfo{ID: e.Name(), JobStatus: "no job"}
		if j, err := st.Get(e.Name()); err == nil {
			p.Title = strings.TrimPrefix(j.Title, "Plan: ")
			p.JobStatus = j.Status
			// RFC3339 UTC, not a server-formatted "2006-01-02 15:04": the
			// plans table renders this through the data-ts span that
			// qLocaliseTimes() rewrites to the viewer's own timezone on
			// every swap (standing rule: never show the owner raw UTC).
			// This matches what queueTime() and /api/queue/plan already
			// emit, so the JSON list and the page agree.
			p.UploadedAt = j.CreatedAt.UTC().Format(time.RFC3339)
			p.Owner = j.Owner
		}
		// A member sees only their own plans (§6). A plan whose job is
		// gone resolves to the default owner — only the owner sees it.
		if !s.canSee(r, p.Owner) {
			continue
		}
		if files, err := os.ReadDir(filepath.Join(ps.dir, e.Name())); err == nil {
			for _, f := range files {
				if f.IsDir() {
					continue
				}
				p.File = f.Name()
				if fi, err := f.Info(); err == nil {
					p.Size = fi.Size()
				}
			}
		}
		plans = append(plans, p)
	}

	tsOf := func(id string) int64 {
		i := strings.LastIndex(id, "-")
		if i < 0 {
			return 0
		}
		ts, _ := strconv.ParseInt(id[i+1:], 10, 64)
		return ts
	}
	sort.Slice(plans, func(a, b int) bool {
		if tsOf(plans[a].ID) != tsOf(plans[b].ID) {
			return tsOf(plans[a].ID) > tsOf(plans[b].ID)
		}
		return plans[a].ID > plans[b].ID
	})
	if len(plans) > planListMax {
		plans = plans[:planListMax]
	}
	return plans, nil
}

// readPlanText reads a plan file for the planner and the epic record,
// capped at planMaxTextBytes. The planner reads the plan from its prompt —
// it has no file access — so an uncapped 20 MB upload would not fit any
// context. The cut lands on a rune boundary and names the file, so a
// truncated plan still tells the planner where the rest lives. The file on
// disk keeps all of it.
func readPlanText(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, planMaxTextBytes+1))
	if err != nil {
		return "", err
	}
	if len(b) <= planMaxTextBytes {
		return string(b), nil
	}
	cut := planMaxTextBytes
	for cut > 0 && !utf8.RuneStart(b[cut]) {
		cut--
	}
	return string(b[:cut]) + fmt.Sprintf(
		"\n\n[the rest of the plan is on disk at %s — it did not fit the prompt]", path), nil
}

// planTextHTML renders plan text for a Plane description, which the
// listener writes as HTML.
func planTextHTML(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return "<p>" + strings.ReplaceAll(html.EscapeString(text), "\n", "<br>") + "</p>"
}

// epicRecordInstructions is the body of an epic record. The record is held
// and never runs, so this is a description, not a recipe: it says what the
// record is, which plan and plan job it belongs to, and carries the plan's
// text so the record reads as the epic on its own.
func epicRecordInstructions(path, text, planID string) string {
	return fmt.Sprintf(`Epic record for the plan uploaded from the dashboard. This job is held and never runs: it is the parent and root of the plan's task jobs in the store, and the key the job→item map mirrors to the epic's Plane item.

Plan: %s
Plan file: %s
Plan job: %s (the planning run; its tasks are ingested under <plan id>-t<n>)

--- plan text ---
%s`, path, path, planID, text)
}

// planJobInstructions encodes a plan job's instructions: the planworker.Job
// JSON the worker's plan handler parses (cmd/worker diverts any job whose
// instructions parse as a planning job — there is no LLM round to file the
// plan, pf-5). The plan's text is the epic's description: the planner reads
// the plan from its prompt, it has no file access. The board is left empty
// — the Plane project and epic item do not exist yet; the listener creates
// them from the epic record's task.submitted.
func planJobInstructions(planID, epicID, title, planner, effort, text string) (string, error) {
	b, err := json.Marshal(planworker.Job{
		Trigger: planworker.TriggerPlan,
		Item:    planworker.Item{Name: title, Description: text},
		ModelID: planner,
		Effort:  effort,
		StoreID: planID,
		EpicJob: epicID,
	})
	if err != nil {
		return "", fmt.Errorf("encode plan job instructions: %w", err)
	}
	return string(b), nil
}

// planSlug turns a file name into a short lowercase slug for the plan job
// ID: non-alphanumerics collapse to '-', at most 24 characters, "plan" when
// nothing survives.
func planSlug(name string) string {
	base := strings.TrimSuffix(name, filepath.Ext(name))
	s := planSlugRe.ReplaceAllString(strings.ToLower(base), "-")
	s = strings.Trim(s, "-")
	if len(s) > 24 {
		s = strings.Trim(s[:24], "-")
	}
	if s == "" {
		s = "plan"
	}
	return s
}

// sanitizePlanName reduces an uploaded file name to a safe single path
// element: any directory part is dropped, the character set is restricted
// to alphanumerics, '-', '_' and '.', and the result is trimmed and capped
// at 128 bytes (extension kept). Returns "" when nothing usable survives.
func sanitizePlanName(name string) string {
	base := filepath.Base(filepath.Clean("/" + name))
	base = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '-', r == '_', r == '.':
			return r
		default:
			return '-'
		}
	}, base)
	base = strings.Trim(base, " .-")
	if base == "" {
		return ""
	}
	if len(base) > 128 {
		if i := strings.LastIndexByte(base, '.'); i > 0 {
			ext := base[i:]
			base = base[:128-len(ext)] + ext
		} else {
			base = base[:128]
		}
		base = strings.Trim(base, " .-")
	}
	return base
}
