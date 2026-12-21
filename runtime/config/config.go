// Package config is the runtime's one YAML config file (M2.4, card
// ELR-23): every number in the plan is a key here, never a constant in
// code. Load overlays a file on Default(); the file lives at $LOOPD_CONFIG
// (default ~/.config/jarvis/loopd.yaml) and is resolved by the caller.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Config is the runtime configuration. Every field is a key in the YAML
// file; anything not in the file keeps its default.
type Config struct {
	Engine struct {
		URL     string `yaml:"url"`
		SlotDir string `yaml:"slot_dir"`
		// Model is the registry id of the model this runtime drives
		// (card m6-2k): its suspend marker in the store gates the loop's
		// ticks, and the API's /v1/models/{id} routes act on it.
		Model string `yaml:"model"`
		// MLock declares the engine was started with --mlock (false by
		// default); loopd passes it to the client's WithMLock (card
		// m7-3h), and the ledger (M7.3) then treats resident weights as
		// pinned.
		MLock bool `yaml:"mlock"`
		// MoE split (card l3-5-config): MoEVramMB is the VRAM-hot part of
		// a MoE model's weights in MiB and MoERamMB the RAM-pinned part
		// in MiB — the unified budget (M7.3's ledger) counts the two
		// separately. llama.cpp exposes no API for the split (the same
		// reason M7.3f declares MLock), so both are declared here; 0 =
		// no MoE split, one zero = a legal partial split.
		MoEVramMB int `yaml:"moe_vram_mb"`
		MoERamMB  int `yaml:"moe_ram_mb"`
		// VLLMURL is the base URL of the OpenAI-compatible engine the
		// daemon drives (card l3-5-config; wired by the vllm-backend
		// card): when set, cmd/loopd builds the vllm backend over it
		// instead of the llama.cpp client — the Strata case, whose /v1/*
		// routes sit behind a Bearer key (see VLLMAPIKeyFile). Empty =
		// the llama.cpp path at URL.
		VLLMURL string `yaml:"vllm_url"`
		// VLLMAPIKeyFile is the path of a file holding the Bearer
		// credential for VLLMURL's /v1/* routes (Strata: the engine's
		// API key). loopd reads it at wiring time and sends
		// "Authorization: Bearer <key>" on every engine request;
		// servers that ignore auth (vLLM) are harmless. Empty (default)
		// = no Authorization header. The key value is never committed.
		VLLMAPIKeyFile string `yaml:"vllm_api_key_file"`
	} `yaml:"engine"`
	Slots []int `yaml:"slots"`
	// The chat path keys (card M5.5a): ChatSlot is the slot a chat request
	// takes first (the reserved slot, M5.2), ChatWaitMs is how long a chat
	// request waits for a slot, preempting a build tick, before the API
	// answers 503, ChatMaxTokens caps max_tokens of one chat reply and
	// ChatMaxPromptBytes caps the request body.
	ChatSlot           int `yaml:"chat_slot"`
	ChatWaitMs         int `yaml:"chat_wait_ms"`
	ChatMaxTokens      int `yaml:"chat_max_tokens"`
	ChatMaxPromptBytes int `yaml:"chat_max_prompt_bytes"`
	SnapshotMinTokens  int `yaml:"snapshot_min_tokens"`
	InlineWaitMS       int `yaml:"inline_wait_ms"`
	// SuspendGraceMs is how long a running tick may finish before a
	// suspend preempts it (card M6.2a): 0 preempts at once.
	SuspendGraceMs int `yaml:"suspend_grace_ms"`
	SpillBytes     int `yaml:"spill_bytes"`
	MaxTicks       int `yaml:"max_ticks"`
	MaxTaskTokens  int `yaml:"max_task_tokens"`
	// TickMaxTokens caps max_tokens of one tick's reply; 0 = no cap.
	TickMaxTokens int `yaml:"tick_max_tokens"`
	// Compaction of long-lived conversations (card m8-3a, M8.3): CompactAt
	// switches it on and CompactKeep sizes its keep window.
	CompactAt     int `yaml:"compact_at"`   // context tokens a long-lived conversation may reach before it is compacted; 0 = off
	CompactKeep   int `yaml:"compact_keep"` // the most-recent messages kept verbatim after compaction
	MaxBadReplies int `yaml:"max_bad_replies"`
	RepeatWarn    int `yaml:"repeat_warn"`
	RepeatFail    int `yaml:"repeat_fail"`
	// Error side-task knobs (card m8-2a, M8.2): a failed or timed-out op
	// whose error text is longer than ErrorInlineBytes, or whose identical
	// call has now failed ErrorRepeat times, is offloaded to a fix child
	// (the M8.1 spawn path) instead of inlined into the parent's context.
	// OnError selects the behaviour: "side_task" offloads, "off" keeps the
	// existing inline spill path.
	OnError            string `yaml:"on_error"`
	ErrorInlineBytes   int    `yaml:"error_inline_bytes"`
	ErrorRepeat        int    `yaml:"error_repeat"`
	MaxAcceptanceFails int    `yaml:"max_acceptance_fails"`
	// MaxStopBlocks is how many consecutive Stop hook blocks a task may
	// survive before the loop finishes it as failed with the hook's
	// last reason (card ELR-132, M4.9c) — a hook that never lets go
	// cannot loop the task forever.
	MaxStopBlocks           int      `yaml:"max_stop_blocks"`
	AfterEdit               []string `yaml:"after_edit"`
	AfterEditTimeoutSeconds int      `yaml:"after_edit_timeout_seconds"`
	// M8.4 (card m8-4a): HeartbeatSilence is how long an op may stay
	// silent before it is hung — 0 turns the heartbeat watchdog off — and
	// GPULeaseCapacity is how many NeedsGPU ops may run at once — 0 means
	// a NeedsGPU op takes no ledger lease.
	HeartbeatSilence time.Duration `yaml:"heartbeat_silence"`
	GPULeaseCapacity int           `yaml:"gpu_lease_capacity"`
	// LoopClaimPoll is the claim gate's poll fallback (card
	// loopd-doorbell-claim): loopd claims a task only on a dispatch
	// doorbell, a finished task, or this timeout — however long the
	// scheduler has been waiting without either. Default 30s.
	LoopClaimPoll time.Duration `yaml:"loop_claim_poll"`
	// LoopClaimStarveAfter is the starvation failover for the
	// coexistence gates in Step (LocalRunning, LocalOutranksLoop): a
	// driver-loop job that has been ready this long, unclaimed, is
	// claimed or ticked even while a local job runs or a local job
	// outranks the loop's queue. 0 disables the failover (the
	// pre-failover behaviour). Default 15m — the task-runner harness
	// bounds a card round at 45m (DefaultLoopdTimeout), so the
	// failover must fire well inside that.
	LoopClaimStarveAfter time.Duration `yaml:"loop_claim_starve_after"`
	// Approval is the parking the loop does for a tool call Decide wants a
	// human answer for (card ELR-107, M4.3b): the op waits
	// awaiting_approval until ApprovalExpiryHours are up, and the owner is
	// reminded from ApprovalRemindMinutes after the request. OwnerDiscordID
	// is the owner's Discord id the reminders and requests go to.
	ApprovalExpiryHours   int    `yaml:"approval_expiry_hours"`
	ApprovalRemindMinutes int    `yaml:"approval_remind_minutes"`
	OwnerDiscordID        string `yaml:"owner_discord_id"`
	Timeouts              struct {
		QuickSeconds  int `yaml:"quick_seconds"`
		NormalSeconds int `yaml:"normal_seconds"`
		MaxOpHours    int `yaml:"max_op_hours"`
		StallMinutes  int `yaml:"stall_minutes"`
	} `yaml:"timeouts"`
	InstructionFiles []string `yaml:"instruction_files"`
	Loopd            struct {
		TokenFile            string `yaml:"token_file"`
		ShutdownGraceSeconds int    `yaml:"shutdown_grace_seconds"`
		Listen               string `yaml:"listen"`
		// SessionHours is how long a /ui/ login session cookie stays
		// valid after POST /ui/login (card m9-6m); default 12.
		SessionHours int `yaml:"session_hours"`
		// TLSCert and TLSKey are the PEM certificate and key files
		// loopd serves with (card m9-6n); both default empty (plain
		// HTTP). A listen address that is not loopback requires both
		// (Validate), so /ui/ is only reachable beyond localhost over
		// HTTPS.
		TLSCert string `yaml:"tls_cert"`
		TLSKey  string `yaml:"tls_key"`
	} `yaml:"loopd"`
	// Permissions are the allow/deny rule lists the loop consults before a
	// tool call (card ELR-102). Defaults empty: with no rules the loop
	// relies on the workspace and guard checks alone.
	Permissions struct {
		Allow []PermRule `yaml:"allow"`
		Deny  []PermRule `yaml:"deny"`
	} `yaml:"permissions"`
	// Workspace is the task-worktree home (card ELR-105, M4.2e): Root is
	// the directory holding one worktree per job — the container's only
	// writable mount besides the job store and the slot dir — and Repo is
	// the git repo the worktrees are cut from. Base is the ref the
	// store-claimed jobs' worktrees are cut from (cutover; empty defaults
	// to HEAD — the deploy sets origin/main so a job never runs against
	// whatever branch the checkout happens to sit on).
	Workspace struct {
		Root string `yaml:"root"`
		Repo string `yaml:"repo"`
		Base string `yaml:"base"`
	} `yaml:"workspace"`
	// Discord is the Discord-facing behaviour (card ELR-115, M4.4e):
	// Approver starts the approver goroutine in loopd, which follows the
	// event stream and asks the owner to decide parked approvals with
	// Approve and Deny buttons. Default false: approvals stay on the API
	// until the owner opts in.
	Discord struct {
		Approver bool `yaml:"approver"`
	} `yaml:"discord"`
	// Sched is the priority and ageing of queued work (cards M5.1a, M5.2a).
	Sched Sched `yaml:"sched"`
	// Snapshot is the two-tier snapshot store (card M7.1a): the engine
	// saves and restores only inside its RAM slot dir (engine.slot_dir);
	// Snapshot.DiskDir is the durable copy a write-behind goroutine keeps
	// there. DiskDir empty (the default) means tiering is off.
	Snapshot Snapshot `yaml:"snapshot"`
	// Memory is the unified RAM budget (card M7.3a): one cap over
	// everything the runtime keeps in RAM — the snapshot tier (M7.2) and
	// the model weights in the page cache. While usage exceeds CapMB the
	// M7.3 ledger evicts in a fixed order, snapshots first and weights
	// last; LockWeights declares that the engine mlocked its resident
	// weights (Caps.MLock, card m7-3f), so the OS cannot page them out.
	Memory Memory `yaml:"memory"`
	// RepoMap is the repo map (M8.6, card m8-6f): Enabled turns the
	// repo_map tool and the child-brief map on, BriefTokens is the token
	// budget of the map a child brief carries, and CacheDir is where the
	// mapper keeps its per-commit inventory cache (empty = under the job
	// store root, wired in loopd).
	RepoMap struct {
		Enabled     bool   `yaml:"enabled"`
		BriefTokens int    `yaml:"brief_tokens"`
		CacheDir    string `yaml:"cache_dir"`
	} `yaml:"repo_map"`
	// Routes is the routing table the submit-time router reads (M9.4,
	// card m9-4a): the owner's own mapping of a job's tags or title to
	// where the work should run. It is the second step of the decision
	// order — the submitter's explicit spec fields win over it, and the
	// keyword classifier and the brain call only run when nothing here
	// matched. A file that sets 'routes:' replaces the whole list (a list
	// is not merged, as with sched.reservations); the default is no
	// routes at all, so work falls through to the classifier and the
	// default local model.
	Routes []Route `yaml:"routes"`
	// MCP is the Model Context Protocol wiring (M9.5, card m9-5b):
	// Servers is the list of local MCP servers loopd spawns as a client
	// over stdio; every tool they advertise becomes one of the runtime's
	// own ops tools. The HTTP server side (POST /mcp) needs no config.
	// Default empty: no external servers are spawned.
	MCP struct {
		Servers []MCPServer `yaml:"servers"`
	} `yaml:"mcp"`
	// Secrets is loopd's secrets store (cards m9-6k, m9-6l): Dir holds
	// the encrypted secret files (one per secret, 0600) and KeyFile the
	// 32-byte AES key that encrypts them. The API's /v1/secrets routes
	// and the Secrets page list, add and remove through the store;
	// nothing on that path ever carries a value.
	Secrets struct {
		Dir     string `yaml:"dir"`
		KeyFile string `yaml:"key_file"`
	} `yaml:"secrets"`
	// Review loop (card l1-1-config, L1.1): when a driver:loop task
	// finishes, the loop may queue a review child — a fresh task
	// conversation on a different model when one is configured and
	// healthy — whose verdict (approve, request_changes or escalate)
	// decides what happens next. ReviewEnabled switches the loop on
	// (false by default: nothing is reviewed), ReviewModel names the
	// engines entry the review child runs on (empty = same engine as the
	// task), and ReviewMaxRounds bounds the review rounds a task may go
	// through (default 2).
	ReviewEnabled   bool   `yaml:"review_enabled"`
	ReviewModel     string `yaml:"review_model"`
	ReviewMaxRounds int    `yaml:"review_max_rounds"`
	// Fix memory (card l2-1-config, L2.1): FixMemoryEnabled switches on
	// the fix-memory store the review loop consults — when a fix child is
	// queued, past fixes that worked for the same reviewer reason are
	// offered to it as hints (never truth; the fix child verifies each),
	// and later verdicts raise or lower a record's confidence. On by
	// default; a config file may turn it off with fix_memory_enabled.
	FixMemoryEnabled bool `yaml:"fix_memory_enabled"`
	// Rate keys (card l3-5-config): DefaultTPS is the fallback tokens
	// per second the scheduler estimates with until a model has been
	// measured (default 2); RateAlpha is the EMA weight of the newest
	// sample in the per-model rate table (default 0.3). 0 on either means
	// the default (Validate accepts it).
	DefaultTPS float64 `yaml:"default_tps"`
	RateAlpha  float64 `yaml:"rate_alpha"`
	// Engines is the named map of secondary engines the review loop may
	// run a review child on (card l1-1-config): each key names an engine
	// and review_model must name one of them when set. The primary engine
	// keeps its engine.url / slots keys — this map adds secondary engines
	// on top, backward compatible.
	Engines map[string]EngineDef `yaml:"engines"`
}

