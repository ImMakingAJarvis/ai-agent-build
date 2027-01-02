// Package dashboard provides a web UI for monitoring the job queue and history.
package dashboard

import (
	"bufio"
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/redis/go-redis/v9"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/art"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/inbox"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/models"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/msgboard"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/slots"
)

//go:embed templates/*.html
var templatesFS embed.FS

const (
	defaultAddr         = ":8080"
	defaultHistoryDir   = ""
	defaultPollInterval = 5 // seconds
)

// JobRecord mirrors queue.JobRecord for API responses.
type JobRecord struct {
	ID            string  `json:"id"`
	Type          string  `json:"type"`
	Source        string  `json:"source"`
	Model         string  `json:"model"`
	UseLocal      bool    `json:"use_local"`
	Queue         string  `json:"queue"`
	StartedAt     string  `json:"started_at"`
	FinishedAt    string  `json:"finished_at,omitempty"`
	Duration      string  `json:"duration,omitempty"`
	Status        string  `json:"status"`
	Error         string  `json:"error,omitempty"`
	EstimatedCost float64 `json:"estimated_cost,omitempty"`
	ActualCost    float64 `json:"actual_cost,omitempty"`
	Kwh           float64 `json:"kwh,omitempty"`
	PowerCost     float64 `json:"power_cost,omitempty"`
	InputTokens   int     `json:"input_tokens,omitempty"`
	OutputTokens  int     `json:"output_tokens,omitempty"`
	Kind          string  `json:"kind,omitempty"`
	Title         string  `json:"title,omitempty"`
	Driver        string  `json:"driver,omitempty"`
	PRURL         string  `json:"pr_url,omitempty"`
	Summary       string  `json:"summary,omitempty"`
	Owner         string  `json:"owner,omitempty"` // mu-3: whose job this was; empty reads as nathan
}

// QueueDepth holds the pending message count for one queue.
type QueueDepth struct {
	Name  string `json:"name"`
	Depth int    `json:"depth"`
}

// PendingJob represents a single message sitting in a queue.
type PendingJob struct {
	ID            string `json:"id"`
	Type          string `json:"type"`
	Priority      int    `json:"priority"`
	Queue         string `json:"queue"`
	Source        string `json:"source"`
	CreatedAt     string `json:"created_at"`
	Prompt        string `json:"prompt,omitempty"`
	ForceAPI      bool   `json:"force_api"`
	ModelOverride string `json:"model_override,omitempty"`
}

// PendingQueue holds the pending messages for one queue.
type PendingQueue struct {
	Name  string       `json:"name"`
	Depth int          `json:"depth"`
	Jobs  []PendingJob `json:"jobs"`
}

// ApprovalInfo describes a job denied by the cost approval gate.
type ApprovalInfo struct {
	ID            string  `json:"id"`
	Type          string  `json:"type"`
	Queue         string  `json:"queue"`
	Model         string  `json:"model"`
	EstimatedCost float64 `json:"estimated_cost"`
	InputTokens   int     `json:"input_tokens"`
	OutputTokens  int     `json:"output_tokens"`
	Source        string  `json:"source"`
	StartedAt     string  `json:"started_at"`
	Prompt        string  `json:"prompt,omitempty"`
}

// SlotQueue represents the state of one queue's processing slot.
type SlotQueue struct {
	Name     string `json:"name"`
	Occupied bool   `json:"occupied"`
	JobID    string `json:"job_id,omitempty"`
	Model    string `json:"model,omitempty"`
	Runtime  string `json:"runtime,omitempty"`
}

// DashboardState is the full state returned by /api/state.
type DashboardState struct {
	OllamaHealthy   bool             `json:"ollama_healthy"`
	RabbitMQHealthy bool             `json:"rabbitmq_healthy"`
	Slots           []slots.SlotInfo `json:"slots"` // Engine parallel slots
	Queues          []QueueDepth     `json:"queues"`
	RecentJobs      []JobRecord      `json:"recent_jobs"`
	AgentJobs       []agentjob.Job   `json:"agent_jobs"`       // build work: ready, claimed, running, done, failed
	SlotQueues      []SlotQueue      `json:"slot_queues"`      // Currently-running jobs per slot
	TotalCost       float64          `json:"total_cost"`       // Running total of estimated costs for API jobs
	TotalPowerCost  float64          `json:"total_power_cost"` // $ electricity for local jobs (sampled GPU power × $/kWh)
	TotalKwh        float64          `json:"total_kwh"`        // Energy used by local jobs
	APICount        int              `json:"api_job_count"`    // Number of API-dispatched jobs
	LocalCount      int              `json:"local_job_count"`  // Number of local jobs
	WorkerMessages  int              `json:"worker_messages"`  // Owner messages waiting in the agent inbox

	// Agent-jobs panel view (HTML only): active work, capped waiting list,
	// and the most recent finished jobs, so the 15s refresh stays small.
	InProgress    []agentjob.Job `json:"-"`
	Waiting       []agentjob.Job `json:"-"`
	WaitingMore   int            `json:"-"`
	Finished      []agentjob.Job `json:"-"`
	FinishedTotal int            `json:"-"`
}

const (
	panelWaitingMax  = 15
	panelFinishedMax = 25
)

// splitAgentJobs buckets jobs for the dashboard panel: running/claimed work,
// the next waiting (ready) jobs in queue order, and the newest finished ones.
func splitAgentJobs(jobs []agentjob.Job) (inProgress, waiting []agentjob.Job, waitingMore int, finished []agentjob.Job, finishedTotal int) {
	for _, j := range jobs {
		switch j.Status {
		case "running", "claimed":
			inProgress = append(inProgress, j)
		case "ready", "pending", "":
			waiting = append(waiting, j)
		case agentjob.Waiting:
			// Parked on external work: it waits on results, not its turn —
			// keep it out of the finished bucket.
			waiting = append(waiting, j)
		default:
			finished = append(finished, j)
		}
	}
	if len(waiting) > panelWaitingMax {
		waitingMore = len(waiting) - panelWaitingMax
		waiting = waiting[:panelWaitingMax]
	}
	key := func(j agentjob.Job) string {
		if j.FinishedAt != "" {
			return j.FinishedAt
		}
		return j.StartedAt
	}
	sort.SliceStable(finished, func(a, b int) bool { return key(finished[a]) > key(finished[b]) })
	finishedTotal = len(finished)
	if len(finished) > panelFinishedMax {
		finished = finished[:panelFinishedMax]
	}
	return
}

// ApprovalPage is one window of the denied-job list.
type ApprovalPage struct {
	Items []ApprovalInfo
	ListPage
}

// RecentJobsPage is the cost cards plus one window of jobs.jsonl.
type RecentJobsPage struct {
	Items          []JobRecord
	TotalCost      float64
	TotalPowerCost float64
	TotalKwh       float64
	APICount       int
	LocalCount     int
	// Counts is the agent job store's status tally (the live queue state);
	// Items is jobs.jsonl, which records finished work only.
	Counts JobCounts
	ListPage
}

// LightweightState is returned for the initial page load.
// It skips expensive JSONL reads and pending queue peeks,
// allowing the page to render immediately while sections
// load their data asynchronously via HTMX.
type LightweightState struct {
	OllamaHealthy   bool         `json:"ollama_healthy"`
	RabbitMQHealthy bool         `json:"rabbitmq_healthy"`
	Queues          []QueueDepth `json:"queues"`
	VoiceChatURL    string       `json:"voice_chat_url"`
	// SwapOpen / SwapDetail carry the brain-swap window state (the same
	// swap-window.json the machine panel reads) so the lightweight header can
	// render "Engine paused — swap window open" in a warn tone instead of a
	// false red "Engine unreachable" while the brain is intentionally out.
	SwapOpen   bool   `json:"swap_open"`
	SwapDetail string `json:"swap_detail"`
}

// Voice service ports (scripts/voice_service.py): 8100 is plain HTTP (used
// by the Home Assistant integration), 8443 is the HTTPS listener that
// browser clients use for the /voice/chat UI.
const (
	voiceHTTPPort  = ":8100"
	voiceHTTPSPort = ":8443"
)

// voiceChatURLFromHost builds the voice chat link from the Host header the
// browser used to reach the dashboard, so it works from any machine on the
// LAN (the old hardcoded localhost:8100 only worked from this box).
//
// Browsers only expose the microphone in secure contexts (HTTPS or
// localhost): remote hosts get the HTTPS link, while localhost keeps plain
// HTTP — it is already a secure context and skips the self-signed cert
// warning when using the UI on this box.
func voiceChatURLFromHost(host string) string {
	h := host
	if p, _, err := net.SplitHostPort(host); err == nil {
		h = p
	}
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		if h == "::1" {
			h = "[::1]"
		}
		return "http://" + h + voiceHTTPPort + "/voice/chat"
	}
	return "https://" + h + voiceHTTPSPort + "/voice/chat"
}

// terminalPort is where the web-terminal service listens.
const terminalPort = "7444"

func handleTerminal(w http.ResponseWriter, r *http.Request) {
	h := r.Host
	if p, _, err := net.SplitHostPort(h); err == nil {
		h = p
	}
	http.Redirect(w, r, "https://"+net.JoinHostPort(strings.Trim(h, "[]"), terminalPort)+"/", http.StatusFound)
}

