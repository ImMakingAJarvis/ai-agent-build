// Package agentjob stores build work ("agent jobs") that the agent-run loop
// runs one at a time with a Claude Code session. The worker only ingests an
// agent job from RabbitMQ (writes it here, then acks), so no message is held
// unacked for the length of a round.
package agentjob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/photo"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// Job statuses.
const (
	Ready   = "ready"
	Claimed = "claimed"
	Running = "running"
	Paused  = "paused"
	Done    = "done"
	Failed  = "failed"
	Skipped = "skipped"
	// Parked: the job is defined but not in the active queue. Nightly-tagged
	// jobs (TagNightly) are stored parked when they land in the store and
	// stay parked until the NoBrakes nightly gate (internal/nobrakes.
	// AutoEnqueue) moves them to ready. Next never returns parked jobs.
	Parked = "parked"
	// Waiting: a brain round ended ON PURPOSE (Store.Yield) — the job is
	// neither done nor failed but parked on external work (e.g. an image
	// being generated on cap.image.generate). It carries WaitOn (the
	// correlation ids of the results it waits for) and WaitUntil (its
	// deadline — invariant 2: no job waits forever) and comes back to ready
	// via Store.Wake. Next never returns waiting jobs; Recover never touches
	// them (a reboot leaves a wait in place — its listeners are durable).
	Waiting = "waiting"
)

// Job classes, highest priority first. A job's class decides where it sits
// in the queue: fix jobs always run before build jobs, which always run
// before background (TASKS.md backlog) jobs — regardless of numeric
// priority, which only orders jobs within the same class.
const (
	ClassFix        = "fix"
	ClassBuild      = "build"
	ClassBackground = "background"
)

// EffectiveClass normalizes a job's class. An empty class (jobs from before
// the field existed) falls back to its source: work published from
// TASKS.md (migrate) is background, everything else the owner asked for is
// build. Unknown classes count as build so new kinds of user-requested
// work still beat the backlog.
func EffectiveClass(class, source string) string {
	switch class {
	case ClassFix, ClassBuild, ClassBackground:
		return class
	case "":
		if source == "migrate" {
			return ClassBackground
		}
		return ClassBuild
	default:
		return ClassBuild
	}
}

// ClassRank orders classes for sorting under the default band order: lower
// runs first (fix, build, background). The runtime order can differ — see
// Store.Rank and Store.BandOrder; List sorts by the runtime order.
func ClassRank(class, source string) int {
	switch EffectiveClass(class, source) {
	case ClassFix:
		return 0
	case ClassBuild:
		return 1
	default:
		return 2
	}
}

// Spec is the immutable job definition (job.json).
type Spec struct {
	ID              string    `json:"id"`
	Title           string    `json:"title"`
	Instructions    string    `json:"instructions"`
	Doc             string    `json:"doc,omitempty"` // path to job doc section
	Branch          string    `json:"branch,omitempty"`
	DependsOn       []string  `json:"depends_on,omitempty"`
	Driver          string    `json:"driver,omitempty"` // local (default), haiku, sonnet, opus, superagent or igpu
	Class           string    `json:"class,omitempty"`  // fix, build, background (see Class constants)
	Priority        int       `json:"priority"`         // higher runs first within the class
	CreatedAt       time.Time `json:"created_at"`
	Source          string    `json:"source,omitempty"`
	// Owner is the user the job belongs to (mu-3, docs/multi-user.md).
	// Empty on jobs created before the field existed — Store.Get reads
	// those as DefaultOwner (no data migration). `jarvis-jobs add
	// -owner` sets it (default $JARVIS_USER, else DefaultOwner); callers
	// that pass nothing (chat, plan upload, plane-bridge, voice) read
	// as DefaultOwner until mu-5 gives chat per-user bots.
	Owner           string    `json:"owner,omitempty"`
	ReasoningEffort string    `json:"reasoning_effort,omitempty"` // off, low, medium, high, xhigh, max
	// DiscordChannelID / DiscordMessageID identify the owner message that
	// scheduled this job. The worker reacts to that message on pickup.
	DiscordChannelID string `json:"discord_channel_id,omitempty"`
	DiscordMessageID string `json:"discord_message_id,omitempty"`

	// KanbanTaskID links the job to the kanban task it was created from
	// (NoBrakes 4/6). When set, the nightly gate reads the task's nightly
	// tag on the board as the canonical auto-eligibility source.
	KanbanTaskID string `json:"kanban_task_id,omitempty"`

	// Tags is an open set of job-level markers (job.json "tags"). Tags with
	// built-in semantics: TagNightly (NoBrakes nightly gate), TagPhoto
	// (brain-swap photo window), TagIGPUDirect (the owner's !igpu jobs),
	// TagReview / TagReviewFix (review-loop children, L1).
	Tags []string `json:"tags,omitempty"`

	// WaitOn and WaitUntil describe the job's current wait, set by Store.
	// Yield: WaitOn is the correlation id of every result the job waits for
	// (e.g. "J-img-1" on flow.J) and WaitUntil is the deadline by which the
	// job must be woken — invariant 2, no job waits forever. They are stale
	// (kept for history) once the job has been woken or finished.
	WaitOn    []string   `json:"wait_on,omitempty"`
	WaitUntil *time.Time `json:"wait_until,omitempty"`

	// ELR M1.2a — the fields a runtime task carries. All optional: a job
	// written before they existed loads with them empty. WantModel (not
	// Model) because State already has a Model field and Job embeds both
	// structs, so two fields named Model would clash.
	ParentID   string   `json:"parent_id,omitempty"`
	RootID     string   `json:"root_id,omitempty"`
	Capability string   `json:"capability,omitempty"`
	WantModel  string   `json:"want_model,omitempty"`
	Workspace  string   `json:"workspace,omitempty"`
	Acceptance []string `json:"acceptance,omitempty"`

	// ELR M5.6c — the owner's hand-made order: 0 = not pinned, n > 0 =
	// position n in the owner's order (lower first), set by Store.SetPins.
	// In List order a ready job with Pin > 0 sorts before every unpinned
	// job, pinned jobs by Pin ascending; Pin is ignored for any job that is
	// not ready. A job that leaves ready keeps the field; the next SetPins
	// clears it.
	Pin int `json:"pin,omitempty"`

	// Epic names the job's round-robin group (plan pq-2): the picker
	// serves groups least-recently-served first and keeps at most
	// PerEpicParallel of a group's jobs in flight. Empty falls back to
	// the id prefix (Spec.Group).
	Epic string `json:"epic,omitempty"`

	// MaxMinutes is the round's time budget: a round still running after
	// it is killed and the job fails with "time budget ... used up". 0 =
	// no budget. The error queue gives each fixer tier 60 minutes.
	MaxMinutes int `json:"max_minutes,omitempty"`
}

// DefaultOwner is the owner of every job that carries none (mu-3,
// docs/multi-user.md): jobs created before Spec.Owner existed read as
// DefaultOwner, and it is the fallback owner when $JARVIS_USER is unset
// (`jarvis-jobs add -owner`). It is not a users-store lookup — until the
// users card lands, the owner is a free-form string.
const DefaultOwner = "nathan"

// WaitDeadline returns the job's wait deadline, or the zero time when the
// job is not (or no longer) waiting.
func (sp Spec) WaitDeadline() time.Time {
	if sp.WaitUntil == nil {
		return time.Time{}
	}
	return *sp.WaitUntil
}

// StalledWaiting returns every waiting job whose wake deadline has passed
// but which the switchboard has not woken yet — the job is stuck (the
// timeout pass is overdue or not running), and anything it blocks stays
// blocked. The picker uses it to hold think-tagged jobs: while real work
// is stalled, the machine should idle and surface the stall, not burn
// hours on idle filler (chat-1795918219-4739). Jobs waiting with no
// deadline at all are not stalled: they wait by design. (A park on an
// owner reply whose deadline already passed is stalled on purpose — the
// wake re-runs the round, which re-parks with a longer deadline.)
func (s *Store) StalledWaiting(now time.Time) ([]Job, error) {
	jobs, err := s.List()
	if err != nil {
		return nil, err
	}
	var out []Job
	for _, j := range jobs {
		if j.Status != Waiting {
			continue
		}
		dl := j.WaitDeadline()
		if !dl.IsZero() && now.After(dl) {
			out = append(out, j)
		}
	}
	return out, nil
}