// EngineDef is one entry of Config.Engines (card l1-1-config): a secondary
// engine the review loop can run a review child on. URL is the engine's
// base URL and Slots the engine slots the child may take; both must be
// non-empty (Validate).
type EngineDef struct {
	URL   string `yaml:"url"`
	Slots []int  `yaml:"slots"`
}

// Route is one entry of Config.Routes (card m9-4a). Tags and Keywords are
// the two ways a rule can fire: Tags intersect the job's tags, Keywords
// occur in the job's title and instructions, both case-insensitively, and
// the first rule that matches wins. Capability names the capability-catalog
// item the work is (empty = a plain model round), Model the model that
// should serve it (empty = the runtime's default local model), and Class
// and Priority are the queue position it should take. Only the non-empty
// action fields of the winning rule fill the decision, so a rule may set
// just a capability and leave the class and priority to the defaults.
type Route struct {
	Tags       []string `yaml:"tags"`
	Keywords   []string `yaml:"keywords"`
	Capability string   `yaml:"capability"`
	Model      string   `yaml:"model"`
	Class      string   `yaml:"class"`
	Priority   int      `yaml:"priority"`
}

// RouteClasses are the queue classes a Route may set. They are the same
// classes sched.priorities carries; an empty Class is legal and means the
// rule does not touch the job's class.
var RouteClasses = []string{"fix", "build", "background"}