// Server holds the dashboard dependencies.
type Server struct {
	addr         string
	ollama       *models.Client
	engineClient *slots.Client
	historyPath  string
	amqpURL      string
	rabbitConn   *queue.Conn // persistent connection for peeking at pending jobs
	rabbitMu     sync.Mutex  // guards rabbitConn (lazy reconnect replaces it)
	authOn       bool        // DASHBOARD_AUTH=on — Discord OAuth login (mu-9)
	// mcpTokens is the bearer token file POST /mcp authenticates against
	// (jmc-5, card jmc-3's file). Re-read on mtime change; nil falls back
	// to the default path so a dashboard built without the env var still
	// works when the file is where jmc-3 puts it.
	mcpTokens *tokenCache
	mcpOnce   sync.Once
	kanban    *kanbanState
	redis     *redis.Client // live job streams (nil = file-tail fallback)
	// Message board (channels.go, plg-18): the read model over Redis
	// (nil = the board is unavailable, the endpoints answer 503) and the
	// owner-post publisher stub the tests install.
	board       *msgboard.Board
	boardEvents boardEvents
	plans       *plansState
	// planEvents publishes a plan upload's events (pf-5). Nil = publish
	// through RabbitMQ (serverEvents); the tests install a stub.
	planEvents planEvents
	secrets    *secretsState
	// logRedact scrubs secret values from everything the job-log serve
	// path returns (redact.go). Swapped atomically: handlers read it
	// concurrently, a secret add/remove refreshes it.
	logRedact    atomic.Pointer[logRedactor]
	users        *usersState // the /users page and its API (mu-6)
	improvements *improvementsState
	notes        *notesState
	// transcriptRefs resolves jobs.transcript_ref for the job page
	// (runner-transcript-ref). Nil = no JARVIS_PG_DSN: no transcript link.
	transcriptRefs transcriptLooker

	// Settings API (pf-1, plan-flow upgrades): the plan-flow defaults
	// file (<dataDir>/settings.json) and the model registry PUT
	// validates the submitted settings against ($DASHBOARD_MODELS_FILE).
	settingsPath string
	modelsPath   string
	// Plugin host (plg-7): the base URL of plugind ($PLUGIND_URL; empty =
	// not configured, every host call answers 502) and the publisher the
	// config PUT announces through (nil = the broker path in plugins.go;
	// tests install a stub).
	plugindURL   string
	pluginEvents pluginEvents
	// usersPath (mu-8): the users store the /settings per-user section
	// reads — $JARVIS_USERS_FILE, else <dataDir>/users.json.
	usersPath string

	// Machine panel (machine.go): the endpoints the panel probes for the
	// loaded models, VRAM and the swap-window state file.
	engineURL     string
	engineAuthKey string // Bearer key for the Strata brain's /v1/* (empty = llama.cpp)
	igpuURL       string
	artURL        string
	// The voice-call engines the Machine panel's voice card probes
	// (machine.go): three alternatives, only one of which VOICE_CALL_ENGINE
	// configures, so all three are probed and the one that answers is named.
	voiceMoshiURL  string
	voiceEngineURL string
	voiceChatURL   string
	nvidiaURL      string
	resourcedURL   string // measured-VRAM overlay (EVB-28)
	// prometheusURL (uix-10): the metrics store behind the /resources GPU
	// sparkline — GET /api/resources/history range-queries it.
	prometheusURL string
	swapLog       string
	windowPath    string
	httpClient    *http.Client
	// prober (MVW, machines.go): the endpoint set gatherMachines probes for
	// the /machines page and its /api/machines feed. Built once from the
	// environment at startup; tests install a stub pointed at httptest.
	prober Prober

	// Pre-compiled templates (parsed once at startup).
	tmpl *template.Template

	// State cache: avoid re-reading the JSONL file on every refresh.
	stateMu    sync.Mutex
	stateCache DashboardState
	stateTime  time.Time

	// List caches for the paginated sections: the full distinct denied list
	// and the full distinct recent-jobs list, each refreshed at most every
	// 10s (longer than the state cache — they scan the whole history file).
	listMu      sync.Mutex
	deniedCache []ApprovalInfo
	deniedAt    time.Time
	recentCache []JobRecord
	recentAt    time.Time
}

// metricsURL is the Grafana URL the shared nav's "Metrics" link points
// at — the Home AI GPU / CPU / memory / model dashboard on :3000. The
// LAN address by default (standing rule: never localhost in anything
// user-visible); JARVIS_GRAFANA_URL overrides it.
func metricsURL() string {
	if u := strings.TrimSpace(os.Getenv("JARVIS_GRAFANA_URL")); u != "" {
		return u
	}
	return "http://111.1.2.27:3000/d/home-ai-dashboard"
}

// New creates a dashboard server.
// New builds the dashboard server. It fails when the stack names no
// broker: the queue resolver's error is returned unchanged so the caller
// can print it verbatim (JDB t6).
func New() (*Server, error) {
	addr := os.Getenv("DASHBOARD_ADDR")
	if addr == "" {
		addr = defaultAddr
	}

	home, err := os.UserHomeDir()
	if err != nil {
		home = "/home/agent"
	}
	historyDir := os.Getenv("JARVIS_DATA_DIR")
	if historyDir == "" {
		historyDir = filepath.Join(home, ".local", "share", "jarvis")
	}
	historyPath := filepath.Join(historyDir, "jobs.jsonl")

	// The model registry PUT /api/settings validates against. Services
	// read config only from the deploy tree (CLAUDE.md), so the default
	// is the deploy checkout's registry; the dashboard container mounts
	// that directory read-only (docker-compose.yml).
	modelsPath := os.Getenv("DASHBOARD_MODELS_FILE")
	if modelsPath == "" {
		modelsPath = "/home/agent/deploy/ai-agent-build/config/models.yaml"
	}

	// The plugin host (plg-7). No default on purpose: an unset
	// PLUGIND_URL makes /api/plugins answer 502 rather than guess a
	// host that may not exist; the compose service sets
	// http://plugind:9120.
	plugindURL := os.Getenv("PLUGIND_URL")

	// The users store the /settings per-user section (mu-8) reads:
	// $JARVIS_USERS_FILE, else the data dir's users.json.
	usersPath := os.Getenv("JARVIS_USERS_FILE")
	if usersPath == "" {
		usersPath = filepath.Join(historyDir, "users.json")
	}

	// The broker URL is resolved by internal/queue — the same source the
	// connection dials — so the dashboard cannot silently fall back to a
	// broker nobody configured (JDB t6). An unconfigured stack fails to
	// start with the resolver's own message instead.
	amqpURL, err := queue.ResolveURL()
	if err != nil {
		return nil, err
	}

	// Machine panel endpoints (machine.go). In the compose stack the iGPU
	// helper is a host systemd unit, reached through host-gateway; the
	// defaults work when the dashboard runs on the host itself.
	engineURL := os.Getenv("ENGINE_URL")
	if engineURL == "" {
		engineURL = "http://127.0.0.1:11434"
	}
	// Strata brain (2026-12-08): its /v1/* needs the Bearer key; the file is
	// mounted read-only when present. Empty for the llama.cpp rollback.
	engineAuthKey := loadEngineAuthKey(os.Getenv("ENGINE_AUTH_FILE"))
	igpuURL := os.Getenv("IGPU_URL")
	if igpuURL == "" {
		igpuURL = "http://127.0.0.1:11435"
	}
	artURL := os.Getenv("ART_URL")
	if artURL == "" {
		artURL = "http://127.0.0.1:8120"
	}
	// The voice-call engines (Machine panel's voice card). Same shape as
	// the others: a host default, overridden by the compose service names.
	voiceMoshiURL := os.Getenv("VOICE_MOSHI_URL")
	if voiceMoshiURL == "" {
		voiceMoshiURL = "http://127.0.0.1:8124"
	}
	voiceEngineURL := os.Getenv("VOICE_ENGINE_URL")
	if voiceEngineURL == "" {
		voiceEngineURL = "http://127.0.0.1:11436"
	}
	voiceChatURL := os.Getenv("VOICECHAT_URL")
	if voiceChatURL == "" {
		voiceChatURL = "http://127.0.0.1:8125"
	}
	nvidiaURL := os.Getenv("NVIDIA_EXPORTER_URL")
	if nvidiaURL == "" {
		nvidiaURL = "http://127.0.0.1:3001"
	}
	resourcedURL := os.Getenv("RESOURCED_URL")
	if resourcedURL == "" {
		resourcedURL = "http://127.0.0.1:9104"
	}
	// The GPU history sparkline (uix-10) range-queries Prometheus. Inside
	// the compose stack it is the `prometheus` service on :9090 (the default
	// and what docker-compose.yml sets); elsewhere PROMETHEUS_URL points at
	// it — a wrong URL just makes /api/resources/history answer 502.
	prometheusURL := os.Getenv("PROMETHEUS_URL")
	if prometheusURL == "" {
		prometheusURL = "http://prometheus:9090"
	}
	stateDir := os.Getenv("JARVIS_STATE_DIR")
	if stateDir == "" {
		stateDir = filepath.Join(home, ".local", "state", "jarvis")
	}

	engineClient := slots.NewClient()

	// Live job streams: connect to Redis (where the runner publishes each
	// agent output line). Unreachable or disabled leaves it nil and the
	// live view falls back to tailing the transcript file.
	redisClient := connectRedis()

	// Message board read model (channels.go): the same Redis carries the
	// board's streams, presence and claims; nil when Redis is off.
	var boardStore *msgboard.Board
	if redisClient != nil {
		boardStore = msgboard.New(redisClient, historyDir)
	}

	// Pre-compile templates once at startup.
	// One shared function map (joblog.go) so a template that parses the
	// whole set — server start or a test — sees the same functions.
	funcMap := jobLogFuncs()
	tmpl, err := template.New("").Funcs(funcMap).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		fmt.Fprintf(os.Stderr, "dashboard: template parse error: %v\n", err)
		os.Exit(1)
	}

	s := &Server{
		addr:           addr,
		ollama:         models.NewClient(),
		engineClient:   engineClient,
		historyPath:    historyPath,
		amqpURL:        amqpURL,
		authOn:         os.Getenv("DASHBOARD_AUTH") == "on",
		tmpl:           tmpl,
		kanban:         initKanban(historyDir),
		redis:          redisClient,
		board:          boardStore,
		plans:          initPlans(historyDir),
		secrets:        initSecrets(historyDir),
		users:          initUsers(historyDir),
		improvements:   initImprovements(historyDir),
		notes:          initNotes(),
		transcriptRefs: openTranscriptLooker(),
		settingsPath:   filepath.Join(historyDir, "settings.json"),
		modelsPath:     modelsPath,
		plugindURL:     plugindURL,
		usersPath:      usersPath,
		engineURL:      engineURL,
		engineAuthKey:  engineAuthKey,
		igpuURL:        igpuURL,
		artURL:         artURL,
		voiceMoshiURL:  voiceMoshiURL,
		voiceEngineURL: voiceEngineURL,
		voiceChatURL:   voiceChatURL,
		nvidiaURL:      nvidiaURL,
		resourcedURL:   resourcedURL,
		prometheusURL:  prometheusURL,
		swapLog:        filepath.Join(stateDir, "swap.log"),
		windowPath:     filepath.Join(stateDir, "swap-window.json"),
		httpClient:     &http.Client{Timeout: probeTimeout},
		prober:         proberFromEnv(),
	}
	// The log serve path scrubs known secret values (redact.go); the
	// secrets page refreshes it whenever the store changes.
	s.secrets.onChange = s.refreshRedactor
	s.refreshRedactor()
	return s, nil
}