// TagNightly marks a job for NoBrakes autonomous nightly execution. A
// nightly-tagged job is stored parked (out of the active queue) and is
// auto-enqueued — moved to ready — by the nightly gate when the Redis
// auto_mode flag is on. NoBrakes 4/6 makes the kanban task's nightly tag
// the canonical source; this job-level tag remains the fallback for
// parked jobs with no kanban link.
const TagNightly = "nightly"

// TagPhoto marks a job as photo work: it needs the 4090 without the brain
// (the art/bench services wait for 12 GB free before generating, see
// docs/brain-swap.md). The queue watcher (scripts/agent-run) opens a
// brain-swap window for the batch of ready photo-tagged jobs before the
// first one runs and swaps the brain back in when the batch drains. Set
// with `jarvis-jobs add -tags photo`, and by image-queue ingestion.
const TagPhoto = "photo"

// TagIGPUDirect marks a job the owner sent straight to the iGPU worker
// with the !igpu Discord command (cmd/jarvis-chat/igpu.go). The job's
// spec driver is igpu; the tag tells the supervised agent-run loop that
// the owner already chose the driver, so it dispatches the job on the
// iGPU model without asking "Who runs it?" (scripts/agent-run). Full
// auto needs no tag: it honors the spec driver on its own.
const TagIGPUDirect = "igpu-direct"

// TagOpusDirect marks a job the owner sent straight to the Opus worker
// with the !opus / !opusfix Discord commands (cmd/jarvis-chat/opus.go).
// The job's spec driver is opus (the claude binary pinned to the Opus
// model); the tag tells the supervised agent-run loop that the owner
// already chose the driver, so it dispatches the job on Opus without
// asking "Who runs it?" (scripts/agent-run). Like igpu-direct it is not
// needed for full auto, which honors the spec driver on its own.
const TagOpusDirect = "opus-direct"

// TagThink marks a job as idle filler (docs/idle-work.md): the think queue
// the top-up keeps at THINK_FLOOR, class background, priority -100. The
// design promise is that `jarvis-jobs next` returns one only when nothing
// else is ready. The picker enforces a stronger rule: a think job is held
// while any non-think job is stalled in waiting past its wake deadline
// (Store.StalledWaiting) — that is work the machine should be doing, and
// thinking while it sits is exactly what the owner complained about
// (chat-1795918219-4739, 2026-11-28: "you had ELR work, but you chose to
// think instead").
const TagThink = "think"

// TagNeedsBrain marks a job that needs the brain (the 4090 engine) to
// itself even though it runs on a cloud driver: benchmarks, gates and
// pilots that drive or measure the local model (the ELR bench and gate
// cards). With split lanes (docs/agent-lanes.md) the cloud lane runs such
// a job only while no local round is running, and holds the local lane
// off (the brain-hold marker) until it ends. A cloud job without the tag
// runs in parallel with local work.
const TagNeedsBrain = "needs-brain"

// TagLongLived marks a job for M8.3 compaction: the job's conversation
// may outlive one context window, so once the engine's measured context
// reaches compact_at the tick compacts the log (oldest messages become
// one summary) instead of failing the job.
const TagLongLived = "long-lived" // the job's conversation may outlive one context window

// TagReview marks a job as a review child in the review loop (L1): when a
// driver:loop task finishes, the loop queues a fresh-context review on
// another model when one is configured and healthy; its verdict (approve /
// request_changes / escalate) drives the loop.
const TagReview = "review"

// TagReviewFix marks a job as a fix child: queued on the same worktree and
// branch after a request_changes verdict; when it finishes, a new review
// round follows.
const TagReviewFix = "review-fix"

// TagEpicRecord marks a job that is the store-side record of a Plane epic
// (pf-5, docs/plane-to-queue.md): the plan's task jobs carry it as their
// parent and root, and the job→item map mirrors it to the epic's work
// item. It is not work — whoever files one holds it (Store.Hold) so the
// runner never claims it, while it stays visible on the dashboard as the
// epic's entry.
const TagEpicRecord = "epic-record"

// HasTag reports whether the spec carries tag.
func (sp Spec) HasTag(tag string) bool {
	for _, t := range sp.Tags {
		if t == tag {
			return true
		}
	}
	return false
}

// IsLongLived reports whether the spec carries the long-lived tag.
func (sp Spec) IsLongLived() bool {
	return sp.HasTag(TagLongLived)
}

// IsReview reports whether the spec carries the review tag (a review-loop
// child). A fix child (TagReviewFix) is not itself a review: the loop tells
// review children and fix children apart by tag.
func (sp Spec) IsReview() bool {
	return sp.HasTag(TagReview)
}

// IsReviewFix reports whether the spec carries the review-fix tag (the fix
// child queued after a request_changes verdict).
func (sp Spec) IsReviewFix() bool {
	return sp.HasTag(TagReviewFix)
}

// WaitReason values for State.WaitReason (ELR M1.2a): what a waiting job
// is waiting on.
const (
	WaitOperation = "operation"
	WaitApproval  = "approval"
	WaitModel     = "model"
	WaitChild     = "child"
	WaitUser      = "user"
)

// SnapshotRef describes a saved context snapshot (ELR M1.2a): the file it
// was written to, a fingerprint of its content, how much context it held,
// its size, and the tier it was kept at.
type SnapshotRef struct {
	File        string `json:"file"`
	Fingerprint string `json:"fingerprint"`
	Tokens      int    `json:"tokens"`
	Bytes       int64  `json:"bytes"`
	Tier        string `json:"tier"`
}