// MCPServer is one entry of Config.MCP.Servers (card m9-5b): Name is the
// server's handle — loopd prefixes every tool it advertises with it
// (Name_tool), so it may only carry ASCII letters, digits, '-' and '_' — and
// Command is the program loopd spawns over stdio. Args are the command's
// arguments and Env the extra environment variables in KEY=VALUE form;
// both may be empty.
type MCPServer struct {
	Name    string   `yaml:"name"`
	Command string   `yaml:"command"`
	Args    []string `yaml:"args"`
	Env     []string `yaml:"env"`
}

// Sched is the priority and ageing of queued work (card M5.1a; slot count
// and reservations, card M5.2a; the anti-thrash preemption numbers,
// card M5.3a; the context budget keys, card M5.4a). Priorities is the base priority per
// class, AgingPerMinute adds to a task's priority for every minute it has
// been waiting, and the aging cap is Floor() - 1, so aged work never
// climbs into the reserved band. Floor is the smallest MinPriority in
// Reservations, or ReservationFloor when Reservations is empty — the
// M5.1a key stays as the fallback. Slots is the engine's slot count
// (slot 0 work, slot 1 the reserved chat slot,
// docs/runtime/engine-callers.md) and Reservations is the list of
// reserved slot blocks: a file that sets 'reservations:' replaces the
// whole list (a list is not merged), and 'reservations: []' means no
// reservations. The anti-thrash keys (card M5.3a) bound how often the
// scheduler may steal a running task's slot: PriorityGap is how far above
// a running task's priority an incoming one must be to preempt it,
// MinRunMs is the minimum time a task must have been running before it is
// preemptible, and SwapBudget is the number of non-reserved preemptions
// allowed per slot in any SwapWindowMs window — 0 means no non-reserved
// preemption at all. The context budget keys (card M5.4a) size the shared
// KV pool: the brain runs --kv-unified, so all slots share ONE pool of
// ContextTokens tokens (the engine's --ctx-size), and a request that
// pushes the total over the pool drops the other slot's cache silently
// (docs/runtime/measurements.md). SharedContext turns the budget on or
// off, ContextHeadroom is the margin of tokens never handed out, and
// ReplyReserve is the room a tick may add (the model's reply and the
// tool results that follow).
type Sched struct {
	Priorities       map[string]int `yaml:"priorities"`
	AgingPerMinute   float64        `yaml:"aging_per_minute"`
	ReservationFloor int            `yaml:"reservation_floor"`
	Slots            int            `yaml:"slots"`
	Reservations     []Reservation  `yaml:"reservations"`
	PriorityGap      int            `yaml:"priority_gap"`
	MinRunMs         int            `yaml:"min_run_ms"`
	SwapBudget       int            `yaml:"swap_budget"`
	SwapWindowMs     int            `yaml:"swap_window_ms"`
	SharedContext    bool           `yaml:"shared_context"`
	ContextTokens    int            `yaml:"context_tokens"`
	ContextHeadroom  int            `yaml:"context_headroom"`
	ReplyReserve     int            `yaml:"reply_reserve"`
}

