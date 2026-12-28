package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/kanban"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/mockups"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planner"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
)

// box is planner.Box on the real machine: files in the shared data
// directories, resourced over HTTP, and the engines' health pages.
type box struct {
	share, state string // ~/.local/share/jarvis and ~/.local/state/jarvis
	planning     string // DATA, shared with the dashboard
	repo         string
	prompts      string
	models       string // config/models.yaml
	resourced    string
	engine       string // the planner engine
	brain        string
	brainKey     string

	store   *agentjob.Store
	board   *kanban.Store
	conn    *queue.Conn
	history *queue.History
	outcome func() string // why the window is closing

	holding atomic.Bool

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	busy   int // 1 while a plan or mock-up is being made

	mockup atomic.Bool // the brain is drawing a mock-up
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func newBox() (*box, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	b := &box{
		share:     filepath.Join(home, ".local", "share", "jarvis"),
		state:     filepath.Join(home, ".local", "state", "jarvis"),
		repo:      env("PLANNER_REPO", "/repo"),
		prompts:   env("PLANNER_PROMPTS_DIR", "/prompts"),
		models:    env("PLANNER_MODELS_FILE", "/config/models.yaml"),
		resourced: env("RESOURCED_URL", "http://host.docker.internal:9104"),
		engine:    env("PLANNER_ENGINE_URL", "http://planner-engine:11437"),
		brain:     env("ENGINE_URL", "http://jarvis-engine:8080"),
	}
	b.planning = env("PLANWIN_DATA", filepath.Join(b.share, "planning"))
	if f := os.Getenv("ENGINE_AUTH_FILE"); f != "" {
		if raw, err := os.ReadFile(f); err == nil {
			b.brainKey = strings.TrimSpace(string(raw))
		}
	}
	if b.store, err = agentjob.Open(b.share); err != nil {
		return nil, fmt.Errorf("job store: %w", err)
	}
	if b.board, err = kanban.Open(filepath.Join(b.share, "kanban")); err != nil {
		log.Printf("planner: no kanban board (%v)", err)
	}
	if b.conn, err = queue.NewConn(); err != nil {
		return nil, fmt.Errorf("rabbitmq: %w", err)
	}
	if b.history, err = queue.NewHistory(); err != nil {
		return nil, fmt.Errorf("history: %w", err)
	}
	return b, nil
}

func (b *box) close() {
	b.history.Close()
	b.conn.Close()
}

func (b *box) data(name string) string { return filepath.Join(b.planning, name) }

// schedule reads what the dashboard wrote; a missing or bad file is the
// defaults, as on the page.
func (b *box) schedule() planner.Settings {
	s := planner.DefaultSettings()
	if readJSON(b.data("schedule.json"), &s) != nil {
		s = planner.DefaultSettings()
	}
	return s
}

func (b *box) Now() time.Time { return time.Now() }

func (b *box) Disabled() bool {
	_, err := os.Stat(b.data("disabled"))
	return err == nil
}

func (b *box) Pending() int {
	return len(b.waiting()) + len(b.wantedMockups(b.schedule().PlannerModel))
}

const (
	reviewQueueStaleAfter = 90 * time.Second
	defaultReviewCooldown = 10 * time.Minute
)

// reviewQueueSnapshot is the review producer's queue.json. Ready may be a
// count or an array of PRs; BatchSize is accepted for older producers.
type reviewQueueSnapshot struct {
	Ready           json.RawMessage `json:"ready"`
	Reviews         json.RawMessage `json:"reviews"`
	Batch           int             `json:"batch"`
	BatchSize       int             `json:"batch_size"`
	CooldownMinutes int             `json:"cooldown_minutes"`
}

func reviewQueueCount(raw json.RawMessage) int {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var count int
	if json.Unmarshal(raw, &count) == nil {
		return count
	}
	var prs []json.RawMessage
	if json.Unmarshal(raw, &prs) == nil {
		return len(prs)
	}
	return 0
}

func (b *box) reviewQueue() (reviewQueueSnapshot, bool) {
	path := b.data("queue.json")
	fi, err := os.Stat(path)
	if err != nil || time.Since(fi.ModTime()) > reviewQueueStaleAfter {
		return reviewQueueSnapshot{}, false
	}
	var q reviewQueueSnapshot
	if readJSON(path, &q) != nil {
		return reviewQueueSnapshot{}, false
	}
	return q, true
}

func (b *box) Reviews() (int, int) {
	q, ok := b.reviewQueue()
	if !ok {
		return 0, 0
	}
	ready := reviewQueueCount(q.Ready)
	if ready == 0 && len(q.Reviews) > 0 {
		ready = reviewQueueCount(q.Reviews)
	}
	batch := q.Batch
	if batch == 0 {
		batch = q.BatchSize
	}
	return ready, batch
}

func (b *box) ReviewCooldown() time.Duration {
	q, ok := b.reviewQueue()
	if ok && q.CooldownMinutes > 0 {
		return time.Duration(q.CooldownMinutes) * time.Minute
	}
	return defaultReviewCooldown
}

func (b *box) waiting() []agentjob.Job {
	jobs, err := planner.Waiting(b.store, b.schedule().PlannerModel, time.Now())
	if err != nil {
		log.Printf("planner: list jobs: %v", err)
	}
	return jobs
}

func (b *box) wantedMockups(model string) []mockups.Comparison {
	var out []mockups.Comparison
	for _, c := range mockups.List(mockups.Dir(b.planning)) {
		if c.Wants(model) >= 0 {
			out = append(out, c)
		}
	}
	return out
}

func (b *box) BrainRounds() (int, error) {
	jobs, err := b.store.List()
	if err != nil {
		return 0, err
	}
	n := 0
	if b.mockup.Load() {
		n++
	}
	for _, j := range jobs {
		if (j.Status == agentjob.Running || j.Status == agentjob.Claimed) &&
			(j.Driver == "" || j.Driver == "local") && !j.HasTag(agentjob.TagPhoto) {
			n++
		}
	}
	return n, nil
}

// ChatSince reads the chat bot's catch-up cursor, which it rewrites on every
// message from the owner (specs/chat.md).
func (b *box) ChatSince(t time.Time) bool {
	files, err := filepath.Glob(filepath.Join(b.share, "chat-catchup-*.json"))
	if err != nil {
		return true
	}
	for _, f := range files {
		if fi, err := os.Stat(f); err != nil || fi.ModTime().After(t) {
			return true
		}
	}
	return false
}

// Window reads jarvis-swap's marker; no file means no window.
func (b *box) Window() (planner.WindowInfo, error) {
	raw, err := os.ReadFile(filepath.Join(b.state, "swap-window.json"))
	if os.IsNotExist(err) {
		return planner.WindowInfo{}, nil
	}
	if err != nil {
		return planner.WindowInfo{}, err
	}
	var m struct{ For []string }
	if err := json.Unmarshal(raw, &m); err != nil {
		return planner.WindowInfo{}, err
	}
	return planner.WindowInfo{Open: true, Ours: slices.Contains(m.For, "planning")}, nil
}

func (b *box) requests() []string {
	m, _ := filepath.Glob(b.data("requests/run-now-*.json"))
	return m
}

func (b *box) RunNow() bool { return len(b.requests()) > 0 }

func (b *box) ConsumeRunNow() {
	for _, f := range b.requests() {
		if err := os.Remove(f); err != nil {
			log.Printf("planner: %v", err)
		}
	}
}

func (b *box) holdFile() string { return filepath.Join(b.state, "planning-hold") }

func (b *box) Hold(on bool) {
	b.holding.Store(on)
	if on {
		b.touch()
	} else if err := os.Remove(b.holdFile()); err != nil && !os.IsNotExist(err) {
		log.Printf("planner: %v", err)
	}
}

func (b *box) touch() {
	if err := os.WriteFile(b.holdFile(), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o644); err != nil {
		log.Printf("planner: marker: %v", err)
	}
}

// beat keeps the marker fresh; resourced and the engine both stop when it
// goes stale.
func (b *box) beat(ctx context.Context) {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if b.holding.Load() {
				b.touch()
			}
		}
	}
}