// State is the mutable record (state.json).
type State struct {
	Status     string `json:"status"`
	RanWith    string `json:"ran_with,omitempty"` // driver of the current/last run
	Model      string `json:"model,omitempty"`
	Round      string `json:"round,omitempty"`
	PID        int    `json:"pid,omitempty"` // owner of a claimed/running job
	ClaimedAt  string `json:"claimed_at,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
	Duration   string `json:"duration,omitempty"`
	PRURL      string `json:"pr_url,omitempty"`
	Summary    string `json:"summary,omitempty"`
	Error      string `json:"error,omitempty"`
	// Power (local runs): energy sampled from the GPU while the job ran,
	// and its electricity cost at the configured $/kWh rate
	// (internal/power). Cumulative across all attempts of the job.
	Kwh       float64 `json:"kwh,omitempty"`
	PowerCost float64 `json:"power_cost,omitempty"`
	// WaitingSince / WaitNote (waiting status): when the round yielded and
	// the note the round left for its successor (what it is doing, what to
	// do with the results). The continuation text itself lives in files
	// (continuation.md, plan task 13).
	WaitingSince string `json:"waiting_since,omitempty"`
	WaitNote     string `json:"wait_note,omitempty"`
	// DepBlock (parked status): set by the dependency sweep (SweepDeps)
	// when a ready job cannot run because one of its dependencies is
	// terminally broken. Format "<dep-id>:<reason>" with reason one of
	// failed, skipped, missing, or dep-blocked (the dep is itself
	// parked by this sweep). While set the job stays parked and out of the
	// active queue; the sweep clears it and returns the job to ready as
	// soon as no dependency is broken (the blocker was requeued or done).
	DepBlock string `json:"dep_block,omitempty"`
	// Held (parked status): the owner pulled the job out of the queue with
	// Store.Hold (card ELR-1 M5.6d) — parked, but not by the dependency
	// sweep (DepBlock is empty) and not by the nightly gate. HeldReason
	// carries the owner's reason (may be empty). Only Store.Release puts
	// the job back to ready; SweepDeps and Recover never move it, so a
	// held job stays parked until Release.
	Held       bool   `json:"held,omitempty"`
	HeldReason string `json:"held_reason,omitempty"`
	// Lane is the dispatch lane that ran the current/last round ("" for
	// the default agent-run lane, "cloud" for scripts/agent-cloud). Stop
	// signals for a running job go to its lane's signal directory.
	Lane string `json:"lane,omitempty"`
	// Worker is the worker index (1..N) within a multi-worker lane. The
	// cloud lane runs up to cloud_workers parallel loops; each records its
	// index here so the dashboard Stop button and the NoBrakes marker can
	// target one worker without affecting the others. 0 = single-worker
	// lane (agent-run, or cloud with cloud_workers=1).
	Worker int `json:"worker,omitempty"`

	// Card lw-4 — local rounds in parallel on the brain's build slots.
	// BrainLease is the resourced brain-slot lease the round runs under
	// (released when the round ends: done, failed, killed, or reclaimed
	// when its owner process dies). Slot is the engine slot that lease
	// drew — nil when the round has no lease (resourced down, or a round
	// that is not a brain round); Strata takes no per-request slot pin, so
	// it records which slot the ledger handed out, not a guarantee.
	// RoundsAtStart is how many local rounds were already running when
	// this one started: lw-5's throughput panel splits 1-worker and
	// 2-worker periods by it.
	BrainLease    string `json:"brain_lease,omitempty"`
	Slot          *int   `json:"slot,omitempty"`
	RoundsAtStart int    `json:"rounds_at_start,omitempty"`

	// ELR M1.2a — runtime fields. All optional: a state file written before
	// they existed loads with them zero.
	WaitReason string       `json:"wait_reason,omitempty"` // one of the Wait* constants
	Tokens     int          `json:"tokens,omitempty"`
	WarmSlot   *int         `json:"warm_slot,omitempty"`
	Snapshot   *SnapshotRef `json:"snapshot,omitempty"`
	// ELR M1.2f — version of the loop-file layout (messages, ops, state)
	// this state was last written with. 0 = written before the field
	// existed (no loop files yet); always accepted.
	LoopSchema int `json:"loop_schema,omitempty"`

	// NotBefore (plan pq-2): the earliest time the picker may offer this
	// job again after a resource skip (RFC3339 UTC). NotBeforeReason is
	// the skip's reason; BackoffStep counts the skips so the wait doubles
	// (5m, 10m, 20m, 30m cap — Store.MarkBackoff). An engine-healthy
	// check clears the engine-down ones (Store.ClearBackoffs).
	NotBefore       string `json:"not_before,omitempty"`
	NotBeforeReason string `json:"not_before_reason,omitempty"`
	BackoffStep     int    `json:"backoff_step,omitempty"`
}

// Job is a spec plus its state.
type Job struct {
	Spec
	State
}

// Store keeps jobs under <dir>/jobs/<id>/.
type Store struct {
	dir string
	ps  *poolState // lazy pgxpool for dual/db modes; nil in files mode

	// fenceMu guards onLeaseLost, the abort hook the runner registers
	// (SetOnLeaseLost). The hook is read on every fenced write, and a
	// runner may register it from another goroutine than the one writing.
	fenceMu     sync.Mutex
	onLeaseLost func(jobID string)
}

// DataDir returns JARVIS_DATA_DIR or ~/.local/share/jarvis.
//
// Inside a test binary with JARVIS_DATA_DIR unset it returns a private
// temp dir instead, never the real store: on 2026-12-12 a jarvis-chat
// test enqueued a real "fix login" job on every `go test ./...` run on
// the box, and each worker that picked it up ran the tests again — an
// endless loop of login jobs.
func DataDir() string {
	if d := os.Getenv("JARVIS_DATA_DIR"); d != "" {
		return d
	}
	if testing.Testing() {
		return testDataDir()
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/home/agent"
	}
	return filepath.Join(home, ".local", "share", "jarvis")
}

var (
	testDirOnce sync.Once
	testDir     string
)

// testDataDir is the per-process stand-in for the store in test binaries.
func testDataDir() string {
	testDirOnce.Do(func() {
		d, err := os.MkdirTemp("", "agentjob-test-*")
		if err != nil {
			d = filepath.Join(os.TempDir(), fmt.Sprintf("agentjob-test-%d", os.Getpid()))
		}
		testDir = d
	})
	return testDir
}

// Open creates the store under dir.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "jobs"), 0o755); err != nil {
		return nil, err
	}
	return &Store{dir: dir, ps: &poolState{}}, nil
}

// Dir returns the store's data directory (jobs.jsonl lives here too).
func (s *Store) Dir() string { return s.dir }

// JobDir is where a job's files (job.json, state.json, transcript.txt,
// output.txt) live.
func (s *Store) JobDir(id string) string { return filepath.Join(s.dir, "jobs", id) }

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Ingest stores a new job. A job tagged nightly (TagNightly) is stored
// parked — held out of the active queue until the NoBrakes nightly gate
// (internal/nobrakes.AutoEnqueue) enqueues it; every other job is stored
// ready, as before. It is idempotent: if the job already exists (a
// redelivered message, or a second migration run) nothing changes and
// added is false.
func (s *Store) Ingest(sp Spec) (added bool, err error) {
	if sp.ID == "" || filepath.Base(sp.ID) != sp.ID {
		return false, fmt.Errorf("agentjob: bad job id %q", sp.ID)
	}
	if err := os.Mkdir(s.JobDir(sp.ID), 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, err
	}
	if sp.CreatedAt.IsZero() {
		sp.CreatedAt = time.Now().UTC()
	}
	status := Ready
	if sp.HasTag(TagNightly) {
		status = Parked
	}
	if err := writeJSON(filepath.Join(s.JobDir(sp.ID), "state.json"), State{Status: status}); err != nil {
		return false, err
	}
	// job.json is written last: a job without it is not yet visible.
	return true, writeJSON(filepath.Join(s.JobDir(sp.ID), "job.json"), sp)
}

// Refresh re-triggers a finished job with new instructions (B5's
// repeated re-plan: the epic's comments changed, so the stored
// instructions must be replaced, not just re-queued). It replaces
// job.json with sp and puts the job back to ready. It refuses jobs
// that are not finished (done/failed/skipped): re-writing the
// instructions under an in-flight runner would be wrong, and the
// caller is expected to have checked the status anyway.
func (s *Store) Refresh(sp Spec) error {
	j, err := s.Get(sp.ID)
	if err != nil {
		return err
	}
	switch j.Status {
	case Done, Failed, Skipped:
	default:
		return fmt.Errorf("agentjob: job %s is %s, not finished", sp.ID, j.Status)
	}
	if sp.CreatedAt.IsZero() {
		sp.CreatedAt = time.Now().UTC()
	}
	// A re-trigger keeps the job's owner unless the caller names one
	// (mu-3): Refresh replaces the instructions, not who the job is for.
	if sp.Owner == "" {
		sp.Owner = j.Owner
	}
	if err := writeJSON(filepath.Join(s.JobDir(sp.ID), "job.json"), sp); err != nil {
		return err
	}
	// A re-triggered nightly job waits for the next nightly gate, not for
	// the queue.
	j.Status = Ready
	if sp.HasTag(TagNightly) {
		j.Status = Parked
	}
	return s.setState(sp.ID, j.State)
}

// Get loads one job.
func (s *Store) Get(id string) (Job, error) {
	var j Job
	b, err := os.ReadFile(filepath.Join(s.JobDir(id), "job.json"))
	if err != nil {
		return j, err
	}
	if err := json.Unmarshal(b, &j.Spec); err != nil {
		return j, err
	}
	// mu-3: a job written before Spec.Owner existed reads as owned by
	// DefaultOwner — every reader (List, next, the dashboard, the CLI)
	// sees the fallback without each doing its own. The first mutation
	// that rewrites job.json persists the value (lazy, no migration).
	if j.Owner == "" {
		j.Owner = DefaultOwner
	}
	b, err = os.ReadFile(filepath.Join(s.JobDir(id), "state.json"))
	if err != nil {
		return j, err
	}
	return j, json.Unmarshal(b, &j.State)
}

func (s *Store) setState(id string, st State) error {
	return writeJSON(filepath.Join(s.JobDir(id), "state.json"), st)
}

// pinKey is the first key of List order (ELR M5.6c): a ready job with
// Pin > 0 sorts before every unpinned job, and pinned ready jobs sort by
// Pin ascending. Pin is ignored for any job that is not ready, so a
// finished, failed or parked job that still carries a stale Pin keeps its
// old place. All unpinned (or non-ready) jobs share one key and fall
// through to today's order.
func pinKey(j Job) int {
	if j.Status == Ready && j.Pin > 0 {
		return j.Pin
	}
	return math.MaxInt
}

// List returns all jobs in queue order: ready pinned jobs first (by Pin
// ascending, ELR M5.6c), then band (in the current runtime band order,
// default fix, then build, then background — Store.BandOrder), then
// owner round-robin (mu-8: the owner whose most recent started job is
// oldest goes first, never-started owners first — fairnessFacts), then
// effective priority desc (the job's priority plus the owner's
// per-user bump), then age, then ID.
func (s *Store) List() ([]Job, error) {
	rank, err := s.bandRank()
	if err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(filepath.Join(s.dir, "jobs"))
	if err != nil {
		return nil, err
	}
	var jobs []Job
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		if j, err := s.Get(e.Name()); err == nil {
			jobs = append(jobs, j)
		}
	}
	fair := fairnessFactsFor(jobs)
	sort.Slice(jobs, func(a, b int) bool {
		x, y := jobs[a], jobs[b]
		if kx, ky := pinKey(x), pinKey(y); kx != ky {
			return kx < ky
		}
		if rx, ry := rank[EffectiveClass(x.Class, x.Source)], rank[EffectiveClass(y.Class, y.Source)]; rx != ry {
			return rx < ry
		}
		// mu-8 (docs/multi-user.md §5): owner round-robin — the owner
		// whose most recent started job is oldest goes first; a
		// never-started owner (zero time) sorts before every started
		// one. Owners with nothing ready never appear here, so a lone
		// user is never slowed.
		ox, oy := users.Resolve(x.Owner), users.Resolve(y.Owner)
		if lx, ly := fair.lastStarted[ox], fair.lastStarted[oy]; !lx.Equal(ly) {
			return lx.Before(ly)
		}
		// Then the effective priority: the job's priority plus the
		// owner's bump (user priority − NeutralPriority), higher first.
		// A bump never crosses the band — the class rank decided above.
		if ex, ey := x.Priority+fair.bump[ox], y.Priority+fair.bump[oy]; ex != ey {
			return ex > ey
		}
		if !x.CreatedAt.Equal(y.CreatedAt) {
			return x.CreatedAt.Before(y.CreatedAt)
		}
		return x.ID < y.ID
	})
	return jobs, nil
}

// Children returns every job whose Spec.ParentID is parentID, sorted by
// ID; nil and nil when there are none. (ELR M8.1a: the store answers the
// task tree — which jobs are a given job's children.)
func (s *Store) Children(parentID string) ([]Job, error) {
	jobs, err := s.List()
	if err != nil {
		return nil, err
	}
	var out []Job
	for _, j := range jobs {
		if j.ParentID == parentID {
			out = append(out, j)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out, nil
}

// OpenChildren counts the parentID children that are still open — status
// ready, claimed, running or waiting. Terminal (done, failed, skipped)
// and parked children are closed.
func (s *Store) OpenChildren(parentID string) (int, error) {
	children, err := s.Children(parentID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, c := range children {
		switch c.Status {
		case Ready, Claimed, Running, Waiting:
			n++
		}
	}
	return n, nil
}

// SetOrder updates a job's class and within-class priority (higher priority
// runs first within the class). It rewrites the job's spec (job.json) and
// leaves its state untouched. This is the persistence behind the dashboard's
// drag-to-reorder queue: dragging reorders a band by rewriting priorities,
// and dropping a job in another band reclassifies it.
func (s *Store) SetOrder(id, class string, priority int) error {
	if !ValidID(id) {
		return fmt.Errorf("agentjob: bad job id %q", id)
	}
	j, err := s.Get(id)
	if err != nil {
		return err
	}
	j.Class = class
	j.Priority = priority
	return writeJSON(filepath.Join(s.JobDir(id), "job.json"), j.Spec)
}

// AddTag adds tag to a job's spec (job.json "tags") without touching its
// state. Adding a tag the job already has is a no-op.
func (s *Store) AddTag(id, tag string) error {
	if !ValidID(id) {
		return fmt.Errorf("agentjob: bad job id %q", id)
	}
	tag = strings.TrimSpace(tag)
	if tag == "" || strings.ContainsAny(tag, ", \t\n") {
		return fmt.Errorf("agentjob: bad tag %q", tag)
	}
	j, err := s.Get(id)
	if err != nil {
		return err
	}
	if j.HasTag(tag) {
		return nil
	}
	j.Tags = append(j.Tags, tag)
	return writeJSON(filepath.Join(s.JobDir(id), "job.json"), j.Spec)
}

// SetDriver rewrites a job's driver (job.json "driver") without touching
// its state. The brain-swap window uses it to flip queued photo jobs to
// the iGPU driver while the brain is off (docs/brain-swap.md).
func (s *Store) SetDriver(id, driver string) error {
	if !ValidID(id) {
		return fmt.Errorf("agentjob: bad job id %q", id)
	}
	switch driver {
	case "local", "igpu", "haiku", "sonnet", "opus", "superagent", DriverLoop:
	default:
		return fmt.Errorf("agentjob: unknown driver %q", driver)
	}
	j, err := s.Get(id)
	if err != nil {
		return err
	}
	j.Driver = driver
	return writeJSON(filepath.Join(s.JobDir(id), "job.json"), j.Spec)
}

// SetWorkspace records the path of a job's worktree on its spec. The
// cutover uses it on the claim path: loopd creates the worktree when it
// claims a store-ingested loop job (which arrives without one — only
// the API submit path creates worktrees), and records the path so the
// job's ops run in the checkout and a restart adopts it.
func (s *Store) SetWorkspace(id, path string) error {
	if !ValidID(id) {
		return fmt.Errorf("agentjob: bad job id %q", id)
	}
	if path == "" {
		return fmt.Errorf("agentjob: empty workspace for %q", id)
	}
	j, err := s.Get(id)
	if err != nil {
		return err
	}
	j.Spec.Workspace = path
	return writeJSON(filepath.Join(s.JobDir(id), "job.json"), j.Spec)
}

// SetRouting records the router's decision on the job's spec (capability
// and want_model) - the persistence behind the brain's classify answer
// (card m9-4e), so later steps see what the item is without asking again.
// An empty argument leaves that field untouched. It rewrites the job's spec
// (job.json) and leaves its state untouched.
func (s *Store) SetRouting(id, capability, wantModel string) error {
	if !ValidID(id) {
		return fmt.Errorf("agentjob: bad job id %q", id)
	}
	j, err := s.Get(id)
	if err != nil {
		return err
	}
	if capability != "" {
		j.Capability = capability
	}
	if wantModel != "" {
		j.WantModel = wantModel
	}
	return writeJSON(filepath.Join(s.JobDir(id), "job.json"), j.Spec)
}

// ApplyOrder rewrites the class and priority of each listed job so that,
// within each class band, jobs run in the given top-to-bottom order (the
// first id runs first). The band order itself (fix, build, background) is
// fixed and is not affected by the map's iteration order.
func (s *Store) ApplyOrder(orders map[string][]string) error {
	for class, ids := range orders {
		if class != ClassFix && class != ClassBuild && class != ClassBackground {
			return fmt.Errorf("agentjob: unknown class %q", class)
		}
		for i, id := range ids {
			// Top (i=0) gets the highest priority so it runs first.
			if err := s.SetOrder(id, class, len(ids)-i); err != nil {
				return err
			}
		}
	}
	return nil
}

// SetPins records the owner's hand-made order (ELR M5.6c): ids[0] is
// pinned at position 1, ids[1] at 2, and so on, and every other job that
// carried a Pin loses it. An empty ids slice clears every pin. It
// validates before writing anything — every id must pass ValidID, exist,
// be ready, and appear at most once — and on the first bad id returns an
// error naming it with nothing written. Only job.json is rewritten (the
// same writeJSON as SetOrder); state is untouched.
func (s *Store) SetPins(ids []string) error {
	seen := map[string]bool{}
	saved := make([]Spec, 0, len(ids))
	for _, id := range ids {
		if !ValidID(id) {
			return fmt.Errorf("agentjob: pin: bad job id %q", id)
		}
		if seen[id] {
			return fmt.Errorf("agentjob: pin: duplicate id %q", id)
		}
		seen[id] = true
		j, err := s.Get(id)
		if err != nil {
			return fmt.Errorf("agentjob: pin: no such job %q", id)
		}
		if j.Status != Ready {
			return fmt.Errorf("agentjob: pin: job %s is %s, only a ready job can be pinned", id, j.Status)
		}
		saved = append(saved, j.Spec)
	}
	jobs, err := s.List()
	if err != nil {
		return err
	}
	// Every pin outside the new order is cleared first (in any status),
	// so a job that had a position but is not in ids loses it.
	for i := range jobs {
		j := &jobs[i]
		if j.Pin == 0 || seen[j.ID] {
			continue
		}
		j.Pin = 0
		if err := writeJSON(filepath.Join(s.JobDir(j.ID), "job.json"), j.Spec); err != nil {
			return err
		}
	}
	for i := range saved {
		saved[i].Pin = i + 1
		if err := writeJSON(filepath.Join(s.JobDir(saved[i].ID), "job.json"), saved[i]); err != nil {
			return err
		}
	}
	return nil
}

func alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// Edit updates a ready job's title and/or instructions — the text of the
// work. A non-empty field is replaced; an empty field leaves the stored
// text unchanged. It refuses jobs that are not ready: the queue UI edits
// queued work only, and re-writing the text under an in-flight or finished
// job would be wrong (finished jobs are re-triggered with Refresh instead).
func (s *Store) Edit(id, title, instructions string) error {
	if !ValidID(id) {
		return fmt.Errorf("agentjob: bad job id %q", id)
	}
	if title == "" && instructions == "" {
		return fmt.Errorf("agentjob: nothing to edit for job %s", id)
	}
	j, err := s.Get(id)
	if err != nil {
		return err
	}
	if j.Status != Ready {
		return fmt.Errorf("agentjob: job %s is %s, not ready", id, j.Status)
	}
	if title != "" {
		j.Title = title
	}
	if instructions != "" {
		j.Instructions = instructions
	}
	return writeJSON(filepath.Join(s.JobDir(id), "job.json"), j.Spec)
}

// Recover puts claimed/running jobs whose owner process is gone (crash or
// reboot) back to ready. A job whose owner is alive is left alone, so it is
// never run twice at once.
func (s *Store) Recover() error { return s.recover(nil) }

// RecoverLoopClaims is Recover limited to the loop runtime's own claims
// (RanWith == DriverLoop) — the only Recover loopd may run. loopd lives in
// a container with its own PID namespace: the PID agent-run's
// `jarvis-jobs run` records for a host round does not exist in there, so
// a full Recover judged every host round dead and put it back to ready
// mid-round. The round's finish then read that ready as a !restart and
// left the job queued, and agent-run ran it again — about 70 repeat
// sonnet rounds of finished cards on 2026-11-29/30. Host claims are
// recovered on the host (jarvis-jobs next), never from the container.
func (s *Store) RecoverLoopClaims() error {
	return s.recover(func(j Job) bool { return j.RanWith == DriverLoop })
}

// recover is Recover over the jobs for which only reports true (all jobs
// when only is nil). In the database modes the walk is the lease one
// (recoverExpiredLeases): a lease, not a PID, decides who owns a job
// there, and the PID rule would take over a round that is alive on
// another node (or in another PID namespace). Files mode keeps the PID
// walk unchanged.
func (s *Store) recover(only func(Job) bool) error {
	if s.readsDB() {
		return s.recoverExpiredLeases(only)
	}
	jobs, err := s.List()
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if only != nil && !only(j) {
			continue
		}
		if (j.Status == Claimed || j.Status == Running) && s.claimDead(j) {
			if err := s.setState(j.ID, State{Status: Ready}); err != nil {
				return err
			}
		}
		// Paused jobs whose owner is gone are resumed to ready.
		if j.Status == Paused && !alive(j.PID) {
			if err := s.setState(j.ID, State{Status: Ready}); err != nil {
				return err
			}
		}
	}
	return nil
}

// leaseReapTimeout bounds one reaping pass: it is a handful of single-row
// updates, and a pass that cannot finish in ten seconds is not going to
// finish at all.
const leaseReapTimeout = 10 * time.Second

// postmasterStartTime reads the database's start time — the clock the
// restart grace window is measured from. It is a package variable because
// the tests cannot restart the shared test server: pinning it is the only
// way to put a test inside the grace window and prove the reaper holds
// back (see TestRecoverPostmasterGrace).
var postmasterStartTime = func(ctx context.Context, pool *pgxpool.Pool) (time.Time, error) {
	var ts time.Time
	err := pool.QueryRow(ctx, `SELECT pg_postmaster_start_time()`).Scan(&ts)
	return ts, err
}

// recoverExpiredLeases is the database half of Recover (card
// agentjob-lease-reap-fence): a claimed or running job whose lease has
// expired goes back to ready, because the worker that held it stopped
// beating. Three rules keep it from killing a live round:
//
//   - Only rows whose lease_until is SET and in the past are candidates.
//     A job with no lease (never claimed, or already released) has no
//     owner to judge, so the reaper leaves it alone — in the database
//     modes the PID rule is gone entirely, and a claimed job with no
//     lease is somebody's business, not the reaper's.
//   - The whole pass is skipped while the database is inside the restart
//     grace window (leaseRestartGrace measured from
//     pg_postmaster_start_time()). A database that just came back has
//     every keeper's beats failing at once; reaping inside that window
//     would put every in-flight round on the queue in one pass while its
//     worker is still running.
//   - The UPDATE re-checks the expiry under the row lock, so a keeper
//     that beat between the SELECT and the UPDATE wins and the job stays
//     where it is.
//
// The reaped row keeps its history: status goes to ready, the lease
// columns are cleared, and the rest of the state document (round, times,
// notes) is left as it was. In dual mode the state file mirrors the row.
func (s *Store) recoverExpiredLeases(only func(Job) bool) error {
	pool, err := PoolFor(s)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), leaseReapTimeout)
	defer cancel()

	// The grace window is measured on the database's own clock, beside
	// the leases it protects — the same no-mixed-clocks rule the claim
	// transaction follows.
	pmStart, err := postmasterStartTime(ctx, pool)
	if err != nil {
		return fmt.Errorf("agentjob: recover: postmaster start time: %w", err)
	}
	if time.Since(pmStart) < leaseRestartGrace {
		return nil // too soon after a database restart to judge any lease
	}

	rows, err := pool.Query(ctx, `
		SELECT spec, state FROM jobs
		WHERE status IN ($1, $2)
		  AND lease_until IS NOT NULL
		  AND lease_until <= now()`, Claimed, Running)
	if err != nil {
		return fmt.Errorf("agentjob: recover: expired leases: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var specB, stateB []byte
		if err := rows.Scan(&specB, &stateB); err != nil {
			return fmt.Errorf("agentjob: recover: scan: %w", err)
		}
		j, err := scanJob(specB, stateB)
		if err != nil {
			return err
		}
		if only != nil && !only(j) {
			continue
		}
		if _, err := s.reapExpiredLease(ctx, pool, j); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("agentjob: recover: expired leases: %w", err)
	}
	return nil
}

// reapExpiredLease puts one expired-lease job back to ready and clears
// its lease. It reports whether the row actually changed: false means the
// lease was renewed (or the row went) between the reaper's SELECT and
// this UPDATE, and the job was left as it is.
func (s *Store) reapExpiredLease(ctx context.Context, pool *pgxpool.Pool, j Job) (bool, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("agentjob: recover %s: begin: %w", j.ID, err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op after Commit

	var stateB []byte
	err = tx.QueryRow(ctx, `SELECT state FROM jobs WHERE id = $1 FOR UPDATE`, j.ID).Scan(&stateB)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // gone between the pass and now
	}
	if err != nil {
		return false, fmt.Errorf("agentjob: recover %s: load: %w", j.ID, err)
	}
	st := j.State
	st.Status = Ready
	newState, err := json.Marshal(st)
	if err != nil {
		return false, fmt.Errorf("agentjob: recover %s: marshal: %w", j.ID, err)
	}

	tag, err := tx.Exec(ctx, `
		UPDATE jobs
		SET state       = $2,
		    lease_owner = NULL,
		    lease_until = NULL,
		    version     = version + 1,
		    updated_at  = now()
		WHERE id = $1
		  AND lease_until IS NOT NULL
		  AND lease_until <= now()`, j.ID, newState)
	if err != nil {
		return false, fmt.Errorf("agentjob: recover %s: reap: %w", j.ID, err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil // the lease came back to life under the lock
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("agentjob: recover %s: commit: %w", j.ID, err)
	}
	s.mirrorState(j.ID, st)
	return true, nil
}

// mirrorState writes state.json for a job that has a directory in the
// file store — the dual-mode mirror of a database-only write. A job that
// exists only in the database (db/dbonly modes) has no directory and is
// skipped.
func (s *Store) mirrorState(id string, st State) {
	if _, err := os.Stat(s.JobDir(id)); err != nil {
		return
	}
	_ = writeJSON(filepath.Join(s.JobDir(id), "state.json"), st)
}

// ErrLeaseLost means the write arrived for a job this worker no longer
// holds: the lease names somebody else, or it expired past the restart
// grace window and any worker may have claimed it since. The caller must
// not retry the write and must not keep running the round — another
// worker owns the job now (card agentjob-lease-reap-fence).
var ErrLeaseLost = errors.New("agentjob: lease lost, another worker owns this job")

// leaseFenceTimeout bounds one fence check. A fence runs in front of a
// write, so it is single-row work and it fails fast.
const leaseFenceTimeout = 5 * time.Second

// SetOnLeaseLost registers the hook the store calls when a write is
// fenced: the runner aborts the round instead of writing on under a lease
// it no longer holds. One hook per store, registered before the store is
// used; passing nil clears it.
func (s *Store) SetOnLeaseLost(fn func(jobID string)) {
	s.fenceMu.Lock()
	defer s.fenceMu.Unlock()
	s.onLeaseLost = fn
}

// onLeaseLostHook reads the registered hook.
func (s *Store) onLeaseLostHook() func(jobID string) {
	s.fenceMu.Lock()
	defer s.fenceMu.Unlock()
	return s.onLeaseLost
}

// FenceWrite is the write guard (card agentjob-lease-reap-fence): a
// caller that is about to write a job it believes it owns calls this
// first. Files mode has no leases, so it always passes. In the database
// modes it compares the row's lease against this process's WorkerID:
//
//   - the lease is ours and still live (or inside the restart grace
//     window) — nil, write away;
//   - the lease names another worker, or has expired past the grace
//     window — ErrLeaseLost, and nothing was written.
//
// On ErrLeaseLost the store also records a stale_write event on the job's
// ledger (the evidence that a worker wrote after losing its job) and
// calls the OnLeaseLost hook so the runner can abort cleanly. The event
// is the only thing written: the job's row is not touched, so a fenced
// write leaves no trace but the record of the attempt.
func (s *Store) FenceWrite(id string) error {
	err := s.leaseFence(id)
	if !errors.Is(err, ErrLeaseLost) {
		return err
	}
	s.recordStaleWrite(id)
	if hook := s.onLeaseLostHook(); hook != nil {
		hook(id)
	}
	return err
}

// leaseProbe is the one round trip that answers the lease questions:
//
//	owner  who holds it (nil when nobody does)
//	live   the lease is held and not dead — it is in the future, or it
//	       lapsed less than the restart grace window ago, so the owner may
//	       still be beating (the same expression the claim transaction
//	       uses, so a missed beat during a database blip does not hand the
//	       job to somebody else)
//	dead   the lease is held and past that grace window — nobody is
//	       beating for it and any worker may claim the job
//
// A missing row answers os.ErrNotExist. Any other error means the question
// could not be asked; callers that decide "may I take this over" must
// read that as no, never as yes.
func (s *Store) leaseProbe(id string) (owner *string, live, dead bool, err error) {
	pool, err := PoolFor(s)
	if err != nil {
		return nil, false, false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), leaseFenceTimeout)
	defer cancel()
	var (
		ownerB   *string
		liveExpr bool
		deadExpr bool
	)
	err = pool.QueryRow(ctx, `
		SELECT lease_owner,
		       lease_owner IS NOT NULL
		         AND (lease_until IS NULL
		              OR lease_until > now() - make_interval(secs => $2::double precision)),
		       lease_owner IS NOT NULL
		         AND lease_until <= now() - make_interval(secs => $2::double precision)
		FROM jobs WHERE id = $1`, id, leaseRestartGrace.Seconds()).
		Scan(&ownerB, &liveExpr, &deadExpr)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, false, os.ErrNotExist
	}
	if err != nil {
		return nil, false, false, fmt.Errorf("agentjob: lease probe %s: %w", id, err)
	}
	return ownerB, liveExpr, deadExpr, nil
}

// leaseFence answers the ownership question for a write: the row's lease
// must be this process's and still live.
//
// A job with no row, and a job with no lease at all, pass: there is no
// lease to have lost. Files mode never gets here (FenceWrite gates on
// readsDB), and a probe that cannot run is returned as an error — a write
// that cannot ask is not silently allowed through.
func (s *Store) leaseFence(id string) error {
	if !s.readsDB() {
		return nil
	}
	owner, live, _, err := s.leaseProbe(id)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if live && owner != nil && *owner == WorkerID() {
		return nil
	}
	who := "<unleased>"
	if owner != nil {
		who = *owner
	}
	return fmt.Errorf("agentjob: job %s: %w (lease owner %s)", id, ErrLeaseLost, who)
}

// recordStaleWrite appends the stale_write event to the job's ledger —
// event-only, no job row write, so the fence leaves the job exactly as
// the losing worker left it. A database failure here is logged to
// jobdb-errors.log and not returned: the caller is already failing the
// write, and losing the evidence must not mask that.
func (s *Store) recordStaleWrite(id string) {
	pool, err := PoolFor(s)
	if err != nil {
		s.logDBError(id, "stale-write-pool", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), leaseFenceTimeout)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		s.logDBError(id, "stale-write-begin", err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op after Commit
	row := jobdb.EventRow{
		JobID:  id,
		Event:  string(EventStaleWrite),
		Actor:  WorkerID(),
		Detail: []byte(`{"reason":"lease_lost"}`),
	}
	if err := jobdb.AppendEvent(ctx, tx, row); err != nil {
		s.logDBError(id, "stale-write-event", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		s.logDBError(id, "stale-write-commit", err)
	}
}

// DepsMet reports whether every job in j.DependsOn is done — the gate
// Next and PhotoReady apply before offering a job. A dependency that is
// missing (no status entry) or not done blocks: the job cannot run yet.
func DepsMet(j Job, status map[string]string) bool {
	for _, d := range j.DependsOn {
		if status[d] != Done {
			return false
		}
	}
	return true
}

// DepBlocker reports the dependency that makes j unrunnable right now and
// why: a dep whose status is failed or skipped (terminal, and not done), a
// dep that has no entry in the store at all (reason "missing"), or a dep
// that is itself parked by the dependency sweep (reason "dep-blocked" —
// the transitive case: a chain deadlocks at its head, and every link below
// it is stuck behind it). A dep in any other state (ready, claimed,
// running, waiting, paused, or parked for another reason such as the
// nightly gate or a manual stop) merely delays j: it waits for the dep in
// the queue, it is not blocked by it. Returns the dep id and the reason,
// or ("", "") when j is not dep-blocked.
func DepBlocker(j Job, status, depBlock map[string]string) (string, string) {
	for _, d := range j.DependsOn {
		st, ok := status[d]
		if !ok {
			return d, "missing"
		}
		switch {
		case st == Failed || st == Skipped:
			return d, st
		case st == Parked && depBlock[d] != "":
			return d, "dep-blocked"
		}
	}
	return "", ""
}

// SweepDeps keeps the queue honest about dependency-blocked jobs. Before
// it existed, a plan-to-task chain behind a failed or missing task
// deadlocked silently: the dependents sat ready forever, Next could never
// pick them (DepsMet requires done), and the queue counted them as
// runnable work the loop would never do.
//
// The sweep runs in both directions:
//
//   - a READY job with a broken dependency (failed / skipped / missing /
//     transitively dep-blocked) is parked with DepBlock set, so it leaves
//     the active queue and `list` names the blocker;
//   - a PARKED job whose DepBlock is set is returned to READY as soon as
//     no dependency is broken: the blocker was requeued (ready) or marked
//     done. A done dep unblocks through the normal DepsMet gate — the job
//     then runs, or waits in the queue for its remaining deps.
//
// Jobs parked for any other reason (nightly gate, manual stop, a hold)
// carry no DepBlock and are never touched; the !Held guard in the unpark
// branch keeps a held job parked until Release even if a state file ever
// carries a stale DepBlock. The pass runs to a fixpoint, so a chain
// A <- B <- C behind a failed head parks at every link, not only the one
// next to the head. It uses setState directly so that sweeping never
// re-enters itself through SetStatus. It does not reap dead owners
// (Recover): the sweep only looks at dependency health, and a stand-in
// round (mark-running) legitimately holds a running job with no live PID.
// The poll paths (NextExcluding, PhotoReady) recover before sweeping.
// Returns the jobs whose state changed (empty when the queue is already
// honest).
func (s *Store) SweepDeps() ([]Job, error) {
	jobs, err := s.List()
	if err != nil {
		return nil, err
	}
	status := map[string]string{}
	depBlock := map[string]string{}
	for _, j := range jobs {
		status[j.ID] = j.Status
		if j.Status == Parked {
			depBlock[j.ID] = j.DepBlock
		}
	}
	var changed []Job
	for {
		pass := 0
		for i := range jobs {
			j := &jobs[i]
			switch {
			case j.Status == Ready:
				if dep, reason := DepBlocker(*j, status, depBlock); dep != "" {
					j.Status = Parked
					j.DepBlock = dep + ":" + reason
					j.Summary = "dep-blocked: " + dep + " is " + reason
					if err := s.setState(j.ID, j.State); err != nil {
						return changed, err
					}
					status[j.ID] = Parked
					depBlock[j.ID] = j.DepBlock
					changed = append(changed, *j)
					pass++
				}
			case j.Status == Parked && j.DepBlock != "" && !j.Held:
				if dep, _ := DepBlocker(*j, status, depBlock); dep == "" {
					j.Status = Ready
					j.DepBlock = ""
					j.Summary = ""
					if err := s.setState(j.ID, j.State); err != nil {
						return changed, err
					}
					status[j.ID] = Ready
					depBlock[j.ID] = ""
					changed = append(changed, *j)
					pass++
				}
			}
		}
		if pass == 0 {
			return changed, nil
		}
	}
}

// Next returns the next ready job whose dependencies are all done, or nil.
// Next returns the next runnable job: ready, dependencies done.
func (s *Store) Next() (*Job, error) { return s.NextExcluding(nil) }

// RunTaskPrefix starts the id of every Plane run_task entry (the planein
// consumer's ingest). task-runner executes those cards from the location
// lanes and settles the entry itself; the store entry is its record, not
// work for a picker.
const RunTaskPrefix = "plane-run_task-"

// TaskRunnerOwned reports whether the job id is a Plane run_task entry:
// neither agent-run (NextExcluding) nor loopd (NextLoop) may claim it.
func TaskRunnerOwned(id string) bool { return strings.HasPrefix(id, RunTaskPrefix) }

// TagPlanWorker marks a planning run the plan worker (jarvis-worker's
// planworker) executes off the RabbitMQ plan queue. The store entry is its
// record; no agent lane may claim it.
const TagPlanWorker = "plan-worker"

// planTriggerRe matches a planworker.Job JSON's plan_epic / replan_epic
// trigger, for plan jobs ingested before TagPlanWorker existed.
var planTriggerRe = regexp.MustCompile(`"trigger"\s*:\s*"(plan|replan)_epic"`)

// PlanWorkerOwned reports whether the job is a planning run the plan
// worker owns: tagged TagPlanWorker, or its instructions are a
// planworker.Job JSON object with a plan_epic/replan_epic trigger. Neither
// agent-run nor agent-cloud may claim it (NextExcluding): an uploaded plan
// job sits ready in the store while the worker consumes the same job from
// the plan queue, so a lane picking it ran the plan twice (2026-12-14).
// The task jobs the planner files (Source "plan" too) are normal work and
// are not matched: their instructions are the card text.
func PlanWorkerOwned(j Job) bool {
	if j.HasTag(TagPlanWorker) {
		return true
	}
	in := strings.TrimSpace(j.Instructions)
	return strings.HasPrefix(in, "{") && planTriggerRe.MatchString(in)
}

// NextExcluding is Next, but never returns a job whose id is in exclude.
// The CLI uses it to skip jobs whose driver's engine is down (docs/brain-
// swap.md): while the brain is off for a photo window, local jobs stay
// ready and the worker idles on them instead of burning a dead round. It
// sweeps dependencies first: the agent-run loop polls this on every idle
// tick, so a blocker that got requeued or done between polls unblocks its
// dependents here, and a newly failed task parks its dependents here. It
// also never returns a job whose spec driver is DriverLoop (card ELR-112,
// M4.4b): agent-run must not see those jobs — loopd owns them through
// NextLoop, and the two pickers must not be able to hand one job to two
// runtimes. A skipped loop job stays ready, untouched.
func (s *Store) NextExcluding(exclude map[string]bool) (*Job, error) {
	if err := s.Recover(); err != nil {
		return nil, err
	}
	if _, err := s.SweepDeps(); err != nil {
		return nil, err
	}
	jobs, err := s.List()
	if err != nil {
		return nil, err
	}
	// Grouped pick (plan pq-2): epics round-robin by least-recently-served,
	// a group at PerEpicParallel in flight is skipped, priority still wins
	// across groups; backed-off jobs (not_before) wait their turn.
	// Plan worker runs are skipped like loop jobs: the worker owns them.
	cands := s.readyCandidates(jobs, exclude, func(j Job) bool { return j.Driver != DriverLoop && !PlanWorkerOwned(j) }, time.Now().UTC())
	return s.pickGrouped(cands, jobs, time.Now().UTC())
}

// NextLoop is loopd's picker (card ELR-112, M4.4b): the same Recover +
// SweepDeps + ready/dependencies-done walk as NextExcluding, but returning
// only jobs whose spec driver is DriverLoop. NextExcluding skips exactly
// those jobs, so a job can never be offered to agent-run and loopd at the
// same time. A loop job already claimed (by loopd, with or without the
// runtime lock) is not ready, so the walk skips it like any claimed job;
// a dead loop claim is put back to ready by the RecoverLoopClaims up
// front and offered again. It never recovers a host claim.
func (s *Store) NextLoop() (*Job, error) {
	// Loop claims only: a full Recover from inside the loopd container
	// resets host rounds (RecoverLoopClaims).
	if err := s.RecoverLoopClaims(); err != nil {
		return nil, err
	}
	if _, err := s.SweepDeps(); err != nil {
		return nil, err
	}
	jobs, err := s.List()
	if err != nil {
		return nil, err
	}
	// Same grouped pick as NextExcluding (plan pq-2) so loopd's jobs
	// round-robin by epic too, and ListReadyLoop can mirror the order.
	cands := s.readyCandidates(jobs, nil, func(j Job) bool { return j.Driver == DriverLoop }, time.Now().UTC())
	return s.pickGrouped(cands, jobs, time.Now().UTC())
}

// PhotoReady returns every ready photo-tagged job whose dependencies are all
// done, in List() (run) order. This is the batch the agent-run watcher
// brackets with ONE brain-swap window: it opens the window for the batch,
// runs each photo job's iGPU round, and closes it when the batch drains.
// jarvis-jobs photo-ready prints their ids comma-separated. It sweeps
// dependencies like NextExcluding: a photo job whose dep died must be
// parked, not offered into a swap window that would fail.
func (s *Store) PhotoReady() ([]Job, error) {
	if err := s.Recover(); err != nil {
		return nil, err
	}
	if _, err := s.SweepDeps(); err != nil {
		return nil, err
	}
	jobs, err := s.List()
	if err != nil {
		return nil, err
	}
	status := map[string]string{}
	for _, j := range jobs {
		status[j.ID] = j.Status
	}
	var ready []Job
	for _, j := range jobs {
		if j.Status != Ready || !j.HasTag(photo.Tag) {
			continue
		}
		ok := true
		for _, d := range j.DependsOn {
			if status[d] != Done {
				ok = false
				break
			}
		}
		if ok {
			ready = append(ready, j)
		}
	}
	return ready, nil
}

// Claim marks a ready job as claimed by this process. It fails if the job
// is not ready, which is what stops two runners taking the same job.
func (s *Store) Claim(id, round, driver string, worker int) (Job, error) {
	lock, err := os.OpenFile(filepath.Join(s.JobDir(id), "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return Job{}, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return Job{}, err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)

	j, err := s.Get(id)
	if err != nil {
		return j, err
	}
	if (j.Status == Claimed || j.Status == Running) && s.claimDead(j) {
		j.Status = Ready
	}
	if j.Status != Ready {
		return j, fmt.Errorf("job %s is %s, not ready", id, j.Status)
	}
	j.State = State{Status: Claimed, RanWith: driver, Round: round, PID: os.Getpid(),
		ClaimedAt: time.Now().UTC().Format(time.RFC3339), Worker: worker}
	if err := s.setState(id, j.State); err != nil {
		return j, err
	}
	// Round-robin clock (plan pq-2): record the group's last claim time.
	// A failure is not fatal — the claim stands, the group's turn simply
	// stays where it was.
	_ = s.markServed(j, time.Now().UTC())
	return j, nil
}

// SetStatus overwrites a job's state (skip, requeue, results). The
// dependency sweep follows: the new status may unblock dependents (ready,
// done) or block them (failed, skipped), and the queue has to reflect that
// immediately rather than on the next poll.
func (s *Store) SetStatus(id string, st State) error {
	if err := s.setState(id, st); err != nil {
		return err
	}
	_, err := s.SweepDeps()
	return err
}

// Hold takes a ready job out of the active queue (card ELR-1 M5.6d): the
// owner holds it — it parks with Held set and the owner's reason (trimmed,
// may be empty), and Next offers no held job until it is released. Only a
// ready job can be held: a job that is parked (nightly, dep-blocked,
// stopped), in flight or finished is out of the queue in its own way. The
// job's Pin is cleared too (card m5-6c) — it left the owner's order with
// the queue, and a released job must not reappear at a stale pinned
// position.
func (s *Store) Hold(id, reason string) error {
	if !ValidID(id) {
		return fmt.Errorf("agentjob: bad job id %q", id)
	}
	j, err := s.Get(id)
	if err != nil {
		return err
	}
	if j.Status != Ready {
		return fmt.Errorf("agentjob: job %s is %s, only a ready job can be held", id, j.Status)
	}
	st := j.State
	st.Status = Parked
	st.Held = true
	st.HeldReason = strings.TrimSpace(reason)
	if err := s.SetStatus(id, st); err != nil {
		return err
	}
	j.Pin = 0
	return writeJSON(filepath.Join(s.JobDir(id), "job.json"), j.Spec)
}

// Release puts a held job back to ready (card ELR-1 M5.6d). It undoes
// Store.Hold and nothing else: a held job with an unmet dependency comes
// back ready and the sweep parks it again with DepBlock, exactly as for
// any ready job. Every other job — ready, running, finished, or parked
// for another reason (nightly, dep-block, stop) — is not held.
func (s *Store) Release(id string) error {
	if !ValidID(id) {
		return fmt.Errorf("agentjob: bad job id %q", id)
	}
	j, err := s.Get(id)
	if err != nil {
		return err
	}
	if j.Status != Parked || !j.Held {
		return fmt.Errorf("agentjob: job %s is not held", id)
	}
	st := j.State
	st.Status = Ready
	st.Held = false
	st.HeldReason = ""
	return s.SetStatus(id, st)
}

// Pause transitions a running job to paused. It is idempotent: if the job
// is already paused nothing changes and nil is returned. The paused job can
// later be resumed back to ready with SetStatus(Ready).
func (s *Store) Pause(id string) error {
	j, err := s.Get(id)
	if err != nil {
		return err
	}
	if j.Status == Paused {
		return nil
	}
	if j.Status != Running {
		return fmt.Errorf("job %s is %s, not running", id, j.Status)
	}
	j.Status = Paused
	return s.setState(id, j.State)
}

// Stop parks a running job: the round is killed and the job is taken out
// of the active queue, so the agent-run loop skips to the next work. It is
// the counterpart of Pause, but the job is not left in the queue; re-queue
// it later with SetStatus(Ready). Like Pause, it is a no-op when the job
// is already parked, and it refuses a job that is not running: a signal
// that lands after a clean finish must not park a done or skipped job.
// A loop job parked on an approval (waiting, reason approval, card
// ELR-108) stops too: its awaiting_approval ops are closed as cancelled
// first, so nothing waits on a decision that will never come.
func (s *Store) Stop(id string) error {
	j, err := s.Get(id)
	if err != nil {
		return err
	}
	if j.Status == Parked {
		return nil
	}
	approvalWait := j.Status == Waiting && j.WaitReason == WaitApproval
	if j.Status != Running && !approvalWait {
		return fmt.Errorf("job %s is %s, not running", id, j.Status)
	}
	if approvalWait {
		ops, err := s.Ops(id)
		if err != nil {
			return err
		}
		for _, op := range ops {
			if op.Status != OpAwaitingApproval {
				continue
			}
			op.Status = OpCancelled
			if err := s.PutOp(id, op); err != nil {
				return err
			}
		}
	}
	j.Status = Parked
	return s.setState(id, j.State)
}

// Restart puts a running job back to ready for a fresh run (the "!restart"
// chat command kills the round and re-queues it). It is the counterpart of
// Pause, but a no-op when the job is not running: a signal that lands after
// a clean finish must not re-run a done or skipped job.
func (s *Store) Restart(id string) error {
	j, err := s.Get(id)
	if err != nil {
		return err
	}
	if j.Status != Running {
		return nil
	}
	j.Status = Ready
	return s.setState(id, j.State)
}

// WriteFile stores a named artifact (output.txt, transcript.txt) for a job.
func (s *Store) WriteFile(id, name string, data []byte) error {
	if err := os.MkdirAll(s.JobDir(id), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.JobDir(id), name), data, 0o644)
}

// ReadFile loads a named artifact from a job directory. It returns
// os.ErrNotExist when the file is missing.
func (s *Store) ReadFile(id, name string) ([]byte, error) {
	if !safeJobID(id) || filepath.Base(name) != name {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(filepath.Join(s.JobDir(id), name))
}

// ValidID is true when id is a single path segment (no traversal).
func ValidID(id string) bool {
	return id != "" && filepath.Base(id) == id && id != "." && id != ".."
}

func safeJobID(id string) bool { return ValidID(id) }