// Reservation is one block of reserved slots (card M5.2a): Slots engine
// slots are kept for work whose priority is at least MinPriority.
type Reservation struct {
	Slots       int `yaml:"slots"`
	MinPriority int `yaml:"min_priority"`
}

// Floor is the lowest reservation threshold: the smallest MinPriority in
// Reservations, or ReservationFloor when Reservations is empty (the
// M5.1a key stays as the fallback, so configs written before M5.2a keep
// their cap).
func (s Sched) Floor() int {
	if len(s.Reservations) == 0 {
		return s.ReservationFloor
	}
	f := s.Reservations[0].MinPriority
	for _, r := range s.Reservations[1:] {
		if r.MinPriority < f {
			f = r.MinPriority
		}
	}
	return f
}

// PermRule is one allow or deny rule from the permissions config. Tool is
// the tool name and Pattern is a path.Match glob over the call's path
// argument (file tools) or command string (shell). perm.FromConfig copies
// these into perm.Rule.
type PermRule struct {
	Tool    string `yaml:"tool"`
	Pattern string `yaml:"pattern"`
}

// Snapshot is the two-tier snapshot store (card M7.1a). The engine saves
// and restores only inside its RAM slot dir (engine.slot_dir, host tmpfs);
// DiskDir is the durable copy, kept there by a write-behind goroutine that
// copies each snapshot and fsyncs it. DiskDir empty (the default) means
// tiering is off and nothing changes. WriteBehindQueue is how many pending
// copies the write-behind goroutine buffers before it blocks. RamCapMB
// (card m7-2a) bounds the total RAM the snapshots may occupy: while the
// total exceeds it, the store evicts the least recently used name that has
// a finished disk copy and is not mid-copy (waiting names first); 0 means
// no cap.
type Snapshot struct {
	DiskDir          string `yaml:"disk_dir"`
	WriteBehindQueue int    `yaml:"write_behind_queue"`
	RamCapMB         int    `yaml:"ram_cap_mb"`
}

// Memory is the unified RAM budget (card M7.3a): one cap over everything
// the runtime keeps in RAM — the snapshot tier (M7.2) and the model
// weights in the page cache. CapMB is the cap in MiB (0 means no cap);
// while usage exceeds it, the M7.3 ledger evicts in a fixed order —
// snapshots first (remove the RAM file, keep the disk copy), weights last
// (fadvise DONTNEED drops the page-cache pages; the next load re-reads
// from disk at the M0.3 reload cost). LockWeights declares that the
// engine locks its resident weights in memory (mlock, Caps.MLock, card
// m7-3f): llama.cpp exposes no API for its startup flags, so the config
// says what the engine was started with.
type Memory struct {
	CapMB       int  `yaml:"cap_mb"`
	LockWeights bool `yaml:"lock_weights"`
}