// connectRedis dials the Redis that carries live job output
// ($JARVIS_REDIS, defaulting to the local one; "off" disables). It
// returns nil when Redis is unreachable so the dashboard keeps working
// without it.
func connectRedis() *redis.Client {
	addr := agentjob.StreamAddr()
	if addr == "off" || addr == "none" {
		return nil
	}
	opt, err := redis.ParseURL(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "dashboard: bad JARVIS_REDIS %q: %v\n", addr, err)
		return nil
	}
	if opt.DialTimeout == 0 {
		opt.DialTimeout = time.Second
	}
	client := redis.NewClient(opt)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	err = client.Ping(ctx).Err()
	cancel()
	if err != nil {
		fmt.Fprintf(os.Stderr, "dashboard: redis %s unreachable (%v); live view falls back to the transcript file\n", opt.Addr, err)
		client.Close()
		return nil
	}
	return client
}

// StartRabbitMQ creates a persistent RabbitMQ connection for peeking at pending jobs.
// Call this after New() if you want pending job details in the dashboard.
func (s *Server) StartRabbitMQ() error {
	conn, err := queue.NewConn()
	if err != nil {
		return fmt.Errorf("dashboard rabbitmq: %w", err)
	}
	s.rabbitMu.Lock()
	s.rabbitConn = conn
	s.rabbitMu.Unlock()
	return nil
}

// CloseRabbitMQ shuts down the persistent RabbitMQ connection.
func (s *Server) CloseRabbitMQ() {
	s.rabbitMu.Lock()
	defer s.rabbitMu.Unlock()
	if s.rabbitConn != nil {
		s.rabbitConn.Close()
	}
}

// rabbit returns the persistent connection for a request path, or nil when
// the broker is unreachable. It heals the two ways the connection goes bad:
//
//   - the underlying AMQP link died (broker restart, network drop). The
//     wrapper's IsClosed only reports a close WE initiated, so every path
//     guarded by it kept poking the dead channel: the site reported
//     "RabbitMQ unreachable" forever after a blip, the queue depths came
//     back null with no error (every QueueInspect silently skipped), and
//     nothing ever reconnected — the dashboard had to be restarted (found
//     2026-12-09: broker up 9 days, zero connections from the dashboard).
//   - the broker was down when the dashboard started and StartRabbitMQ
//     failed; the dial is retried lazily here instead of staying dead until
//     the next dashboard restart.
//
// Reconnect is a no-op on a live connection and safe to call concurrently;
// this Conn is dashboard-only, so no other caller's channels are dropped.
func (s *Server) rabbit() *queue.Conn {
	s.rabbitMu.Lock()
	defer s.rabbitMu.Unlock()
	if s.rabbitConn != nil {
		if s.rabbitConn.Dead() {
			if err := s.rabbitConn.Reconnect(); err != nil {
				return nil
			}
		}
		return s.rabbitConn
	}
	conn, err := queue.NewConn()
	if err != nil {
		return nil
	}
	s.rabbitConn = conn
	return conn
}

// Serve starts the HTTP server.
func (s *Server) Serve() error {
	handler := s.handler()
	if note := s.authStartupNote(); note != "" {
		// Login-state notes go to stderr: they matter to the operator
		// running the container, not to anything scraping stdout.
		fmt.Fprint(os.Stderr, note)
	}

	server := &http.Server{
		Addr:    s.addr,
		Handler: handler,
	}

	fmt.Printf("dashboard: listening on %s", s.addr)
	return server.ListenAndServe()
}