func (b *box) resourcedCall(method, reason string, body string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, b.resourced+"/window/planning", strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("X-Reason", reason)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 800))
		return fmt.Errorf("resourced answered %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func (b *box) OpenWindow(reason string, minutes int) error {
	log.Printf("planner: opening the window: %s", reason)
	body, _ := json.Marshal(map[string]any{"reason": reason, "minutes": minutes})
	return b.resourcedCall(http.MethodPost, reason, string(body), 15*time.Minute)
}

func (b *box) CloseWindow(reason string) error {
	log.Printf("planner: closing the window: %s", reason)
	return b.resourcedCall(http.MethodDelete, reason, "", 30*time.Minute)
}

func healthy(base string) bool {
	c := http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get(strings.TrimRight(base, "/") + "/health")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (b *box) EngineReady() bool  { return healthy(b.engine) }
func (b *box) BrainHealthy() bool { return healthy(b.brain) }

func (b *box) Notify(msg string) {
	log.Printf("planner: notify: %s", msg)
	if err := notify(msg); err != nil {
		log.Printf("planner: notify: %v", err)
	}
}

func (b *box) Record(r planner.Record) {
	raw, _ := json.Marshal(r)
	f, err := os.OpenFile(b.data("history.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		log.Printf("planner: history: %v", err)
		return
	}
	defer f.Close()
	if _, err := f.Write(append(raw, '\n')); err != nil {
		log.Printf("planner: history: %v", err)
	}
}

// publish writes the controller's memory and state.json, the dashboard's view.
func (b *box) publish(s planner.Settings, st planner.State) {
	if err := writeJSON(b.data("controller.json"), st); err != nil {
		log.Printf("planner: save state: %v", err)
	}
	b.mu.Lock()
	running := b.busy
	b.mu.Unlock()
	pending := max(b.Pending()-running, 0)
	out := map[string]any{"updated": time.Now().Unix(), "phase": st.Phase, "reason": st.Reason,
		"pending_plans": pending, "running_plans": running, "note": st.Note}
	if !st.StartedAt.IsZero() {
		out["started_at"] = st.StartedAt.Unix()
	}
	if t := planner.NextNight(s, st, time.Now()); !t.IsZero() {
		out["next_night_window"] = t.Format(time.RFC3339)
	}
	if n := b.unselected(s); st.Note == "" && n > 0 {
		out["note"] = fmt.Sprintf("%d waiting plan(s) name another night model than %s, so they do not run.", n, s.PlannerModel)
	}
	if err := writeJSON(b.data("state.json"), out); err != nil {
		log.Printf("planner: publish: %v", err)
	}
}

// unselected counts held plans whose model is not the one the engine serves.
func (b *box) unselected(s planner.Settings) int {
	jobs, err := b.store.List()
	if err != nil {
		return 0
	}
	n := 0
	for _, j := range jobs {
		if j.HeldReason != planner.HeldReason || j.Status != agentjob.Parked {
			continue
		}
		if pj, err := planworker.Parse(j.Instructions); err == nil && pj.ModelID != s.PlannerModel {
			n++
		}
	}
	return n
}

// llm is the client for a registry model: the planner engine, the brain, or
// any other OpenAI-compatible endpoint it names.
func (b *box) llm(id string) (planner.LLM, registry.Model, error) {
	reg, err := registry.Load(b.models)
	if err != nil {
		return nil, registry.Model{}, err
	}
	m, ok := reg.Get(id)
	switch {
	case !ok:
		return nil, m, fmt.Errorf("model %s is not in the registry", id)
	case !m.Enabled:
		return nil, m, fmt.Errorf("model %s is disabled in the registry", id)
	case m.Window == registry.WindowPlanning:
		return planner.HTTPLLM{URL: b.engine, Model: m.ID}, m, nil
	case m.Location == "local" && strings.Contains(m.Endpoint, ":11434"):
		return planner.HTTPLLM{URL: b.brain, Model: m.ID, Key: b.brainKey}, m, nil
	case m.Engine == "openai-compatible":
		return planner.HTTPLLM{URL: m.Endpoint, Model: m.ID, Key: os.Getenv("OPENAI_API_KEY")}, m, nil
	}
	return nil, m, fmt.Errorf("model %s runs on %s, which the planner cannot call", id, m.Engine)
}

// draw turns thinking off for a page on the planner engine. The page's notes
// already state each decision, and with thinking on the first real page spent
// all of its 20000 tokens on it and never started (2026-12-22).
func draw(l planner.LLM) planner.LLM {
	if h, ok := l.(planner.HTTPLLM); ok && h.Key == "" {
		h.Effort = "none"
		return h
	}
	return l
}

// agent builds the planning agent for one job.
func (b *box) agent(model, effort string) (*planner.Agent, error) {
	llm, m, err := b.llm(model)
	if err != nil {
		return nil, err
	}
	designer := draw(llm)
	if h, ok := llm.(planner.HTTPLLM); ok {
		// The plan-flow effort (settings.planner_effort); "off" is "none" here.
		if h.Effort = effort; effort == "off" {
			h.Effort = "none"
		}
		llm = h
	}
	cfg, err := settings.Load(filepath.Join(b.share, "settings.json"))
	if err != nil {
		return nil, err
	}
	if d := cfg.DefaultDesigner; d != "" && d != model {
		if designer, _, err = b.llm(d); err != nil {
			return nil, fmt.Errorf("designer: %w", err)
		}
		designer = draw(designer)
	}
	rules, err := os.ReadFile(filepath.Join(b.prompts, "planner.md"))
	if err != nil {
		return nil, err
	}
	drules, err := os.ReadFile(filepath.Join(b.prompts, "designer.md"))
	if err != nil {
		return nil, err
	}
	return &planner.Agent{Model: llm, Designer: designer, Rules: string(rules), DesignRules: string(drules),
		ContextTokens: m.ContextTokens, Log: log.Printf,
		Reader: &planner.Reader{Repo: b.repo, Jobs: b.store, Kanban: b.board,
			Redact: redact.New(redact.FromEnv(os.Environ())).Apply}}, nil
}