// Default returns the runtime defaults. snapshot_min_tokens is 900, the
// value decided in docs/runtime/measurements.md ("Decision:
// snapshot_min_tokens = 900") — measured, not guessed.
func Default() Config {
	var c Config
	c.Engine.URL = "http://127.0.0.1:11434"
	c.Engine.SlotDir = "/var/lib/jarvis/slots"
	// The model the runtime drives (card m6-2k): the brain's registry
	// id; its suspend marker gates the loop's ticks.
	c.Engine.Model = "brain"
	c.Slots = []int{0}
	// Chat path defaults (card M5.5a): chat takes the reserved slot 1
	// first and waits 15s for a slot (preempting a build tick) before the
	// API answers 503; one reply is capped at 1024 tokens and the request
	// body at 256 KiB.
	c.ChatSlot = 1
	c.ChatWaitMs = 15000
	c.ChatMaxTokens = 1024
	c.ChatMaxPromptBytes = 262144
	c.SnapshotMinTokens = 900
	c.InlineWaitMS = 300
	// Suspend grace (card M6.2a): a running tick may finish within 30s of
	// a suspend request before the suspend preempts it; 0 preempts at once.
	c.SuspendGraceMs = 30000
	c.SpillBytes = 8192
	c.MaxTicks = 200
	c.MaxTaskTokens = 100000
	c.TickMaxTokens = 16384
	// Compaction (card m8-3a, M8.3): opt-in — compact_at 0 leaves
	// long-lived conversations untouched; when a file turns it on, the
	// last 30 messages are kept verbatim after each compaction.
	c.CompactAt = 0
	c.CompactKeep = 30
	c.MaxBadReplies = 3
	c.RepeatWarn = 3
	c.RepeatFail = 5
	// Error side-task (card m8-2a, M8.2): on by default — a big or
	// repeated tool error becomes a fix child with one short status line
	// in the parent's context, the error text itself saved to a handle.
	c.OnError = "side_task"
	c.ErrorInlineBytes = 2048
	c.ErrorRepeat = 2
	c.MaxAcceptanceFails = 5
	c.MaxStopBlocks = 5
	c.AfterEditTimeoutSeconds = 300
	// M8.4 (card m8-4a): an op silent for 5 minutes is hung (the watchdog
	// kills its process group and returns a short result); one NeedsGPU
	// op holds the ledger lease at a time.
	c.HeartbeatSilence = 5 * time.Minute
	c.GPULeaseCapacity = 1
	c.LoopClaimPoll = 30 * time.Second
	c.LoopClaimStarveAfter = 15 * time.Minute
	c.ApprovalExpiryHours = 24
	c.ApprovalRemindMinutes = 60
	c.Timeouts.QuickSeconds = 30
	c.Timeouts.NormalSeconds = 600
	c.Timeouts.MaxOpHours = 24
	c.Timeouts.StallMinutes = 10
	c.Loopd.TokenFile = "/run/loopd/token"
	c.Loopd.ShutdownGraceSeconds = 60
	// Loopback by default (card m9-6n): a listen beyond loopback must
	// carry TLS (Validate), so the default cannot be the all-interfaces
	// ":9110". The deployment still binds ":9110" inside its container
	// through the LOOPD_ADDR env override, published on 127.0.0.1 only.
	c.Loopd.Listen = "127.0.0.1:9110"
	c.Loopd.SessionHours = 12
	c.Workspace.Root = "/var/lib/jarvis/workspaces"
	c.Workspace.Repo = "/home/agent/ai-agent-build"
	c.Workspace.Base = "HEAD"
	c.Sched.Priorities = map[string]int{
		"voice":      100,
		"chat":       90,
		"fix":        70,
		"build":      50,
		"background": 20,
	}
	c.Sched.AgingPerMinute = 0.5
	c.Sched.ReservationFloor = 90
	c.Sched.Slots = 2
	c.Sched.Reservations = []Reservation{{Slots: 1, MinPriority: 90}}
	// Anti-thrash defaults (card M5.3a): a chat at 90 may preempt a build
	// at 50 or a fix at 70, never a chat; a task must have run 30s before
	// it is preemptible; at most 3 non-reserved preemptions per slot in
	// any 10 minutes.
	c.Sched.PriorityGap = 20
	c.Sched.MinRunMs = 30000
	c.Sched.SwapBudget = 3
	c.Sched.SwapWindowMs = 600000
	// Context budget defaults (card M5.4a): the budget is on, the pool is
	// the engine's --ctx-size, 4096 tokens are never handed out (a safety
	// margin) and a tick may add up to 8192 more (the model's reply and
	// the tool results that follow).
	c.Sched.SharedContext = true
	c.Sched.ContextTokens = 131072
	c.Sched.ContextHeadroom = 4096
	c.Sched.ReplyReserve = 8192
	// Snapshot tiering (card M7.1a): off by default — the engine saves and
	// restores only in the RAM slot dir; the durable copy is opt-in via
	// snapshot.disk_dir.
	c.Snapshot.DiskDir = ""
	c.Snapshot.WriteBehindQueue = 64
	// RAM cap (card m7-2a): 8 GiB — four times the largest snapshot
	// measured (2.2 GB at 100K prompt tokens, docs/runtime/measurements.md)
	// and far under this box's ~61 GiB /dev/shm; 0 would mean no cap.
	c.Snapshot.RamCapMB = 8192
	// Unified RAM budget (card M7.3a): 32 GiB — over this box's brain
	// weights (~18.5 GB resident, docs/runtime/measurements.md) plus the
	// 2.2 GB largest snapshot measured there, and under the ~61 GiB
	// /dev/shm; the engine locks its resident weights in memory.
	c.Memory.CapMB = 32768
	c.Memory.LockWeights = true
	// Repo map (M8.6, card m8-6f): on by default — a child brief carries
	// the parent's workspace map at 2000 tokens; the per-commit cache
	// lives under the job store root when cache_dir is empty (loopd
	// wires that).
	c.RepoMap.Enabled = true
	c.RepoMap.BriefTokens = 2000
	// Secrets store (card m9-6l): under the owner's config dir, keyed by
	// a 0600 key file beside it — ~/.config/jarvis/loopd-secrets and
	// ~/.config/jarvis/loopd-secrets.key.
	if home, err := os.UserHomeDir(); err == nil {
		c.Secrets.Dir = filepath.Join(home, ".config", "jarvis", "loopd-secrets")
		c.Secrets.KeyFile = filepath.Join(home, ".config", "jarvis", "loopd-secrets.key")
	}
	// Review loop (card l1-1-config): off by default, no review model
	// (a review child runs on the task's own engine when unset), and two
	// review rounds bound the loop. No secondary engines are configured
	// until a config file names them.
	c.ReviewEnabled = false
	c.ReviewModel = ""
	c.ReviewMaxRounds = 2
	// Fix memory (card l2-1-config): on by default.
	c.FixMemoryEnabled = true
	// Rate keys (card l3-5-config): a 2 tok/s fallback estimate until a
	// model has been measured, EMA weight 0.3 on the newest sample. The
	// MoE split, VLLMURL and VLLMAPIKeyFile additions on Engine stay
	// zero (no split, no OpenAI-compatible backend).
	c.DefaultTPS = 2
	c.RateAlpha = 0.3
	return c
}

// Load reads the YAML file at path and overlays it on Default(): keys the
// file does not set keep their defaults. A missing file (or an empty one)
// returns Default() and no error; unknown keys are an error, so a typo'd
// key fails loudly instead of being silently ignored.
func Load(path string) (Config, error) {
	c := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return c, nil
		}
		return c, fmt.Errorf("config %s: %w", path, err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		if errors.Is(err, io.EOF) {
			return c, nil // empty file: all defaults
		}
		return Default(), fmt.Errorf("config %s: %w", path, err)
	}
	// What the decoder actually does with sched.priorities (card M5.1a):
	// a partial mapping merges into the existing map, so a file that sets
	// only {voice: 95} keeps the other four default classes on its own —
	// but an explicit null resets the map to nil and the defaults are
	// lost. Merge back any default class the file did not set either way,
	// so a partial priorities list only ever overrides the classes it
	// names and the five defaults are always present after Load.
	if c.Sched.Priorities == nil {
		c.Sched.Priorities = map[string]int{}
	}
	for class, base := range Default().Sched.Priorities {
		if _, ok := c.Sched.Priorities[class]; !ok {
			c.Sched.Priorities[class] = base
		}
	}
	return c, nil
}