// routes builds the dashboard's route table. Split out of Serve so the mux can
// be exercised in tests (e.g. the interactive-queue endpoints) without binding
// a port or applying auth.
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	// Shared infra endpoints (pgq-3). Public on the LAN like /healthz:
	// the block holds secret names, never values, and a node without the
	// settings file resolves its endpoints from here (internal/infra).
	mux.HandleFunc("GET /api/infra", s.handleInfra)
	// Login (mu-9): Discord OAuth code flow, logout, and the nav chip's
	// /api/me. requireLogin leaves all four open.
	mux.HandleFunc("GET /auth/login", s.handleAuthLogin)
	mux.HandleFunc("GET /auth/callback", s.handleAuthCallback)
	mux.HandleFunc("GET /auth/logout", s.handleAuthLogout)
	mux.HandleFunc("GET /api/me", s.handleMe)
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /html/lightweight", s.handleLightweightHTML)
	mux.HandleFunc("GET /html/machine", s.handleMachineHTML)
	mux.HandleFunc("GET /html/jobs-section", s.handleJobsSectionHTML)
	mux.HandleFunc("GET /html/recent-jobs", s.handleRecentJobsMore)
	mux.HandleFunc("GET /api/state", s.handleState)
	mux.HandleFunc("GET /api/jobs", s.handleJobs)
	mux.HandleFunc("GET /api/queues", s.handleQueues)
	mux.HandleFunc("GET /api/pending", s.handlePending)
	mux.HandleFunc("GET /api/dead-letters", s.handleDeadLetters)
	mux.HandleFunc("POST /api/dead-letters/{id}/requeue", s.handleDeadLetterRequeue)
	mux.HandleFunc("POST /api/dead-letters/{id}/drop", s.handleDeadLetterDrop)
	// The board outbox is the third dead-letter store (Plane writes that
	// plane-bridge's syncer could not deliver); read-only, retry stays in
	// the jarvis-board CLI.
	mux.HandleFunc("GET /api/board-outbox", s.handleBoardOutbox)
	mux.HandleFunc("GET /api/approvals", s.handleApprovals)
	mux.HandleFunc("POST /api/approvals", s.handleApprovalAction)
	mux.HandleFunc("POST /api/owner-message", s.handleOwnerMessage)
	mux.Handle("POST /api/jobs/{id}/stop", s.jobScope(s.handleJobStop))
	mux.HandleFunc("GET /api/queue", s.handleQueue)
	mux.HandleFunc("GET /api/queue/plan", s.handleQueuePlan)
	mux.HandleFunc("GET /api/cloud-workers", s.handleCloudWorkers)
	mux.HandleFunc("POST /api/cloud-workers", s.handleCloudWorkers)
	mux.HandleFunc("GET /api/workers", s.handleWorkers)
	mux.HandleFunc("GET /html/workers", s.handleWorkersHTML)
	mux.HandleFunc("GET /api/local-workers", s.handleLocalWorkers)
	mux.HandleFunc("POST /api/local-workers", s.handleLocalWorkersPost)
	mux.HandleFunc("GET /api/resources", s.handleResources)
	// The GPU history behind the /resources sparkline (uix-10): a
	// Prometheus range query, refreshed client-side every 60 s.
	mux.HandleFunc("GET /api/resources/history", s.handleResourcesHistory)
	mux.HandleFunc("GET /api/local-throughput", s.handleLocalThroughput)
	mux.HandleFunc("GET /html/local-throughput", s.handleLocalThroughputHTML)
	// Reorder and band-order act on the whole queue (they must account
	// for every ready job) — owner only; a member sees a filtered queue
	// and cannot reorder what it cannot show.
	mux.Handle("POST /api/queue/reorder", s.requireOwner(s.handleQueueReorder))
	mux.Handle("POST /api/queue/band-order", s.requireOwner(s.handleQueueBandOrder))
	mux.HandleFunc("POST /api/queue/edit", s.handleQueueEdit)
	mux.HandleFunc("POST /api/plans", func(w http.ResponseWriter, r *http.Request) { s.plans.handlePlanUpload(s, w, r) })
	mux.HandleFunc("GET /api/plans", func(w http.ResponseWriter, r *http.Request) { s.plans.handlePlanList(s, w, r) })
	mux.HandleFunc("GET /html/plans-section", func(w http.ResponseWriter, r *http.Request) { s.plans.handlePlanListHTML(s, w, r) })
	// Message board (plg-18): the /channels human panel. Reads are for
	// any logged-in viewer; posting and releasing claims are owner-only.
	mux.HandleFunc("GET /channels", s.handleChannelsPage)
	mux.HandleFunc("GET /api/channels", s.handleChannelsList)
	mux.HandleFunc("GET /api/channels/{ch}", s.handleChannelDetail)
	mux.Handle("POST /api/channels/{ch}/posts", s.requireOwner(s.handleChannelPost))
	mux.Handle("DELETE /api/claims", s.requireOwner(s.handleClaimRelease))
	mux.HandleFunc("GET /logs", s.handleLogsPage)
	mux.HandleFunc("GET /benchmarks", s.handleMoeBenchPage)
	// The /benchmarks run-a-benchmark box (benchrunsubmit.go): the reads are
	// for any logged-in viewer, the two writes — which take the brain off
	// the 4090 — are owner-only, the same gate as a channel post.
	mux.HandleFunc("GET /api/benchruns/queue", s.handleBenchQueueJSON)
	mux.HandleFunc("GET /api/benchruns/results", s.handleBenchResultsJSON)
	mux.Handle("GET /api/benchruns/logs/{dir}", s.requireOwner(s.handleBenchRunLog))
	mux.Handle("GET /api/benchruns/live", s.requireOwner(s.handleBenchLive))
	// The Models section (modelfetch.go). Owner-only: it fills the model drive
	// and shows its paths.
	mux.Handle("GET /api/models/library", s.requireOwner(s.handleModelLibrary))
	mux.Handle("GET /api/models/search", s.requireOwner(s.handleModelSearch))
	mux.Handle("GET /api/models/files", s.requireOwner(s.handleModelFiles))
	mux.Handle("POST /api/models/download", s.requireOwner(s.handleModelDownload))
	mux.Handle("POST /api/models/cancel", s.requireOwner(s.handleModelCancel))
	mux.Handle("POST /api/benchruns/submit", s.requireOwner(s.handleBenchrunSubmit))
	mux.Handle("POST /api/benchruns/cancel", s.requireOwner(s.handleBenchrunCancel))
	// The Planning tab (planningtab.go): the night planner's schedule, queue
	// and Run now button. Owner only: it takes the brain down.
	mux.Handle("GET /planning", s.requireOwner(s.handlePlanningPage))
	// The web terminal is its own HTTPS service with its own login
	// (specs/web-terminal.md); this only sends the browser there.
	mux.Handle("GET /terminal", s.requireOwner(handleTerminal))
	// The plan page shows what the night planner wrote for one plan.
	mux.Handle("GET /planning/plans/{id}", s.requireOwner(s.handlePlanningPlanPage))
	mux.Handle("GET /planning/plans/{id}/mockups/{page}", s.requireOwner(s.handlePlanningPlanMockup))
	mux.Handle("GET /api/planning", s.requireOwner(s.handlePlanningJSON))
	mux.Handle("POST /api/planning/run-now", s.requireOwner(s.handlePlanningRunNow))
	mux.Handle("POST /api/planning/schedule", s.requireOwner(s.handlePlanningSchedule))
	mux.Handle("GET /api/mockups", s.requireOwner(s.handleMockupList))
	mux.Handle("POST /api/mockups", s.requireOwner(s.handleMockupCreate))
	mux.Handle("POST /api/mockups/{id}/pick", s.requireOwner(s.handleMockupPick))
	mux.Handle("GET /mockups/{id}/{side}", s.requireOwner(s.handleMockupPage))
	mux.HandleFunc("GET /stats", s.handleStatsPage)
	mux.HandleFunc("GET /map", s.handleMapPage)
	mux.HandleFunc("GET /api/map", s.handleMapAPI)
	mux.HandleFunc("GET /api/map/health", s.handleMapHealth)
	mux.HandleFunc("GET /api/map/spec/{id}", s.handleMapSpec)
	mux.HandleFunc("GET /api/engine/logs", s.handleEngineLogs)
	// Job detail routes are per-record: a member asking for another
	// user's job gets 404, not the record (docs/multi-user.md §6).
	mux.Handle("GET /jobs/{id}", s.jobScope(s.handleJobLog))
	mux.Handle("GET /html/jobs/{id}", s.jobScope(s.handleJobLogHTML))
	mux.Handle("GET /api/jobs/{id}/log/stream", s.jobScope(s.handleJobLogStream))
	mux.Handle("GET /api/jobs/{id}/live", s.jobScope(s.handleJobLive))

	// Kanban board routes.
	mux.Handle("GET /secrets", s.requireOwner(s.secrets.handleSecretsPage(s)))
	mux.Handle("GET /api/secrets", s.requireOwner(s.secrets.handleSecretsList))
	mux.Handle("POST /api/secrets", s.requireOwner(s.secrets.handleSecretsAdd))
	mux.Handle("DELETE /api/secrets/{name}", s.requireOwner(s.secrets.handleSecretsRemove))

	// MCP tokens (dash-mcp-token-button): mint, list and revoke the bearer
	// tokens POST /mcp authenticates against, from the browser instead of
	// the CLI. Owner-only, same gate as secrets/users above. The token is
	// returned once by POST /api/mcp-tokens and never stored or shown again
	// (only its sha256 goes into the token file, via jobops.AddToken).
	mux.Handle("GET /mcp-tokens", s.requireOwner(s.handleMCPTokensPage))
	mux.Handle("GET /api/mcp-tokens", s.requireOwner(s.handleMCPTokensList))
	mux.Handle("POST /api/mcp-tokens", s.requireOwner(s.handleMCPTokensAdd))
	mux.Handle("DELETE /api/mcp-tokens/{caller}", s.requireOwner(s.handleMCPTokensRevoke))

	// Multi-user (mu-6): the /users page — the owner's "Add user" flow —
	// and its API. The token POSTed to /api/users goes straight to the
	// secrets store as discord-bot-<id>; nothing here ever returns it.
	mux.Handle("GET /users", s.requireOwner(s.users.handleUsersPage(s)))
	mux.Handle("GET /api/users", s.requireOwner(s.users.handleUsersList))
	mux.Handle("POST /api/users", s.requireOwner(s.users.handleUsersAdd))
	mux.Handle("POST /api/users/{id}/test", s.requireOwner(s.users.handleUsersTest))

	// Improve loop (phase 2): the owner's proposal-approval page.
	mux.HandleFunc("GET /improvements", s.improvements.handleImprovementsPage(s))
	// The notes viewer: the agent's notes tree, readable and linkable, so a
	// job can link its notes instead of saying "see notes".
	mux.HandleFunc("GET /errors", s.handleErrorsPage)
	// The failed band on the Queue page is a count; this is where the
	// owner clicks it to see which jobs failed and why.
	mux.HandleFunc("GET /failed", s.handleFailedPage)
	// The parked count on the Queue page is one merged "held" number; this
	// is where the owner clicks it to see which jobs are parked and why —
	// the pile the improve rounds keep finding work hiding in.
	mux.HandleFunc("GET /parked", s.handleParkedPage)
	// Waiting page: what is stuck or waiting, and the buttons that resolve
	// it. Acting on a job is owner-only.
	mux.HandleFunc("GET /waiting", s.handleWaitingPage)
	mux.Handle("POST /api/waiting/resolve", s.requireOwner(s.handleWaitingResolve))
	// Jobs' questions to their owner; each user sees and answers their own.
	mux.HandleFunc("GET /api/questions", s.handleQuestions)
	mux.HandleFunc("POST /api/questions/answer", s.handleQuestionAnswer)
	// The resources page (uix-7): machine cards with VRAM/RAM bars. The
	// page fetches /api/resources (uix-6) client-side every 5 s.
	mux.HandleFunc("GET /resources", s.handleResourcesPage)
	// Machines view (MVW): the server-rendered page and its JSON feed —
	// the page's first paint comes from gatherMachines, its 3 s poll
	// redraws from /api/machines.
	mux.HandleFunc("GET /machines", s.handleMachinesPage)
	mux.HandleFunc("GET /api/machines", s.handleMachinesAPI)
	mux.HandleFunc("GET /notes", s.notes.handleNotesIndex(s))
	mux.HandleFunc("GET /notes/{path...}", s.notes.handleNotesFile(s))
	mux.HandleFunc("POST /api/improvements/{id}/decide", s.improvements.handleImprovementDecide(s))
	mux.HandleFunc("GET /kanban", s.kanban.handleKanbanBoardPage(s))
	mux.HandleFunc("POST /api/kanban/epics", s.kanban.apiCreateEpic)
	mux.HandleFunc("GET /api/kanban/epics", s.kanban.apiListEpics)
	mux.HandleFunc("DELETE /api/kanban/epics/{id}", s.kanban.apiDeleteEpic)
	mux.HandleFunc("PATCH /api/kanban/epics/{id}", s.kanban.apiUpdateEpic)
	mux.HandleFunc("POST /api/kanban/tasks", s.kanban.apiCreateTask)
	mux.HandleFunc("GET /api/kanban/tasks", s.kanban.apiListTasks)
	mux.HandleFunc("DELETE /api/kanban/tasks/{id}", s.kanban.apiDeleteTask)
	mux.HandleFunc("PATCH /api/kanban/tasks/{id}", s.kanban.apiUpdateTask)
	mux.HandleFunc("POST /api/kanban/subtasks", s.kanban.apiCreateSubTask)
	mux.HandleFunc("PATCH /api/kanban/subtasks/{id}", s.kanban.apiToggleSubTask)
	mux.HandleFunc("GET /api/kanban/subtasks", s.kanban.apiListSubTasks)
	mux.HandleFunc("POST /api/kanban/comments", s.kanban.apiCreateComment)
	mux.HandleFunc("GET /api/kanban/comments", s.kanban.apiListComments)
	mux.HandleFunc("DELETE /api/kanban/comments/{id}", s.kanban.apiDeleteComment)
	mux.HandleFunc("GET /api/kanban/models", s.kanban.apiListModels)
	mux.HandleFunc("GET /api/nobrakes/audit", s.handleNobrakesAudit)

	// Job operations audit (jmc-7): what the MCP write tools and the
	// jarvis-jobs CLI attempted, who attempted it and whether jobops said
	// yes. Owner only — it is a record of other people's calls, and the
	// /settings "Job changes" card reads it.
	mux.Handle("GET /api/jobops/audit", s.requireOwner(s.handleJobopsAudit))

	// Plan-flow defaults (pf-1): GET returns <dataDir>/settings.json
	// (the package defaults when the file is missing), PUT validates
	// the body against the model registry, saves and returns it.
	mux.Handle("GET /api/settings", s.requireOwner(s.handleSettingsGet))
	mux.Handle("PUT /api/settings", s.requireOwner(s.handleSettingsPut))
	// Settings sections API (uix-3): GET lists the core sections with their
	// current values, PUT updates one section's keys.
	mux.Handle("GET /api/settings/sections", s.requireOwner(s.handleSettingsSectionsGet))
	mux.Handle("PUT /api/settings/sections/{id}", s.requireOwner(s.handleSettingsSectionPut))
	// The settings page (pf-2): the plan-flow defaults form, whose Save
	// posts to PUT /api/settings above.
	mux.Handle("GET /settings", s.requireOwner(s.handleSettingsPage))
	// Plugin host (plg-7): the manifests+status passthrough and one
	// plugin's switch/values PUT (the /settings Plugins section saves
	// through it, not through the whole-form PUT above).
	mux.Handle("GET /api/plugins", s.requireOwner(s.handlePluginsProxy))
	mux.Handle("PUT /api/settings/plugins/{id}", s.requireOwner(s.handlePluginConfigPut))

	// Elements episode API (owner only): list the shared episode store,
	// proxy run/redo to the elements service, serve episode files, and
	// choose Claudia's generated voice.
	mux.Handle("GET /api/elements", s.requireOwner(s.handleElementsList))
	mux.Handle("POST /api/elements/{slug}/run", s.requireOwner(s.handleElementsRun))
	mux.Handle("POST /api/elements/{slug}/stages/{stage}/redo", s.requireOwner(s.handleElementsRedo))
	mux.Handle("GET /api/elements/{slug}/file/{path...}", s.requireOwner(s.handleElementsFile))
	mux.Handle("POST /api/elements/{slug}/voices/choose", s.requireOwner(s.handleElementsVoiceChoose))

	// Photo pipeline for the gallery page (the art service's page, on its
	// own origin): expand a basic prompt with the thinking mind, and queue
	// a photo job (with an optional uploaded reference image).
	mux.HandleFunc("POST /api/photo/assist", s.handlePhotoAssist)
	mux.HandleFunc("POST /api/photo/jobs", s.handlePhotoJobs)
	mux.HandleFunc("OPTIONS /api/photo/assist", s.handlePhotoAssist)
	mux.HandleFunc("OPTIONS /api/photo/jobs", s.handlePhotoJobs)
	// ServeMux cleans . and .. before routing. Check elements file paths
	// first so both literal and encoded traversal answer 400, while the
	// owner gate still decides whether the caller may see the error.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if invalidElementsRequestPath(r) {
			s.requireOwner(func(w http.ResponseWriter, r *http.Request) {
				respondJSONStatus(w, map[string]string{"error": "invalid elements path"}, http.StatusBadRequest)
			}).ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// handleSettingsGet serves the plan-flow defaults (pf-1). A missing
// settings file answers with the package defaults, so the endpoint works
// on a fresh install.
func (s *Server) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	st, err := settings.Load(s.settingsPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	respondJSON(w, st)
}

// handleSettingsPut validates the submitted settings against the model
// registry (ids exist, enabled, right role), saves them to
// <dataDir>/settings.json and returns the saved document. Keys the body
// omits keep their stored value (defaults on a fresh install). The registry
// is loaded per request so a registry merge is picked up without a
// restart; an unreadable registry is a 500, a rejected document a 400.
func (s *Server) handleSettingsPut(w http.ResponseWriter, r *http.Request) {
	// Start from the stored settings, not the defaults: a client that
	// omits keys keeps their stored value. A file that does not parse
	// falls back to the defaults (GET answers the load error separately).
	st, err := settings.Load(s.settingsPath)
	if err != nil {
		st = settings.Default()
	}
	if err := json.NewDecoder(r.Body).Decode(&st); err != nil {
		http.Error(w, "invalid JSON body: "+err.Error(), http.StatusBadRequest)
		return
	}
	// The main settings form never sends "plugins" (the per-plugin
	// switches are edited on their own page), so without this the save
	// would wipe the stored plugin config. Carry the stored map into the
	// decoded document; a body that does include "plugins" wins.
	if st.Plugins == nil {
		if stored, err := settings.Load(s.settingsPath); err == nil {
			st.Plugins = stored.Plugins
		}
	}
	reg, regErr := registry.Load(s.modelsPath)
	if regErr != nil {
		http.Error(w, "model registry unavailable: "+regErr.Error(), http.StatusInternalServerError)
		return
	}
	if err := st.Validate(reg); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := settings.Save(s.settingsPath, st); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	respondJSON(w, st)
}

// authStartupNote is what the dashboard says about the login state as it
// starts, or "" when there is nothing worth saying (mu-9). The case that
// matters: DASHBOARD_AUTH=on without the Discord OAuth secrets — gated
// pages answer a setup page naming the missing secrets, so the operator
// knows exactly what to add.
func (s *Server) authStartupNote() string {
	if !s.authOn {
		return ""
	}
	if _, _, err := s.oauthCreds(); err != nil {
		return "dashboard: DASHBOARD_AUTH=on but Discord OAuth is not configured: " +
			err.Error() + " — gated pages answer a setup page until it is\n"
	}
	return "dashboard: Discord OAuth login on (DASHBOARD_AUTH=on); session secret: " +
		secretSessionKey + "\n"
}

// handler is the dashboard's full HTTP handler: the routes behind the
// login gate (mu-9). The gate is always wrapped — with DASHBOARD_AUTH off
// it injects the default owner (the LAN bypass of docs/multi-user.md §7)
// and nothing else changes.
func (s *Server) handler() http.Handler {
	mux := http.NewServeMux()
	// POST /mcp is registered outside requireLogin on purpose: an MCP
	// client is a program with no Discord session and no cookies, so the
	// session gate would only ever redirect it. The route carries its own
	// bearer check (requireMcpToken) instead.
	mux.Handle("POST /mcp", s.requireMcpToken(s.mcpServer()))
	mux.Handle("/", s.requireLogin(s.routes()))
	return mux
}

// mcpTokenCache returns the token file cache, built on first use.
func (s *Server) mcpTokenCache() *tokenCache {
	s.mcpOnce.Do(func() {
		if s.mcpTokens == nil {
			s.mcpTokens = newTokenCache(mcpTokenPath())
		}
	})
	return s.mcpTokens
}

// handleHealthz reports liveness without credentials (see basicAuth). It
// answers 200 as long as the process is up; it touches no backend.
func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, "ok")
}

// handleIndex serves the static shell. It touches no backend so the first
// paint is instant; every section loads itself via HTMX. The only data
// rendered server-side is the photo gallery URL (the art service's gallery
// page, linked from the queue section) — the same URL the photo DM captions
// carry (art.GalleryURL).
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "index.html", map[string]any{"GalleryURL": art.GalleryURL()}); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	buf.WriteTo(w)
}

// gatherLightweight collects only fast, always-fresh data (health + queue depths).
// It skips the expensive JSONL scan and pending queue peek.
func (s *Server) gatherLightweight() LightweightState {
	var st LightweightState
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		depths, err := s.getQueueDepths()
		if err != nil {
			fmt.Printf("dashboard: rabbitmq unreachable: %v\n", err)
		}
		st.Queues = depths
	}()
	go func() { defer wg.Done(); st.OllamaHealthy = s.ollama.Healthcheck() }()
	go func() { defer wg.Done(); st.RabbitMQHealthy = s.checkRabbitMQ() }()
	wg.Wait()
	// Swap-window context for the header engine dot (same swap-window.json the
	// machine panel reads). A local file read, not a network probe — cheap enough
	// to do inline. Without it the header renders a false red "Engine unreachable"
	// while the brain is intentionally out for a window (the 2026-12-13/14
	// postmortem); with it the header shows a warn "Engine paused — swap window
	// open". A file that exists but does not parse still counts as open (see
	// readSwapWindow): a truncated read should say "window", not "brain down".
	st.SwapOpen, st.SwapDetail, _ = readSwapWindow(s.windowPath)
	return st
}

func (s *Server) handleLightweightHTML(w http.ResponseWriter, r *http.Request) {
	data := s.gatherLightweight()
	data.VoiceChatURL = voiceChatURLFromHost(r.Host)
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "lightweight-content", data); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	buf.WriteTo(w)
}

// Paginated sections render on load and on "Load more" only — a periodic
// refresh would reset the list to its first page, so the shell triggers
// these endpoints once (see templates/index.html).

func (s *Server) handleJobsSectionHTML(w http.ResponseWriter, r *http.Request) {
	s.renderPage(w, "jobs-section", s.recentJobsPage(0, r))
}

// handleRecentJobsMore appends the next window of recent jobs.
func (s *Server) handleRecentJobsMore(w http.ResponseWriter, r *http.Request) {
	s.renderPage(w, "recent-jobs-more", s.recentJobsPage(parseOffset(r), r))
}

// renderPage renders one paginated section from the pre-compiled templates.
func (s *Server) renderPage(w http.ResponseWriter, name string, page any) {
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, name, page); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	buf.WriteTo(w)
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	data := s.gatherState()
	// Members see only their own jobs (§6). Cost aggregates above the
	// lists stay global for now (follow-up: per-viewer totals).
	data.AgentJobs = s.filterAgentJobs(data.AgentJobs, r)
	data.RecentJobs = s.filterJobRecords(data.RecentJobs, r)
	respondJSON(w, data)
}

func (s *Server) handleJobs(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, s.filterJobRecords(s.recentJobsForState(r), r))
}

// jobsStateParam is the optional ?state= query parameter on GET /api/jobs.
const jobsStateParam = "state"

// recentJobsForState returns the most recent job records, newest first,
// narrowed to one status when ?state= is given.
//
// The parameter was accepted but ignored until the improve job
// jobs-api-state-filter-ignored (2026-12-21): every value — even a bogus one
// — returned the same newest 50. The contract now is:
//
//   - no ?state (or empty) -> the newest 50 records (unchanged behaviour);
//   - ?state=<s>           -> the newest 50 records whose status matches <s>,
//     case-insensitively. A value that matches nothing — a live-queue state
//     such as ready/waiting that never lands in the finished-work history, or
//     a typo — yields an empty list, not an error and not "everything".
//
// Matching is on the record's status field, whose vocabulary is the history
// store's (StatusClass): running, completed, failed, denied. The dashboard's
// canonical queue-state word "done" is accepted as an alias of "completed" —
// the two name the same finished-ok outcome and StatusClass already equates
// them — so ?state=done returns the completed jobs.
//
// Filtering happens before the 50-record cap, and reads the full deduped
// history (uniqueRecentJobs, cached 10s) rather than the newest tail, because
// the tail is dominated by running records: ?state=failed must return the
// newest 50 failed jobs, not "failed jobs among the newest 50". The unfiltered
// path keeps the cheap tail read.
func (s *Server) recentJobsForState(r *http.Request) []JobRecord {
	const limit = 50
	state := strings.TrimSpace(r.URL.Query().Get(jobsStateParam))
	if state == "" {
		return s.readRecentJobs(limit)
	}
	out := make([]JobRecord, 0, limit)
	for _, rec := range s.uniqueRecentJobs() { // newest first
		if recordMatchesState(rec.Status, state) {
			out = append(out, rec)
			if len(out) == limit {
				break
			}
		}
	}
	return out
}