// Validate reports a config that cannot run: slots must not be empty, no
// number may be negative, and engine.url must be set.
func (c Config) Validate() error {
	if len(c.Slots) == 0 {
		return fmt.Errorf("slots: must not be empty")
	}
	for i, s := range c.Slots {
		if s < 0 {
			return fmt.Errorf("slots[%d]: %d is negative", i, s)
		}
	}
	// Chat path keys (card M5.5a). ChatSlot must name a real slot, but
	// only when the box has more than one: with a single slot there is no
	// reserved slot, chat shares slot 0 and chat_slot is ignored, not
	// rejected — Default() has Slots [0] with ChatSlot 1 and must stay
	// valid.
	if c.ChatSlot < 0 {
		return fmt.Errorf("chat_slot: %d is negative", c.ChatSlot)
	}
	if len(c.Slots) > 1 {
		seen := false
		for _, s := range c.Slots {
			if s == c.ChatSlot {
				seen = true
				break
			}
		}
		if !seen {
			return fmt.Errorf("chat_slot: %d is not in slots", c.ChatSlot)
		}
	}
	if c.ChatWaitMs < 0 {
		return fmt.Errorf("chat_wait_ms: %d is negative", c.ChatWaitMs)
	}
	if c.ChatMaxTokens < 1 {
		return fmt.Errorf("chat_max_tokens: %d must be at least 1", c.ChatMaxTokens)
	}
	if c.ChatMaxPromptBytes < 1024 {
		return fmt.Errorf("chat_max_prompt_bytes: %d must be at least 1024", c.ChatMaxPromptBytes)
	}
	if c.Engine.URL == "" {
		return fmt.Errorf("engine.url: empty")
	}
	// MoE split (card l3-5-config): each part must be >= 0 — both zero
	// means no MoE split, one zero a legal partial split. Negative is
	// not a size.
	if c.Engine.MoEVramMB < 0 {
		return fmt.Errorf("engine.moe_vram_mb: %d is negative", c.Engine.MoEVramMB)
	}
	if c.Engine.MoERamMB < 0 {
		return fmt.Errorf("engine.moe_ram_mb: %d is negative", c.Engine.MoERamMB)
	}
	// vllm backend wiring: the key file only means something beside a
	// URL — the credential of a backend that is not selected is dead
	// config, rejected here rather than silently ignored. (A declared
	// MoE split beside vllm_url is legal but meaningless — the split
	// describes the llama.cpp backend — so the wiring warns instead.)
	if c.Engine.VLLMAPIKeyFile != "" && c.Engine.VLLMURL == "" {
		return fmt.Errorf("engine.vllm_api_key_file: set without engine.vllm_url")
	}
	// Rate keys (card l3-5-config): 0 on either is legal and means the
	// default (2 tok/s, alpha 0.3); a negative default_tps or an alpha
	// outside (0,1] is rejected.
	if c.DefaultTPS < 0 {
		return fmt.Errorf("default_tps: %v is negative", c.DefaultTPS)
	}
	if c.RateAlpha < 0 || c.RateAlpha > 1 {
		return fmt.Errorf("rate_alpha: %v outside (0,1]", c.RateAlpha)
	}
	for i, f := range c.InstructionFiles {
		if f == "" {
			return fmt.Errorf("instruction_files[%d]: empty", i)
		}
	}
	if c.SnapshotMinTokens < 0 {
		return fmt.Errorf("snapshot_min_tokens: %d is negative", c.SnapshotMinTokens)
	}
	// Snapshot tiering keys (card M7.1a). The write-behind queue must hold
	// at least one pending copy; DiskDir empty is the default and means
	// tiering is off, but when it is set it must be an absolute path and a
	// different directory from the RAM slot dir the engine saves into.
	if c.Snapshot.WriteBehindQueue < 1 {
		return fmt.Errorf("snapshot.write_behind_queue: %d must be at least 1", c.Snapshot.WriteBehindQueue)
	}
	// RAM cap (card m7-2a): 0 is legal (no cap); negative is not.
	if c.Snapshot.RamCapMB < 0 {
		return fmt.Errorf("snapshot.ram_cap_mb: %d is negative", c.Snapshot.RamCapMB)
	}
	if c.Snapshot.DiskDir != "" {
		if !filepath.IsAbs(c.Snapshot.DiskDir) {
			return fmt.Errorf("snapshot.disk_dir: %q must be an absolute path", c.Snapshot.DiskDir)
		}
		if filepath.Clean(c.Snapshot.DiskDir) == filepath.Clean(c.Engine.SlotDir) {
			return fmt.Errorf("snapshot.disk_dir: must differ from engine.slot_dir")
		}
	}
	// Unified RAM budget (card M7.3a): 0 is legal (no cap); negative is
	// not. LockWeights is a plain declaration, nothing to check.
	if c.Memory.CapMB < 0 {
		return fmt.Errorf("memory.cap_mb: %d is negative", c.Memory.CapMB)
	}
	if c.InlineWaitMS < 0 {
		return fmt.Errorf("inline_wait_ms: %d is negative", c.InlineWaitMS)
	}
	// Suspend grace (card M6.2a): 0 is legal (preempt at once); negative
	// is not.
	if c.SuspendGraceMs < 0 {
		return fmt.Errorf("suspend_grace_ms: %d is negative", c.SuspendGraceMs)
	}
	if c.SpillBytes < 0 {
		return fmt.Errorf("spill_bytes: %d is negative", c.SpillBytes)
	}
	if c.MaxTicks < 0 {
		return fmt.Errorf("max_ticks: %d is negative", c.MaxTicks)
	}
	if c.TickMaxTokens < 0 {
		return fmt.Errorf("tick_max_tokens: %d is negative", c.TickMaxTokens)
	}
	if c.MaxTaskTokens < 0 {
		return fmt.Errorf("max_task_tokens: %d is negative", c.MaxTaskTokens)
	}
	// Compaction (card m8-3a, M8.3): 0 is legal for compact_at (off);
	// a negative value is not, for either key.
	if c.CompactAt < 0 {
		return fmt.Errorf("compact_at: %d is negative", c.CompactAt)
	}
	if c.CompactKeep < 0 {
		return fmt.Errorf("compact_keep: %d is negative", c.CompactKeep)
	}
	if c.MaxBadReplies < 0 {
		return fmt.Errorf("max_bad_replies: %d is negative", c.MaxBadReplies)
	}
	if c.RepeatWarn < 0 {
		return fmt.Errorf("repeat_warn: %d is negative", c.RepeatWarn)
	}
	if c.RepeatFail < 0 {
		return fmt.Errorf("repeat_fail: %d is negative", c.RepeatFail)
	}
	// Error side-task (card m8-2a, M8.2): on_error must name a known
	// behaviour; error_inline_bytes 0 is legal (every error overflows),
	// negative is not; error_repeat counts identical failing calls, so at
	// least 1.
	if c.OnError != "off" && c.OnError != "side_task" {
		return fmt.Errorf("on_error: %q must be off or side_task", c.OnError)
	}
	if c.ErrorInlineBytes < 0 {
		return fmt.Errorf("error_inline_bytes: %d is negative", c.ErrorInlineBytes)
	}
	if c.ErrorRepeat < 1 {
		return fmt.Errorf("error_repeat: %d must be at least 1", c.ErrorRepeat)
	}
	if c.MaxAcceptanceFails < 0 {
		return fmt.Errorf("max_acceptance_fails: %d is negative", c.MaxAcceptanceFails)
	}
	if c.MaxStopBlocks < 1 {
		return fmt.Errorf("max_stop_blocks: %d must be at least 1", c.MaxStopBlocks)
	}
	if c.AfterEditTimeoutSeconds < 0 {
		return fmt.Errorf("after_edit_timeout_seconds: %d is negative", c.AfterEditTimeoutSeconds)
	}
	// M8.4 (card m8-4a): heartbeat_silence 0 turns the heartbeat watchdog
	// off and is legal; negative is not. gpu_lease_capacity 0 means
	// NeedsGPU ops take no ledger lease and is legal; negative is not.
	if c.HeartbeatSilence < 0 {
		return fmt.Errorf("heartbeat_silence: %v is negative", c.HeartbeatSilence)
	}
	if c.GPULeaseCapacity < 0 {
		return fmt.Errorf("gpu_lease_capacity: %d is negative", c.GPULeaseCapacity)
	}
	// loopd-doorbell-claim: loop_claim_poll 0 claims on every step (the
	// pre-gate behaviour, an escape hatch); negative is not.
	if c.LoopClaimPoll < 0 {
		return fmt.Errorf("loop_claim_poll: %v is negative", c.LoopClaimPoll)
	}
	// Starvation failover: loop_claim_starve_after 0 disables it (the
	// pre-failover behaviour); negative is not a way to disable it.
	if c.LoopClaimStarveAfter < 0 {
		return fmt.Errorf("loop_claim_starve_after: %v is negative", c.LoopClaimStarveAfter)
	}
	if c.ApprovalExpiryHours < 0 {
		return fmt.Errorf("approval_expiry_hours: %d is negative", c.ApprovalExpiryHours)
	}
	if c.ApprovalRemindMinutes < 0 {
		return fmt.Errorf("approval_remind_minutes: %d is negative", c.ApprovalRemindMinutes)
	}
	if c.Timeouts.QuickSeconds < 0 {
		return fmt.Errorf("timeouts.quick_seconds: %d is negative", c.Timeouts.QuickSeconds)
	}
	if c.Timeouts.NormalSeconds < 0 {
		return fmt.Errorf("timeouts.normal_seconds: %d is negative", c.Timeouts.NormalSeconds)
	}
	if c.Timeouts.MaxOpHours < 0 {
		return fmt.Errorf("timeouts.max_op_hours: %d is negative", c.Timeouts.MaxOpHours)
	}
	if c.Timeouts.StallMinutes < 0 {
		return fmt.Errorf("timeouts.stall_minutes: %d is negative", c.Timeouts.StallMinutes)
	}
	if c.Loopd.ShutdownGraceSeconds < 0 {
		return fmt.Errorf("loopd.shutdown_grace_seconds: %d is negative", c.Loopd.ShutdownGraceSeconds)
	}
	if c.Loopd.Listen == "" {
		return fmt.Errorf("loopd.listen: empty")
	}
	// Card m9-6n: a listen address that is not loopback exposes /ui/
	// beyond this machine, so it must serve HTTPS. An empty host (":9110")
	// binds every interface and counts as non-loopback.
	if !loopbackListen(c.Loopd.Listen) && (c.Loopd.TLSCert == "" || c.Loopd.TLSKey == "") {
		return fmt.Errorf("non-loopback listen requires TLS")
	}
	if c.Workspace.Root == "" {
		return fmt.Errorf("workspace.root: empty")
	}
	if c.Workspace.Repo == "" {
		return fmt.Errorf("workspace.repo: empty")
	}
	if err := validatePermRules("allow", c.Permissions.Allow); err != nil {
		return err
	}
	if err := validatePermRules("deny", c.Permissions.Deny); err != nil {
		return err
	}
	if err := validateRoutes(c.Routes); err != nil {
		return err
	}
	if err := validateMCPServers(c.MCP.Servers); err != nil {
		return err
	}
	for class, p := range c.Sched.Priorities {
		if p < 0 {
			return fmt.Errorf("sched.priorities.%s: %d is negative", class, p)
		}
	}
	if c.Sched.AgingPerMinute < 0 {
		return fmt.Errorf("sched.aging_per_minute: %v is negative", c.Sched.AgingPerMinute)
	}
	if c.Sched.ReservationFloor < 1 {
		return fmt.Errorf("sched.reservation_floor: %d must be at least 1", c.Sched.ReservationFloor)
	}
	if c.Sched.Slots < 1 {
		return fmt.Errorf("sched.slots: %d must be at least 1", c.Sched.Slots)
	}
	reserved := 0
	for i, r := range c.Sched.Reservations {
		if r.Slots < 1 {
			return fmt.Errorf("sched.reservations[%d].slots: %d must be at least 1", i, r.Slots)
		}
		if r.MinPriority < 1 {
			return fmt.Errorf("sched.reservations[%d].min_priority: %d must be at least 1", i, r.MinPriority)
		}
		reserved += r.Slots
	}
	// At least one slot must stay unreserved, or nothing could ever run
	// (card M5.2a).
	if reserved >= c.Sched.Slots {
		return fmt.Errorf("sched.reservations: %d reserved slots must be less than sched.slots %d (at least one slot must stay unreserved)",
			reserved, c.Sched.Slots)
	}
	// Anti-thrash keys (card M5.3a). Zero is legal for min_run_ms and
	// swap_budget (preempt immediately / no non-reserved preemption);
	// the gap and the window must be positive.
	if c.Sched.PriorityGap < 1 {
		return fmt.Errorf("sched.priority_gap: %d must be at least 1", c.Sched.PriorityGap)
	}
	if c.Sched.MinRunMs < 0 {
		return fmt.Errorf("sched.min_run_ms: %d is negative", c.Sched.MinRunMs)
	}
	if c.Sched.SwapBudget < 0 {
		return fmt.Errorf("sched.swap_budget: %d is negative", c.Sched.SwapBudget)
	}
	if c.Sched.SwapWindowMs < 1 {
		return fmt.Errorf("sched.swap_window_ms: %d must be at least 1", c.Sched.SwapWindowMs)
	}
	// Context budget keys (card M5.4a). The checks apply even when
	// shared_context is false: a file that sets shared_context: false
	// turns the budget off, but the numbers must still be sane so the
	// budget can be re-enabled by deleting one key.
	if c.Sched.ContextTokens < 1 {
		return fmt.Errorf("sched.context_tokens: %d must be at least 1", c.Sched.ContextTokens)
	}
	if c.Sched.ContextHeadroom < 0 {
		return fmt.Errorf("sched.context_headroom: %d is negative", c.Sched.ContextHeadroom)
	}
	if c.Sched.ContextHeadroom >= c.Sched.ContextTokens {
		return fmt.Errorf("sched.context_headroom: %d must be less than sched.context_tokens %d",
			c.Sched.ContextHeadroom, c.Sched.ContextTokens)
	}
	if c.Sched.ReplyReserve < 0 {
		return fmt.Errorf("sched.reply_reserve: %d is negative", c.Sched.ReplyReserve)
	}
	if c.Sched.ReplyReserve > c.Sched.ContextTokens-c.Sched.ContextHeadroom {
		return fmt.Errorf("sched.reply_reserve: %d must be at most sched.context_tokens - sched.context_headroom (%d)",
			c.Sched.ReplyReserve, c.Sched.ContextTokens-c.Sched.ContextHeadroom)
	}
	if _, ok := c.Sched.Priorities["background"]; !ok {
		return fmt.Errorf("sched.priorities: missing the default class %q", "background")
	}
	// The aging cap (Floor() - 1) must never sit under a base priority of
	// a class below the floor: such a class could never age above its own
	// base (card M5.1a, floor derived from the reservations list by
	// M5.2a). For integer priorities the check holds by construction; it
	// is written down so a future non-integer floor cannot break the
	// invariant silently.
	floor := c.Sched.Floor()
	for class, p := range c.Sched.Priorities {
		if p < floor && p > floor-1 {
			return fmt.Errorf("sched.priorities.%s: %d is above the cap %d (floor - 1)",
				class, p, floor-1)
		}
	}
	// Secrets store keys (card m9-6l): both paths must be set — an empty
	// dir or key file could never be opened, and the daemon should fail
	// here with a named key rather than at secrets.New.
	if c.Secrets.Dir == "" {
		return fmt.Errorf("secrets.dir: empty")
	}
	if c.Secrets.KeyFile == "" {
		return fmt.Errorf("secrets.key_file: empty")
	}
	// Review loop (card l1-1-config): review_max_rounds bounds the review
	// rounds a task may go through, so it must be at least 1; every engines
	// entry needs a non-empty url and a non-empty slots list — an entry the
	// loop could never call; and when review_model is set it must name an
	// entry of engines, or the review child could never be placed.
	if c.ReviewMaxRounds < 1 {
		return fmt.Errorf("review_max_rounds: %d must be at least 1", c.ReviewMaxRounds)
	}
	for name, e := range c.Engines {
		if e.URL == "" {
			return fmt.Errorf("engines.%s: url is empty", name)
		}
		if len(e.Slots) == 0 {
			return fmt.Errorf("engines.%s: slots is empty", name)
		}
	}
	if c.ReviewModel != "" {
		if _, ok := c.Engines[c.ReviewModel]; !ok {
			return fmt.Errorf("review_model: %q does not name an entry of engines", c.ReviewModel)
		}
	}
	return nil
}