// recordMatchesState reports whether a history record's status equals the
// requested state, case-insensitively, treating done and completed as the
// same finished-ok outcome.
func recordMatchesState(status, state string) bool {
	if strings.EqualFold(status, state) {
		return true
	}
	return strings.EqualFold(state, "done") && strings.EqualFold(status, "completed")
}

func (s *Server) handleQueues(w http.ResponseWriter, r *http.Request) {
	depths, err := s.getQueueDepths()
	if err != nil {
		respondJSON(w, []QueueDepth{})
		return
	}
	respondJSON(w, depths)
}

func (s *Server) gatherState() DashboardState {
	// Fetch lightweight, always-fresh data.
	depths, err := s.getQueueDepths()
	if err != nil {
		fmt.Printf("dashboard: rabbitmq unreachable: %v\n", err)
	}
	ollamaHealthy := s.ollama.Healthcheck()
	rabbitmqHealthy := s.checkRabbitMQ()
	engineSlots, _ := s.engineClient.GetSlots()

	// Get cached JSONL-based data (jobs, costs, agent jobs).
	cached := s.getCachedJobData()

	return DashboardState{
		OllamaHealthy:   ollamaHealthy,
		RabbitMQHealthy: rabbitmqHealthy,
		AgentJobs:       cached.agentJobs,
		Slots:           engineSlots,
		Queues:          depths,
		RecentJobs:      cached.jobs,
		TotalCost:       cached.totalCost,
		TotalPowerCost:  cached.totalPowerCost,
		TotalKwh:        cached.totalKwh,
		APICount:        cached.apiCount,
		LocalCount:      cached.localCount,
		WorkerMessages:  inbox.Count(),
	}
}

// cachedJobData holds the expensive-to-compute parts of the dashboard state.
type cachedJobData struct {
	jobs           []JobRecord
	agentJobs      []agentjob.Job
	totalCost      float64
	totalPowerCost float64
	totalKwh       float64
	apiCount       int
	localCount     int
}

const jobDataCacheTTL = 5 * time.Second

// getCachedJobData returns job data from cache if fresh enough,
// otherwise recomputes it. This avoids re-reading the JSONL file
// and reopening the agent job store on every dashboard refresh.
// Pending queues are NOT included here — they are fetched lazily
// via the /api/pending endpoint to keep page loads fast.
func (s *Server) getCachedJobData() cachedJobData {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	if time.Since(s.stateTime) < jobDataCacheTTL {
		return cachedJobData{
			jobs:           s.stateCache.RecentJobs,
			agentJobs:      s.stateCache.AgentJobs,
			totalCost:      s.stateCache.TotalCost,
			totalPowerCost: s.stateCache.TotalPowerCost,
			totalKwh:       s.stateCache.TotalKwh,
			apiCount:       s.stateCache.APICount,
			localCount:     s.stateCache.LocalCount,
		}
	}

	// Recompute.
	jobs := s.readRecentJobs(100)

	var totalCost, totalPowerCost, totalKwh float64
	var apiCount, localCount int
	for _, rec := range jobs {
		if rec.UseLocal {
			localCount++
		} else {
			apiCount++
			if rec.EstimatedCost > 0 {
				totalCost += rec.EstimatedCost
			} else if rec.ActualCost > 0 {
				totalCost += rec.ActualCost
			}
		}
		// Power cost is recorded on local (agent) jobs.
		totalPowerCost += rec.PowerCost
		totalKwh += rec.Kwh
	}

	var agentJobs []agentjob.Job
	if st, err := agentjob.Open(filepath.Dir(s.historyPath)); err == nil {
		agentJobs, _ = st.List()
	}

	// Update cache.
	s.stateCache.RecentJobs = jobs
	s.stateCache.AgentJobs = agentJobs
	s.stateCache.TotalCost = totalCost
	s.stateCache.TotalPowerCost = totalPowerCost
	s.stateCache.TotalKwh = totalKwh
	s.stateCache.APICount = apiCount
	s.stateCache.LocalCount = localCount
	s.stateTime = time.Now()

	return cachedJobData{
		jobs:           jobs,
		agentJobs:      agentJobs,
		totalCost:      totalCost,
		totalPowerCost: totalPowerCost,
		totalKwh:       totalKwh,
		apiCount:       apiCount,
		localCount:     localCount,
	}
}

// checkRabbitMQ verifies the broker is reachable using the persistent connection.
// rabbit() reconnects a dead link first; if no connection could be made at
// all, falls back to a dial-only check (the broker may have just come back).
func (s *Server) checkRabbitMQ() bool {
	if conn := s.rabbit(); conn != nil {
		ch := conn.Channel()
		if ch != nil {
			// Try a lightweight operation to confirm the connection is alive.
			_, err := ch.QueueInspect(queue.VoiceQueue)
			return err == nil
		}
		return true // connection exists but channel is nil; assume healthy
	}
	// Fallback: dial and close.
	conn, err := amqp.Dial(s.amqpURL)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func (s *Server) readRecentJobs(limit int) []JobRecord {
	f, err := os.Open(s.historyPath)
	if err != nil {
		return nil
	}
	defer f.Close()

	// Read only the tail of the file to avoid scanning a huge JSONL.
	lines := readJSONLTail(f, limit*3) // read a few extra to account for parse failures

	// Deduplicate by ID, keeping the last (completed/failed) record for each job.
	byID := make(map[string]JobRecord)
	for _, line := range lines {
		var rec JobRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		// mu-3: records written before the owner field existed read as
		// owned by the default owner, same rule as the job store's Get.
		if rec.Owner == "" {
			rec.Owner = agentjob.DefaultOwner
		}
		byID[rec.ID] = rec
	}

	unique := make([]JobRecord, 0, len(byID))
	for _, rec := range byID {
		unique = append(unique, rec)
	}

	// Sort by started_at descending (most recent first).
	sort.Slice(unique, func(i, j int) bool {
		return unique[i].StartedAt > unique[j].StartedAt
	})

	if len(unique) > limit {
		unique = unique[:limit]
	}
	return unique
}

// readJSONLTail reads the last ~targetLines lines from the file by seeking
// from the end. It grows the read window exponentially until it has enough
// lines or reaches the beginning of the file. This avoids scanning a
// multi-megabyte JSONL on every dashboard refresh.
func readJSONLTail(f *os.File, targetLines int) [][]byte {
	stat, err := f.Stat()
	if err != nil {
		return nil
	}
	fileSize := stat.Size()
	if fileSize == 0 {
		return nil
	}

	// Start with a window sized for ~targetLines at an estimated 256 bytes/line.
	windowSize := int64(targetLines * 256)
	if windowSize <= 0 {
		windowSize = 4096
	}

	for {
		offset := fileSize - windowSize
		if offset < 0 {
			offset = 0
		}

		f.Seek(offset, 0)
		var lines [][]byte
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 1<<20), 1<<20) // 1 MB max line
		for scanner.Scan() {
			lines = append(lines, scanner.Bytes())
		}

		if len(lines) >= targetLines || offset == 0 {
			// If we read from the middle of the file (not offset==0),
			// the first line may be partial — drop it.
			if offset > 0 && len(lines) > 0 {
				lines = lines[1:]
			}
			return lines
		}

		// Need more lines; double the window.
		windowSize *= 2
		if windowSize > fileSize {
			windowSize = fileSize
		}
	}
}

func (s *Server) readSlotQueues() []SlotQueue {
	f, err := os.Open(s.historyPath)
	if err != nil {
		return makeEmptySlotQueues()
	}
	defer f.Close()

	// Build map of running jobs by queue.
	runningByQueue := map[string]SlotQueue{}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var rec JobRecord
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
			continue
		}
		if rec.Status != "running" {
			continue
		}
		start, err := time.Parse(time.RFC3339, rec.StartedAt)
		if err != nil {
			continue
		}
		elapsed := time.Since(start).Round(time.Second)
		runningByQueue[rec.Queue] = SlotQueue{
			Name:     rec.Queue,
			Occupied: true,
			JobID:    rec.ID,
			Model:    rec.Model,
			Runtime:  elapsed.String(),
		}
	}

	return buildSlotQueues(runningByQueue)
}

func makeEmptySlotQueues() []SlotQueue {
	return buildSlotQueues(nil)
}

func buildSlotQueues(running map[string]SlotQueue) []SlotQueue {
	queues := []string{queue.VoiceQueue, queue.CodingQueue, queue.BackgroundQueue}
	slots := make([]SlotQueue, 0, len(queues))
	for _, q := range queues {
		if rq, ok := running[q]; ok {
			slots = append(slots, rq)
		} else {
			slots = append(slots, SlotQueue{Name: q, Occupied: false})
		}
	}
	return slots
}

func (s *Server) getQueueDepths() ([]QueueDepth, error) {
	conn := s.rabbit()
	if conn == nil {
		return nil, fmt.Errorf("rabbitmq connection not available")
	}
	ch := conn.Channel()
	if ch == nil {
		return nil, fmt.Errorf("rabbitmq channel not available")
	}

	var depths []QueueDepth
	var lastErr error
	for _, q := range queue.AllQueues {
		getCh, err := ch.QueueInspect(q)
		if err != nil {
			lastErr = err // a queue may not exist yet; only fatal if none do
			continue
		}
		depths = append(depths, QueueDepth{
			Name:  q,
			Depth: getCh.Messages,
		})
	}
	// Surface a total inspect failure: returning (nil, nil) here used to
	// render as empty queues with no log line, hiding a dead connection.
	if len(depths) == 0 && lastErr != nil {
		return nil, fmt.Errorf("queue inspect: %w", lastErr)
	}
	return depths, nil
}