// loopbackListen reports whether a listen address binds the loopback
// interface only: host 127.0.0.1 or ::1 (card m9-6n). Every other address
// — an empty host (":9110" binds all interfaces), 0.0.0.0, a LAN address,
// a hostname — is reachable beyond this machine and needs TLS. An address
// without a port is taken whole as the host.
func loopbackListen(listen string) bool {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		host = strings.Trim(listen, "[]")
	}
	return host == "127.0.0.1" || host == "::1"
}

// validateRoutes checks the routing table (card m9-4a): a rule needs at
// least one thing to match on — Tags or Keywords, both empty means it
// would match every job and silently swallow the ones below it — and a
// rule that sets a class must name one of RouteClasses. An empty Class is
// legal (the rule does not touch the job's class) and a rule may set no
// action field at all: it still fires on its tags and leaves the decision
// at the defaults.
func validateRoutes(routes []Route) error {
	for i, r := range routes {
		if len(r.Tags) == 0 && len(r.Keywords) == 0 {
			return fmt.Errorf("routes[%d]: must have tags or keywords", i)
		}
		if r.Class != "" && !slices.Contains(RouteClasses, r.Class) {
			return fmt.Errorf("routes[%d].class: %q must be one of %s", i, r.Class,
				strings.Join(RouteClasses, ", "))
		}
	}
	return nil
}

// validateMCPServers checks the MCP client list (card m9-5b): every
// server needs a non-empty Name and Command — a nameless or commandless
// entry could never be spawned or named — a Name may only carry ASCII
// letters, digits, '-' and '_' (it prefixes every tool the server
// advertises, and tool names stay identifiers), and every Env entry must
// be a KEY=VALUE pair (no '=' means it could never be passed to the
// spawned process).
func validateMCPServers(servers []MCPServer) error {
	for i, s := range servers {
		if s.Name == "" {
			return fmt.Errorf("mcp.servers[%d]: name is empty", i)
		}
		if !validMCPServerName(s.Name) {
			return fmt.Errorf("mcp.servers[%d].name: %q may only contain letters, digits, '-' and '_'", i, s.Name)
		}
		if s.Command == "" {
			return fmt.Errorf("mcp.servers[%d]: command is empty", i)
		}
		for j, e := range s.Env {
			if !strings.Contains(e, "=") {
				return fmt.Errorf("mcp.servers[%d].env[%d]: %q has no '=' sign", i, j, e)
			}
		}
	}
	return nil
}

// validMCPServerName reports whether name may serve as an MCP server
// handle: ASCII letters, digits, '-' and '_' only.
func validMCPServerName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// validatePermRules checks one permission list: every rule must name a
// non-empty tool and carry a pattern path.Match accepts. A malformed
// pattern is the only pattern error path.Match can return (ErrBadPattern),
// and the error names the offending rule, e.g. permissions.allow[0]. An
// empty pattern is accepted — path.Match treats it as a valid glob that
// matches only the empty string.
func validatePermRules(name string, rules []PermRule) error {
	for i, r := range rules {
		if r.Tool == "" {
			return fmt.Errorf("permissions.%s[%d]: tool is empty", name, i)
		}
		if _, err := path.Match(r.Pattern, ""); errors.Is(err, path.ErrBadPattern) {
			return fmt.Errorf("permissions.%s[%d]: bad pattern %q: %v", name, i, r.Pattern, err)
		}
	}
	return nil
}

// YAML renders the config as YAML. Marshalling a plain data struct cannot
// fail; a failure here is a bug in this package, so panic.
func (c Config) YAML() string {
	b, err := yaml.Marshal(c)
	if err != nil {
		panic(fmt.Sprintf("config: marshal: %v", err))
	}
	return string(b)
}