// getPendingQueues peeks at pending messages in each queue.
// Uses a temporary consumer to read up to 50 messages per queue without acking.
func (s *Server) getPendingQueues() []PendingQueue {
	conn := s.rabbit()
	if conn == nil {
		return nil
	}
	ch := conn.Channel()
	if ch == nil {
		return nil
	}

	var pending []PendingQueue
	for _, qname := range queue.AllQueues {
		info, err := ch.QueueInspect(qname)
		if err != nil {
			continue
		}

		pq := PendingQueue{Name: qname, Depth: info.Messages}

		// Peek: consume without acking to read messages without removing
		// them — the cancel below requeues whatever was not re-delivered.
		// (autoAck=true used to drop up to 50 pending jobs per queue on
		// every render of this view.) Limit to 50 messages per queue to
		// avoid blocking.
		if info.Messages > 0 {
			dels, err := ch.Consume(qname, "", false, false, false, false, nil)
			if err == nil {
				for i := 0; i < info.Messages && i < 50; i++ {
					if del, ok := <-dels; ok {
						msg, err := queue.DecodeMessage(del.Body)
						if err != nil {
							continue
						}
						pj := PendingJob{
							ID:            msg.ID,
							Type:          msg.Type,
							Priority:      msg.Priority,
							Queue:         qname,
							Source:        msg.Source,
							CreatedAt:     msg.CreatedAt.Format(time.RFC3339),
							ForceAPI:      msg.ForceAPI,
							ModelOverride: msg.ModelOverride,
						}
						if p, ok := msg.Payload["prompt"]; ok {
							pj.Prompt = p
						}
						pq.Jobs = append(pq.Jobs, pj)
					}
				}
				// Cancel the consumer to stop receiving.
				ch.Cancel("", false)
			}
		}
		pending = append(pending, pq)
	}
	return pending
}

func (s *Server) handlePending(w http.ResponseWriter, r *http.Request) {
	pending := s.getPendingQueues()
	respondJSON(w, pending)
}

func (s *Server) handleApprovals(w http.ResponseWriter, r *http.Request) {
	off := parseOffset(r)
	items, info := window(s.listDeniedJobs(), off, listPageSize)
	page := ApprovalPage{Items: items, ListPage: info}
	name := "approvals"
	if off > 0 {
		name = "approvals-more"
	}
	s.renderPage(w, name, page)
}

func (s *Server) handleApprovalAction(w http.ResponseWriter, r *http.Request) {
	// Parse form or JSON body for action and id.
	id := r.URL.Query().Get("id")
	action := r.URL.Query().Get("action") // "approve" or "reject"
	if id == "" || (action != "approve" && action != "reject") {
		http.Error(w, "require ?id=...&action=approve|reject", http.StatusBadRequest)
		return
	}

	if action == "reject" {
		// Reject: purge the message with this ID from its queue.
		// We search all queues for a message with this ID and nack it.
		s.rejectJob(id)
		fmt.Fprint(w, "rejected")
		return
	}

	// Approve: re-enqueue the job with auto_approve set.
	// The worker will pick it up and the approval gate will pass.
	s.approveJob(id)
	fmt.Fprint(w, "approved")
}

// handleOwnerMessage stores a message for the agent (the "talk to the
// worker" box). The message sits in the inbox until the agent's next loop
// step: the owner-message hook injects it into the running session's
// context, or the runner folds it into the next round's prompt when no job
// is running. Responds with a small HTML fragment for the HTMX target.
func (s *Server) handleOwnerMessage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.Message) == "" {
		http.Error(w, "empty message", http.StatusBadRequest)
		return
	}
	if _, err := inbox.Send(body.Message); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if id := s.currentAgentJobID(); id != "" {
		fmt.Fprintf(w, "Sent — the agent working on <code>%s</code> picks it up at its next step. ",
			template.HTMLEscapeString(id))
	} else {
		fmt.Fprint(w, "Queued — no job is running; the next round starts with it. ")
	}
	fmt.Fprintf(w, "<span class=\"muted\">%d waiting</span>", inbox.Count())
}

// handleJobStop stops a running job (the Stop button on the job page). It
// writes the stop-signal file the runner's signal watcher polls; the
// watcher kills the round and parks the job, so the agent-run loop skips to
// the next work. If the watcher does not act in time (an old runner binary
// or the round already ending) the job is parked directly. Responds with an
// HTML fragment for the page's fetch handler.
func (s *Server) handleJobStop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !agentjob.ValidID(id) {
		http.Error(w, "bad job id", http.StatusBadRequest)
		return
	}
	st, err := agentjob.Open(filepath.Dir(s.historyPath))
	if err != nil {
		http.Error(w, "could not open the job store", http.StatusInternalServerError)
		return
	}
	j, err := st.Get(id)
	if err != nil {
		http.Error(w, "no such job", http.StatusNotFound)
		return
	}
	switch j.Status {
	case agentjob.Parked:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "Already parked — re-queue it to run it again.")
		return
	case agentjob.Running, agentjob.Claimed:
		// fall through — request the stop
	default:
		http.Error(w, "job is not running", http.StatusConflict)
		return
	}
	if err := os.WriteFile(jarvisConfDir()+"/stop-signal", nil, 0o644); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The watcher polls every second, so a live runner parks the job well
	// inside this window; it is only the fallback wait.
	parked := false
	for i := 0; i < 10 && !parked; i++ {
		if j, err := st.Get(id); err == nil && j.Status == agentjob.Parked {
			parked = true
		} else {
			time.Sleep(250 * time.Millisecond)
		}
	}
	if !parked {
		// The watcher did not act: park the store entry directly. If the
		// job finished meanwhile this is a no-op or a refusal — either way
		// the status below reports the truth.
		st.Stop(id)
		if j, err := st.Get(id); err == nil {
			parked = j.Status == agentjob.Parked
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if parked {
		fmt.Fprintf(w, "Stopped — <code>%s</code> is parked out of the queue; the loop skips to the next work. Re-queue it any time to run it again.",
			template.HTMLEscapeString(id))
	} else {
		fmt.Fprintf(w, "Stop requested — <code>%s</code> should park within a second.",
			template.HTMLEscapeString(id))
	}
}

// currentAgentJobID returns the id of the agent job that is running (or
// claimed) right now, or "" when none is.
func (s *Server) currentAgentJobID() string {
	st, err := agentjob.Open(filepath.Dir(s.historyPath))
	if err != nil {
		return ""
	}
	jobs, err := st.List()
	if err != nil {
		return ""
	}
	for _, j := range jobs {
		if j.Status == agentjob.Running || j.Status == agentjob.Claimed {
			return j.ID
		}
	}
	return ""
}

// listDeniedJobs reads the distinct denied jobs from the history file,
// newest first. A job writes one record per state change, so dedupe by ID
// (the map keeps the last record seen). Cached for 10s: the scan covers the
// whole file, not just the tail.
func (s *Server) listDeniedJobs() []ApprovalInfo {
	s.listMu.Lock()
	defer s.listMu.Unlock()
	if s.deniedCache != nil && time.Since(s.deniedAt) < 10*time.Second {
		return s.deniedCache
	}

	byID := make(map[string]ApprovalInfo)
	if f, err := os.Open(s.historyPath); err == nil {
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			var rec JobRecord
			if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
				continue
			}
			if rec.Status != "denied" {
				continue
			}
			byID[rec.ID] = ApprovalInfo{
				ID:            rec.ID,
				Type:          rec.Type,
				Queue:         rec.Queue,
				Model:         rec.Model,
				EstimatedCost: rec.EstimatedCost,
				InputTokens:   rec.InputTokens,
				OutputTokens:  rec.OutputTokens,
				Source:        rec.Source,
				StartedAt:     rec.StartedAt,
			}
		}
		f.Close()
	}
	denied := make([]ApprovalInfo, 0, len(byID))
	for _, ai := range byID {
		denied = append(denied, ai)
	}
	sort.Slice(denied, func(i, j int) bool {
		if denied[i].StartedAt != denied[j].StartedAt {
			return denied[i].StartedAt > denied[j].StartedAt
		}
		return denied[i].ID < denied[j].ID
	})
	s.deniedCache, s.deniedAt = denied, time.Now()
	return denied
}

// uniqueRecentJobs returns every distinct job in the history file, newest
// first (readRecentJobs already dedupes and sorts). Cached for 10s.
func (s *Server) uniqueRecentJobs() []JobRecord {
	s.listMu.Lock()
	if s.recentCache != nil && time.Since(s.recentAt) < 10*time.Second {
		out := s.recentCache
		s.listMu.Unlock()
		return out
	}
	s.listMu.Unlock()
	all := s.readRecentJobs(1 << 20)
	s.listMu.Lock()
	s.recentCache, s.recentAt = all, time.Now()
	s.listMu.Unlock()
	return all
}

// recentJobsPage is the cost cards (aggregated over the full history) plus
// one window of the distinct recent jobs.
func (s *Server) recentJobsPage(offset int, r *http.Request) RecentJobsPage {
	all := s.filterJobRecords(s.uniqueRecentJobs(), r)
	var totalCost, totalPowerCost, totalKwh float64
	var apiCount, localCount int
	for _, rec := range all {
		if rec.UseLocal {
			localCount++
		} else {
			apiCount++
			if rec.EstimatedCost > 0 {
				totalCost += rec.EstimatedCost
			} else if rec.ActualCost > 0 {
				totalCost += rec.ActualCost
			}
		}
		totalPowerCost += rec.PowerCost
		totalKwh += rec.Kwh
	}
	items, info := window(all, offset, listPageSize)
	// The store tally is a directory scan; recentJobsPage runs on page load
	// and on "Load more" only, never on a timer, so it is not cached here.
	counts := JobCounts{}
	if st, err := s.openAgentJobStore(); err == nil {
		if jobs, err := st.List(); err == nil {
			counts = countAgentJobs(s.filterAgentJobs(jobs, r))
		}
	}
	return RecentJobsPage{Items: items, TotalCost: totalCost, TotalPowerCost: totalPowerCost, TotalKwh: totalKwh, APICount: apiCount, LocalCount: localCount, Counts: counts, ListPage: info}
}

// approveJob re-enqueues a denied job with auto_approve set, so the worker
// will pass the approval gate. This is a best-effort operation.
func (s *Server) approveJob(id string) {
	// Find the denied record to reconstruct the message.
	f, err := os.Open(s.historyPath)
	if err != nil {
		return
	}
	defer f.Close()

	var target JobRecord
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var rec JobRecord
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
			continue
		}
		if rec.ID == id && rec.Status == "denied" {
			target = rec
			break
		}
	}

	if target.ID == "" {
		return
	}

	// Reconstruct a message and publish it.
	msg := queue.Message{
		ID:        id,
		Type:      target.Type,
		Priority:  5,
		Payload:   map[string]string{"auto_approve": "true"},
		CreatedAt: time.Now(),
		Source:    "dashboard",
	}
	if target.Queue != "" {
		msg.Type = target.Queue // use the queue name as the type for routing
	}
	routingKey := target.Queue + ".default"
	if conn := s.rabbit(); conn != nil {
		conn.Publish(msg, routingKey)
	}
}

// rejectJob attempts to remove a denied job's message from the queue.
// This is a best-effort operation that purges matching messages.
func (s *Server) rejectJob(id string) {
	// Find which queue the denied job is in.
	f, err := os.Open(s.historyPath)
	if err != nil {
		return
	}
	defer f.Close()

	var queueName string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var rec JobRecord
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
			continue
		}
		if rec.ID == id && rec.Status == "denied" {
			queueName = rec.Queue
			break
		}
	}

	if queueName == "" {
		return
	}

	// Connect and try to consume + nack the specific message.
	conn, err := amqp.Dial(s.amqpURL)
	if err != nil {
		return
	}
	defer conn.Close()

	ch, err := conn.Channel()
	if err != nil {
		return
	}
	defer ch.Close()

	dels, err := ch.Consume(queueName, "", false, false, false, false, nil)
	if err != nil {
		return
	}
	defer ch.Cancel("", false)

	for del := range dels {
		msg, err := queue.DecodeMessage(del.Body)
		if err != nil {
			del.Nack(false, false)
			continue
		}
		if msg.ID == id {
			del.Nack(false, false) // reject, do not requeue
			return
		}
		del.Ack(false) // put back other messages
	}
}

func respondJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// FormatDuration formats a duration string for display.
func FormatDuration(d string) string {
	if d == "" {
		return "-"
	}
	t, err := time.ParseDuration(d)
	if err != nil {
		return d
	}
	if t < time.Second {
		return t.Round(time.Millisecond).String()
	}
	return t.Round(time.Second).String()
}

// FormatCost formats a dollar amount for display.
func FormatCost(c float64) string {
	if c == 0 {
		return "-"
	}
	if c < 1 {
		return fmt.Sprintf("$%.4f", c)
	}
	return fmt.Sprintf("$%.2f", c)
}

// FormatKwh formats an energy amount for display.
func FormatKwh(kwh float64) string {
	if kwh == 0 {
		return "-"
	}
	if kwh < 1 {
		return fmt.Sprintf("%.3f kWh", kwh)
	}
	return fmt.Sprintf("%.2f kWh", kwh)
}

// StatusClass returns a CSS class for a job status. The vocabulary is the
// union of the two stores the jobs tables read: jobs.jsonl writes
// completed/failed/denied, while the agent job store writes
// ready/claimed/running/waiting/parked/paused/done/failed/skipped
// (internal/agentjob/store.go). Anything unlisted renders uncoloured.
func StatusClass(status string) string {
	switch status {
	case "completed", agentjob.Done:
		return "status-completed"
	case "failed":
		return "status-failed"
	case "running", agentjob.Claimed:
		return "status-running"
	case agentjob.Waiting:
		// Parked on external work (a capability result, a review): it is
		// not an error and not yet started, so it gets its own colour.
		return "status-waiting"
	case agentjob.Parked, agentjob.Paused:
		return "status-held"
	case agentjob.Ready:
		return "status-ready"
	case "denied":
		return "status-denied"
	case agentjob.Skipped:
		return "status-idle"
	default:
		return ""
	}
}

// WaitStatusText renders the status cell of a waiting job:
// "waiting on <corr, ...> (<age>)" — what the round is parked on and how
// long it has been (State.WaitingSince). A wait with no correlation ids
// (a manual-wake yield) shows just the age. Other statuses pass through.
// Age buckets: "45s", "12m", "2h3m", "2d2h"; an unknown since is "(?)".
func WaitStatusText(j agentjob.Job, now time.Time) string {
	if j.Status != agentjob.Waiting {
		return j.Status
	}
	age := humanAge(j.WaitingSince, now)
	if len(j.WaitOn) == 0 {
		return "waiting (" + age + ")"
	}
	return "waiting on " + strings.Join(j.WaitOn, ", ") + " (" + age + ")"
}

// waitStatus wraps WaitStatusText for templates (now = time.Now()).
func waitStatus(j agentjob.Job) string {
	return WaitStatusText(j, time.Now())
}

// humanAge renders a wait age as a short string: "45s", "12m", "2h3m",
// "2d2h". An empty or unparseable since renders as "?" rather than breaking
// the row.
func humanAge(since string, now time.Time) string {
	if since == "" {
		return "?"
	}
	t, err := time.Parse(time.RFC3339, since)
	if err != nil {
		return "?"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd%dh", int(d.Hours())/24, int(d.Hours())%24)
	}
}

// SlotRuntime formats a runtime string for the active slots display.
// Returns a human-readable string like "2m 30s".
func SlotRuntime(d string) string {
	t, err := time.ParseDuration(d)
	if err != nil {
		return d
	}
	if t < time.Second {
		return t.Round(time.Millisecond).String()
	}
	m := int(t.Minutes())
	s := int(t.Seconds()) % 60
	if m > 0 && s > 0 {
		return fmt.Sprintf("%dm %ds", m, s)
	}
	if m > 0 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%ds", s)
}

// DivCost divides a total cost by a count, returning the average.
// Used by the HTML template to compute average cost per API job.
func DivCost(total float64, count int) float64 {
	if count == 0 {
		return 0
	}
	return total / float64(count)
}

const (
	defaultLogTail = 256 << 10 // bytes sent when ?tail is not given
	maxFormatBytes = 1 << 20   // bytes parsed for the formatted view
)

// jobLogPath returns the transcript (or output) file for a job, if any.
func jobLogPath(st *agentjob.Store, id string) string {
	for _, name := range []string{"transcript.txt", "output.txt"} {
		f := filepath.Join(st.JobDir(id), name)
		if fi, err := os.Stat(f); err == nil && fi.Size() > 0 {
			return f
		}
	}
	return ""
}

// handleJobLogStream streams the raw transcript of a job without loading it
// into memory. By default only the last 256 KB are sent (?tail=N bytes;
// tail=0 sends everything), so a huge log never blocks reading.
func (s *Server) handleJobLogStream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !agentjob.ValidID(id) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	st, err := agentjob.Open(filepath.Dir(s.historyPath))
	if err != nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	filePath := jobLogPath(st, id)
	if filePath == "" {
		http.Error(w, "no log found", http.StatusNotFound)
		return
	}
	f, err := os.Open(filePath)
	if err != nil {
		http.Error(w, "could not open log", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		http.Error(w, "could not open log", http.StatusInternalServerError)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusServiceUnavailable)
		return
	}

	tail := int64(defaultLogTail)
	if v := r.URL.Query().Get("tail"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			tail = n
		}
	}
	size := fi.Size()

	// format=events serves the same tail parsed into human-readable
	// events (thoughts, tools, outcomes) instead of raw stream-json.
	if r.URL.Query().Get("format") == "events" {
		raw, _, trunc, err := readJobTail(st, id, tail)
		if err != nil {
			http.Error(w, "could not read log", http.StatusInternalServerError)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "application/json")
		h.Set("Cache-Control", "no-cache")
		h.Set("X-Log-Size", strconv.FormatInt(size, 10))
		h.Set("X-Log-Truncated", strconv.FormatBool(trunc))
		json.NewEncoder(w).Encode(struct {
			Events []LogEvent `json:"events"`
		}{Events: scrubLogEvents(s.scrub(), ParseTranscript(raw))})
		return
	}

	truncated := tail > 0 && size > tail
	if truncated {
		if _, err := f.Seek(size-tail, io.SeekStart); err != nil {
			http.Error(w, "could not seek log", http.StatusInternalServerError)
			return
		}
	}

	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	h.Set("X-Log-Size", strconv.FormatInt(size, 10))
	h.Set("X-Log-Truncated", strconv.FormatBool(truncated))

	// Redact while streaming: a known secret value (or a token pattern)
	// can straddle a chunk boundary, so each merged window holds back
	// its last holdBytes() and only the bytes before that are written —
	// a match starting inside the hold is re-evaluated against the next
	// chunk, and the residue is flushed at EOF.
	lr := s.scrub()
	hold := lr.holdBytes()
	buf := make([]byte, 32*1024)
	var carry []byte
	first := truncated // drop the partial first line after a seek
	for {
		n, err := f.Read(buf)
		chunk := buf[:n]
		if first && n > 0 {
			if i := bytes.IndexByte(chunk, '\n'); i >= 0 {
				chunk = chunk[i+1:]
				first = false
			} else {
				chunk = nil
			}
		}
		if len(chunk) > 0 {
			window := make([]byte, 0, len(carry)+len(chunk))
			window = append(window, carry...)
			window = append(window, chunk...)
			h := hold
			if h > len(window) {
				h = len(window)
			}
			safe, edge := window[:len(window)-h], window[len(window)-h:]
			if len(safe) > 0 {
				if _, werr := w.Write([]byte(lr.apply(string(safe)))); werr != nil {
					return
				}
				flusher.Flush()
			}
			carry = append(carry[:0], edge...)
		}
		if err != nil || r.Context().Err() != nil {
			if len(carry) > 0 {
				w.Write([]byte(lr.apply(string(carry))))
				flusher.Flush()
			}
			return
		}
	}
}
