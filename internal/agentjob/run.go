package agentjob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/brainlease"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/inbox"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/photo"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/power"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	jobrunner "github.com/ImMakingAJarvis/ai-agent-build/internal/runner"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

var prRe = regexp.MustCompile(`https://github\.com/[\w.-]+/[\w.-]+/pull/\d+`)

// Runner runs claimed jobs and records the result.
type Runner struct {
	// Lane is the dispatch lane this runner serves ("" = the default
	// agent-run lane, "cloud" = scripts/agent-cloud). It is recorded on
	// the job's state so a stop signal finds the lane running the job.
	Lane string
	// Worker is the worker index (1..N) within a multi-worker lane. The
	// cloud lane runs up to cloud_workers parallel loops; each records its
	// index here so the dashboard Stop button can target one worker. 0 =
	// single-worker lane (agent-run, or cloud with cloud_workers=1).
	Worker int
	// DriverSpec and DriverReason are what the dispatcher resolved for this
	// round: the job's own spec driver, and the closed-set reason
	// agentjob.ResolveDriver picked RanWith. Recorded on the job state next
	// to RanWith so a divergence is visible without auditing the store
	// (imp-20261214-adb1d2). Empty when the caller did not resolve — an old
	// agent-run, or a hand-run `jarvis-jobs run -driver`.
	DriverSpec   string
	DriverReason string
	Store        *Store
	History      *queue.History
	// Command builds the agent command for a driver, full prompt, and reasoning
	// effort level. The default is agent-local (local, and igpu pointed at the
	// iGPU engine) or claude --model $AGENT_STAGE2_MODEL (sonnet) /
	// $AGENT_OPUS_MODEL (opus).
	Command func(driver, prompt, effort string) *exec.Cmd
	// PhotoCommand builds the executor for a photo-tagged job — a photo job
	// runs as plain code, with NO model round (no brain, no iGPU helper).
	// The default is `jarvis-photo make --job <id>`: it publishes the
	// image.generate request and waits for the window controller and worker
	// to generate, then delivers the image to Discord, marks the job sent,
	// and queues the job's optional follow-up.
	PhotoCommand func(jobID string) *exec.Cmd
	// PRLookup finds a PR URL for a branch when the output has none. The
	// default asks gh. Return "" if there is none.
	PRLookup func(branch string) string
	// CheckRunner runs one acceptance command for the finish gate
	// (acceptance.go); nil runs it with bash in the worktree.
	CheckRunner CheckRunner
	// OnEnd, if set, is called once a round has settled a job in a
	// terminal status (done or failed) with the tail of the round's
	// output. The error queue hangs here (internal/errq: a failed job
	// files a report; an error-fix job resolves its waiters). It runs
	// after the status is stored, so it may park the job again.
	OnEnd func(j Job, out string)
	// Events, if set, publishes the round's lifecycle events on the
	// events exchange: agent.<job>.started when a round begins and
	// agent.<job>.<done|failed|yielded> when it settles (plg-8). nil
	// (the zero value) publishes nothing — wire it with
	// ConnEvents(conn) in the caller. A publish error is logged and
	// otherwise ignored: an event never fails a round.
	Events func(ctx context.Context, e queue.Event) error
	// Brief returns the stage-3 rules for a driver. The default reads
	// $JARVIS_CONF/stage3-<driver>.txt.
	Brief func(driver string) string
	// StackStatus returns the machine snapshot included in the round
	// prompt (default: runs jarvis-stack-status). Return "" to omit it.
	StackStatus func() string
	// Capabilities returns the capability catalog included in the round
	// prompt (default: runs `jarvis-mq caps` — the event toolbox: where
	// each capability runs, what it costs, queue depth, typical runtime).
	// Return "" to omit it.
	Capabilities func() string
	// Mailbox returns the waiting mail for the round prompt (plan §3.8,
	// EVB-36 — the mailbox drain step): the driver's agent identity
	// (local → brain, igpu → igpu-helper, sonnet → sonnet, opus →
	// planner, superagent → brain) sees its inbox in its own round.
	// Default: peeks it with `jarvis-mq inbox`. Return "" to omit it
	// (empty inbox or tool missing — mail is durable, nothing is lost).
	Mailbox func(driver string) string
	// BoardBrief returns the message-board brief for the round prompt,
	// injected directly after the MAILBOX section (plg-20): what the board
	// (plugin message-board) holds that the round should see at start.
	// Default: runs `jarvis-mq board brief` under the same 15 s timeout as
	// the mailbox peek. Return "" to omit it — the plugin off, an empty
	// board, a missing tool, an error or a timeout all yield no brief and
	// the round proceeds without it.
	BoardBrief func() string
	// Tee, if set, also receives the agent's raw round output live.
	// The entry points (jarvis-jobs run / run -auto, behind the agent-run
	// and agent-cloud units) deliberately leave it nil so the stream stays
	// out of the service log; the durable copies are transcript.txt and
	// the live stream below.
	Tee io.Writer
	// SetTranscriptRef, if set, is called at the round end with the path of
	// the round's compressed transcript sidecar — the raw event stream of
	// <transcript-dir>/<job>-<round>.jsonl, zstd-compressed to .zst (see
	// internal/runner and jobs.transcript_ref, migration 0002). The
	// jarvis-jobs CLI wires it to the jobdb store when the pg backend is
	// on. Transcript failures are logged inside the sidecar and never fail
	// the round; when unset or failed, jobs.transcript_ref stays NULL.
	SetTranscriptRef func(jobID, ref string)
	// SignalFile, if non-empty, is polled during job execution. When it
	// appears (written by the Discord watcher on an incoming user message),
	// the running command is cancelled and the job is paused so the agent
	// can answer the user immediately.
	SignalFile string
	// RestartSignalFile, if non-empty, is polled during job execution. When
	// it appears (written by jarvis-chat on a "!restart" DM), the running
	// command is killed and the job is put back to ready, so the agent-run
	// loop starts the same job over in a fresh conversation. The file is
	// consumed, and a stale file from a previous round is cleared by
	// agent-run before it starts the next one.
	RestartSignalFile string
	// StopSignalFile, if non-empty, is polled during job execution. When it
	// appears (written by the dashboard's Stop button or `jarvis-jobs stop`),
	// the running command is killed and the job is parked: out of the active
	// queue, so the agent-run loop skips to the next work. The file is
	// consumed, and a stale file from a previous round is cleared by
	// agent-run before it starts the next one.
	StopSignalFile string
	// ReplySignalFile, if non-empty, is written by signalWatcher when a
	// Discord message arrives but the engine slot is free — the round is NOT
	// paused. After the job completes, agent-run checks for this file and
	// sends a light reply before continuing.
	ReplySignalFile string
	// EngineSlotCheck reports whether the engine's chat slot is currently
	// busy. When true, an incoming message causes a pause. When false, the
	// round keeps running and a reply is deferred until it completes.
	// The default (when nil) always returns true (slot busy).
	EngineSlotCheck func() bool
	// EngineURL is the base URL of the llama.cpp engine (e.g.
	// http://localhost:11434). When set, pause saves the work slot's KV
	// cache and resume restores it. When empty (Ollama/vLLM), save/restore
	// are no-ops.
	EngineURL string
	// Leases is the brain-slot client (internal/brainlease) the runner takes
	// its build-slot lease with (card lw-4). nil uses the default
	// (RESOURCED_URL, else resourced's listen address).
	Leases *brainlease.Client
	// WorkSlotID is the llama.cpp slot ID used for work jobs (default 0).
	WorkSlotID int
	// Pickup is called after a successful Claim (Discord parrot reaction).
	// Defaults to defaultDiscordPickup, which never fails the job.
	Pickup func(Job)
	// Power, if set, starts a power sampler for a job directory and
	// returns a stop function reporting the accumulated watt-hours.
	// The default (nil) disables sampling. See internal/power.
	Power func(jobDir string) func() float64
	// TreeSlug is the shared-mainline repo slug whose per-job worktree
	// rounds run in (shared mainline J5). Empty — the zero value — disables
	// trees and the round runs in the inherited cwd; the jarvis-jobs CLI
	// sets it. See worktree.go.
	TreeSlug string
	// TreeCLI, TreeGet, TreeFinish and TreeRelease override the jarvis-worktree
	// CLI calls (tests, and callers that wire the store in-process).
	TreeCLI     string
	TreeGet     func(jobID string) (string, error)
	TreeFinish  func(jobID string) (string, error)
	TreeRelease func(jobID string) error
	// OpenPRs maps the head branch of every open PR to its URL, for stacking
	// a job on its unmerged dependencies (stack.go). nil asks gh.
	OpenPRs func(ctx context.Context, dir string) (map[string]string, error)
	// MainlineDir is the live checkout tree notes are copied back into
	// before release (default DefaultMainlineDir).
	MainlineDir string

	// restartSigMu guards rsig: the content of the restart-signal file that
	// interrupted the current round (e.g. "!fixnow"), captured by
	// signalWatcher before it consumes the file. Run() reads it after Wait to
	// decide whether the killed round's context should be saved (fixnow.go).
	restartSigMu sync.Mutex
	rsig         string
}

// setRestartSig records what triggered the round's restart (fixnow.go).
func (r *Runner) setRestartSig(s string) {
	r.restartSigMu.Lock()
	r.rsig = s
	r.restartSigMu.Unlock()
}

// restartSig returns what triggered the round's restart, "" for a fresh run.
func (r *Runner) restartSig() string {
	r.restartSigMu.Lock()
	defer r.restartSigMu.Unlock()
	return r.rsig
}

// readRestartSignal returns the trimmed content of a restart-signal file —
// the command that wrote it ("!fixnow", "!restart", "!photonow") — or "" when
// the file is missing or empty.
func readRestartSignal(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// sidecarLogf is the logf the transcript sidecar (internal/runner) logs
// through: every transcript failure carries the agentjob prefix like the
// rest of the round's log lines.
func sidecarLogf(format string, args ...any) {
	log.Printf("agentjob: "+format, args...)
}

// ErrTimeBudget prefixes the error of a round killed at its time budget.
const ErrTimeBudget = "time budget used up"

// IsPaidDriver reports whether driver runs on the paid Anthropic API (the
// claude binary, the cloud lane) rather than on this machine. The answer is
// the registry's: every location:cloud model is a driver (driver.go), so this
// defers to IsCloudDriver rather than keeping its own list.
func IsPaidDriver(driver string) bool { return IsCloudDriver(driver) }

// ModelFor names the model a driver uses.
func ModelFor(driver string) string {
	if driver == "sonnet" {
		if m := os.Getenv("AGENT_STAGE2_MODEL"); m != "" {
			return m
		}
		return "sonnet"
	}
	if driver == "haiku" {
		// The cheapest paid tier: the error queue's second rung
		// (local → haiku → sonnet → opus, internal/errq ladder).
		if m := os.Getenv("AGENT_HAIKU_MODEL"); m != "" {
			return m
		}
		return "haiku"
	}
	if driver == "opus" {
		if m := os.Getenv("AGENT_OPUS_MODEL"); m != "" {
			return m
		}
		return "opus"
	}
	if driver == DriverFable {
		// A registry cloud executor (claude-fable-5-1, the default split
		// executor) with no driver alias until imp-20261214-adb1d2. Without
		// this arm a fable job fell through to the bottom of the function
		// and ran on the local brain — the same silent downgrade this job
		// exists to end.
		if m := os.Getenv("AGENT_FABLE_MODEL"); m != "" {
			return m
		}
		return "fable"
	}
	if driver == "igpu" {
		if m := os.Getenv("IGPU_MODEL"); m != "" {
			return m
		}
		return "jarvis-igpu"
	}
	if driver == "superagent" {
		// The Super Agent's loop runs on the local brain by default;
		// SUPERAGENT_MODEL pins a different engine model.
		if m := os.Getenv("SUPERAGENT_MODEL"); m != "" {
			return m
		}
		return ModelFor("local")
	}
	if m := os.Getenv("LOCAL_MODEL"); m != "" {
		return m
	}
	return "jarvis-brain"
}

// igpuURL is the base URL of the small always-on iGPU engine.
func igpuURL() string {
	if u := os.Getenv("IGPU_URL"); u != "" {
		return u
	}
	return "http://localhost:11435"
}

// igpuContextTokens is the iGPU engine's context size (its --ctx-size),
// which caps the Claude Code context window for an iGPU round. Keep it in
// sync with the jarvis-engine-igpu container (docker-compose.yml, service
// engine-igpu).
func igpuContextTokens() string {
	if v := os.Getenv("IGPU_CONTEXT_TOKENS"); v != "" {
		return v
	}
	return "65536"
}

func defaultCommand(driver, prompt, effort string) *exec.Cmd {
	// The Super Agent runs its own plan→act→verify loop (cmd/superagent)
	// instead of the Claude Code harness. The round prompt is its goal, it
	// works in the inherited CWD (the repo), and it streams plain progress
	// to stdout (the Runner tees that to the transcript). Exit 0 = goal met.
	if driver == "superagent" {
		env := append([]string{}, os.Environ()...)
		env = stripEnv(env, "JARVIS_MODEL")
		env = append(env, "JARVIS_MODEL="+ModelFor(driver))
		cmd := exec.Command("superagent", prompt)
		cmd.Env = env
		return cmd
	}
	bin := "agent-local"
	args := []string{"--dangerously-skip-permissions"}
	if IsPaidDriver(driver) {
		// The paid API drivers run the claude binary pinned to their model
		// (sonnet, or opus for the harder rounds the local model can't handle).
		bin = "claude"
		args = []string{"--model", ModelFor(driver), "--dangerously-skip-permissions"}
	}
	canon := queue.CanonicalEffort(effort, "coding")
	env := append([]string{}, os.Environ()...)
	// JARVIS_MODEL tells the round which model is driving it, so the agent
	// can prefix its board comments with the model name (P6).
	env = stripEnv(env, "JARVIS_MODEL")
	env = append(env, "JARVIS_MODEL="+ModelFor(driver))
	if driver == "igpu" {
		// The small iGPU model: agent-local pointed at the iGPU engine.
		// agent-local honours pre-set LOCAL_MODEL/ENGINE_URL/
		// LOCAL_CONTEXT_TOKENS over its local.env, so strip any stale
		// copies from the inherited environment first. Max output is
		// capped well under the iGPU context so one response can never
		// overflow it.
		env = stripEnv(env, "ENGINE_URL")
		env = stripEnv(env, "LOCAL_MODEL")
		env = stripEnv(env, "LOCAL_CONTEXT_TOKENS")
		env = stripEnv(env, "CLAUDE_CODE_MAX_OUTPUT_TOKENS")
		env = stripEnv(env, "CLAUDE_CODE_DISABLE_CLAUDE_MDS")
		env = append(env,
			"ENGINE_URL="+igpuURL(),
			"LOCAL_MODEL="+ModelFor("igpu"),
			"LOCAL_CONTEXT_TOKENS="+igpuContextTokens(),
			// 8K of output leaves room for the CLAUDE.md files (~11K),
			// which iGPU rounds load like any other round.
			"CLAUDE_CODE_MAX_OUTPUT_TOKENS=8192",
		)
	}
	if canon == queue.EffortOff {
		env = append(env, "CLAUDE_CODE_DISABLE_THINKING=1", "MAX_THINKING_TOKENS=0")
	} else if ce := queue.ClaudeEffort(canon); ce != "" {
		args = append(args, "--effort", ce)
		env = append(env, "CLAUDE_CODE_EFFORT_LEVEL="+ce)
	}
	// stream-json emits the agent's thoughts, tool calls, and results as
	// JSON lines as they happen (the dashboard live-streams them, and the
	// job log page parses them); --verbose is required with stream-json in
	// print mode, and --include-partial-messages streams token deltas.
	args = append(args, "--output-format", "stream-json", "--verbose", "--include-partial-messages")
	args = append(args, "-p", prompt)
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	return cmd
}

func defaultPRLookup(branch string) string {
	tok, err := exec.Command("ghapp-token").Output()
	if err != nil {
		return ""
	}
	cmd := exec.Command("gh", "pr", "list", "--head", branch, "--state", "all", "--json", "url", "--jq", ".[0].url")
	cmd.Env = append(os.Environ(), "GH_TOKEN="+strings.TrimSpace(string(tok)))
	out, _ := cmd.Output()
	return strings.TrimSpace(string(out))
}

func (r *Runner) brief(driver string) string {
	if r.Brief != nil {
		return r.Brief(driver)
	}
	conf := os.Getenv("JARVIS_CONF")
	if conf == "" {
		home, _ := os.UserHomeDir()
		conf = home + "/.config/jarvis"
	}
	b, _ := os.ReadFile(fmt.Sprintf("%s/stage3-%s.txt", conf, driver))
	return string(b)
}

// defaultStackStatus runs jarvis-stack-status and returns its report for
// the round prompt. The report is kept even on a non-zero exit (the tool
// prints the full report and exits 1 when something is down — a down
// engine is exactly the state a round needs to see). It returns "" only
// when the tool is missing, times out, or prints no report.
func defaultStackStatus() string {
	bin := "/usr/local/bin/jarvis-stack-status"
	if _, err := os.Stat(bin); err != nil {
		bin = "jarvis-stack-status"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin).CombinedOutput()
	s := strings.TrimSpace(string(out))
	if ctx.Err() == context.DeadlineExceeded {
		return "" // never block the round on a wedged snapshot
	}
	if err != nil && !strings.Contains(s, "STACK") {
		return "" // missing tool or no report
	}
	return s
}

func (r *Runner) stackStatus() string {
	if r.StackStatus != nil {
		return r.StackStatus()
	}
	return defaultStackStatus()
}

// defaultCapabilities runs `jarvis-mq caps` and returns the catalog for the
// round prompt: one line per capability — where it runs, the cost
// ("needs brain out" / "runs alongside you"), the current queue depth, the
// typical runtime. The lines are designed to be read, not parsed. Like the
// snapshot, a non-zero exit still yields output (the depths print as "-"
// when the broker is down); it returns "" only when the tool is missing or
// prints no catalog, so a wedged toolbox never blocks a round.
func defaultCapabilities() string {
	bin := "/usr/local/bin/jarvis-mq"
	if _, err := os.Stat(bin); err != nil {
		bin = "jarvis-mq"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "caps").CombinedOutput()
	s := strings.TrimSpace(string(out))
	if ctx.Err() == context.DeadlineExceeded {
		return "" // never block the round on a wedged catalog
	}
	if err != nil && !strings.Contains(s, "where=") {
		return "" // missing tool or no catalog lines
	}
	return s
}

func (r *Runner) capabilities() string {
	if r.Capabilities != nil {
		return r.Capabilities()
	}
	return defaultCapabilities()
}

// MailboxIdentityFor maps a round driver to the agent identity whose inbox
// its round reads (plan §3.8, EVB-36): a local round IS the brain, an igpu
// round is the iGPU helper, and the API drivers are their own identities.
// planner has no driver of its own yet — its rounds run on the opus driver,
// so opus reads agent.planner.inbox. superagent runs on the local brain.
func MailboxIdentityFor(driver string) string {
	switch driver {
	case "igpu":
		return "igpu-helper"
	case "sonnet":
		return "sonnet"
	case "haiku":
		return "haiku"
	case "opus":
		return "planner"
	default:
		return "brain"
	}
}

// defaultMailbox peeks the driver's identity inbox and returns the
// `jarvis-mq inbox` output for the round prompt (plan §3.8, EVB-36). The
// peek is non-destructive: the messages stay in the inbox until the round
// takes them, and a wake keeps its message for the woken round. It returns
// "" on an empty or missing inbox or a wedged tool — mail is durable on the
// broker, so a missed peek is retried next round, never lost.
func defaultMailbox(driver string) string {
	id := MailboxIdentityFor(driver)
	bin := "/usr/local/bin/jarvis-mq"
	if _, err := os.Stat(bin); err != nil {
		bin = "jarvis-mq"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "inbox", id, "-n", "10").CombinedOutput()
	s := strings.TrimSpace(string(out))
	if ctx.Err() == context.DeadlineExceeded {
		return "" // never block the round on a wedged broker
	}
	if err != nil || s == "" || s == queue.MailboxQueueName(id)+": empty" {
		return ""
	}
	return s
}

func (r *Runner) mailbox(driver string) string {
	if r.Mailbox != nil {
		return r.Mailbox(driver)
	}
	return defaultMailbox(driver)
}

// mailboxInstructions is the one-liner that tells the round what to do with
// the mail (EVB-36): act on it in this round, and clear it only once it is
// handled.
const mailboxInstructions = "Process this mail in this round: a review_request gets its review done and a reply via `jarvis-mq answer <from> --corr <corr> \"<verdict and findings>\"`; a question gets an `answer` the same way; an fyi/handoff gets read, then cleared with `jarvis-mq take <identity>`."

// mailboxSection renders the round prompt's mailbox block (plan §3.8,
// EVB-36 — the agent-run/mailbox drain step): the driver's identity sees
// its waiting mail at the start of its round. Empty inbox → no section, so
// an idle round is prompt-identical to before.
func (r *Runner) mailboxSection(driver string) string {
	mail := r.mailbox(driver)
	if mail == "" {
		return ""
	}
	id := MailboxIdentityFor(driver)
	var b strings.Builder
	fmt.Fprintf(&b, "\nMAILBOX — waiting mail in %s (the agent-to-agent channel, plan §3.8):\n%s\n", queue.MailboxQueueName(id), mail)
	fmt.Fprintf(&b, "%s\n", mailboxInstructions)
	return b.String()
}

// boardBriefTimeout bounds the `jarvis-mq board brief` call — the same 15 s
// as the mailbox peek (defaultMailbox): a slow or wedged board must never
// stall round start. Overridable in tests.
var boardBriefTimeout = 15 * time.Second

// boardBriefBin overrides the jarvis-mq binary defaultBoardBrief runs
// (tests); empty means the normal resolution.
var boardBriefBin string

// defaultBoardBrief fetches the message-board brief (plg-20) by running
// `jarvis-mq board brief`. The CLI prints nothing when the message-board
// plugin is off, so an idle board is prompt-identical to before. A timeout
// yields no brief (the round proceeds), any other error is logged once and
// the round continues without the brief — the board is a nicety, never a
// blocker.
func defaultBoardBrief() string {
	bin := boardBriefBin
	if bin == "" {
		bin = "/usr/local/bin/jarvis-mq"
		if _, err := os.Stat(bin); err != nil {
			bin = "jarvis-mq"
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), boardBriefTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "board", "brief").CombinedOutput()
	s := strings.TrimSpace(string(out))
	if ctx.Err() == context.DeadlineExceeded {
		log.Printf("agentjob: board brief timed out after %s — round proceeds without it", boardBriefTimeout)
		return ""
	}
	if err != nil {
		// A tool that is not installed stays quiet (same convention as the
		// mailbox peek); anything else is logged once, the round continues.
		if !errors.Is(err, exec.ErrNotFound) {
			log.Printf("agentjob: board brief failed: %v", err)
		}
		return ""
	}
	return s
}

func (r *Runner) boardBrief() string {
	if r.BoardBrief != nil {
		return r.BoardBrief()
	}
	return defaultBoardBrief()
}

// boardBriefSection renders the round prompt's board block (plg-20),
// placed directly after the MAILBOX section. Empty brief — plugin off, no
// posts, error, or timeout — → no section; jobs already running when the
// brief is added keep working, the section is simply absent for them.
func (r *Runner) boardBriefSection() string {
	brief := r.boardBrief()
	if brief == "" {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nBOARD — message board brief (jarvis-mq board brief; plugin: message-board):\n%s\n", brief)
	return b.String()
}

// continuationBlock renders the resume context for a woken round (plan
// §3.5, EVB-16): the job's continuation.md — what it was doing, what is in
// flight, the exact next step, written by the yielding round — plus the
// results that arrived on its reply queue while it waited. Every cross-model
// hop is visible: the woken round is handed what it was doing and what came
// back, clearly marked, before the job's original instructions. It returns
// "" when the job has no continuation.md (it never yielded) — an ordinary
// round is prompt-identical to before.
func (r *Runner) continuationBlock(j Job) string {
	if r.Store == nil {
		return ""
	}
	md, err := os.ReadFile(r.Store.ContinuationMDPath(j.ID))
	if err != nil {
		return ""
	}
	// Correlation ids to report on: the spec's WaitOn (Yield keeps it in
	// step), falling back to the continuation's twin.
	waitOn := j.WaitOn
	if len(waitOn) == 0 {
		if c, cerr := r.Store.ReadContinuation(j.ID); cerr == nil && c != nil {
			waitOn = c.WaitOn
		}
	}
	// Result refs, in priority order: the wake record (the wake that produced
	// this round), the results sidecar (a result that raced the wake, or a
	// re-yield chain), then the continuation's refs.
	refs := map[string]string{}
	rec, werr := r.Store.ReadWake(j.ID)
	for corr, ref := range rec.Results {
		refs[corr] = ref
	}
	if res, rerr := r.Store.RecordedResults(j.ID); rerr == nil {
		for corr, rr := range res {
			if _, ok := refs[corr]; !ok {
				refs[corr] = rr.Ref
			}
		}
	}
	if c, cerr := r.Store.ReadContinuation(j.ID); cerr == nil && c != nil {
		for corr, ref := range c.ResultRefs {
			if _, ok := refs[corr]; !ok {
				refs[corr] = ref
			}
		}
	}

	var b strings.Builder
	b.WriteString("\n=== CONTINUATION — you yielded earlier; this round resumes the job, it does not start it ===\n")
	b.WriteString(strings.TrimSpace(string(md)))
	b.WriteString("\n")
	if len(waitOn) > 0 {
		b.WriteString("\nRESULTS — what came back while the job waited:\n")
		for _, corr := range waitOn {
			if ref, ok := refs[corr]; ok {
				fmt.Fprintf(&b, "- %s: %s\n", corr, ref)
			} else {
				fmt.Fprintf(&b, "- %s: (not arrived yet)\n", corr)
			}
		}
		if werr == nil && rec.Reason == WakeTimeout {
			b.WriteString("\nWARNING: the wait deadline passed before every result arrived — the results above may be PARTIAL. Check which corrs are still missing before acting on them.\n")
		}
		fmt.Fprintf(&b, "Full result messages (payloads, artifacts, errors): jarvis-mq results %s\n", queue.FlowQueueName(j.ID))
	}
	b.WriteString("=== END CONTINUATION ===\n")
	return b.String()
}

// capsCostModel is the cost heuristic in the round prompt (plan §3.7,
// EVB-31): the swap bracket is the expensive part, and one window is
// shared by everything submitted before the yield — so batch the GPU
// requests. The ~2 min figure is measured, not guessed (2026-11-12
// Phase 4 gate run: window open → brain back, image included —
// docs/archive/e2e-event-flow-gate-2026-11-12.md).
const capsCostModel = "Cost model: submitting a capability that is \"needs brain out\" costs ~2 min of swap (the window bracket, shared); batch requests — if you will need several such capabilities, submit them all before yielding (one window, one wake). A cpu or igpu placement costs no window and starts now. A gpu placement marked \"co-schedules in free VRAM\" costs no window either, but it only starts when the brain has left its footprint (the GB in the line) free — with the brain resident (~23 of 24 GB) it waits in the lease queue for a grant, possibly for hours, so prefer the capability's cpu/igpu placement when that is good enough."

// askOwnerNote tells a round how to get an answer it cannot do without.
const askOwnerNote = "\n\nIf you cannot go on without the owner's answer, run `jarvis-jobs ask $JARVIS_JOB_ID \"<one clear question>\" --done \"<what you finished>\"` and end the round: the job waits, the owner is told, and the next round gets the answer. If you are waiting for a pull request to be merged, add `--pr <number>` (repeatable): the job then also wakes by itself when it merges. Do not use jarvis-discord ask or a task comment for that.\n"

// Prompt is the stage-3 rules, the machine snapshot, the capability
// catalog (the event toolbox), the driver's waiting mailbox mail (the
// mailbox drain step, plan §3.8), and the job text (plus any typed note).
// A woken round additionally gets its continuation (continuationBlock)
// between the branch line and the instructions.
func (r *Runner) Prompt(j Job, driver, note string) string {
	var b strings.Builder
	b.WriteString(r.brief(driver))
	if snap := r.stackStatus(); snap != "" {
		fmt.Fprintf(&b, "\nMACHINE SNAPSHOT at round start (jarvis-stack-status):\n%s\nTreat this as the current state of the machine: containers, loaded engines + VRAM, services, job queue, swap window. Do not re-discover the layout (systemctl list-units, ss -tlnp, docker ps, curl to engine ports). Probe deeper only when the job's evidence contradicts this snapshot, or while debugging a specific failure.\n", snap)
	}
	// The event toolbox (plan §3.7, EVB-31): the brain sees its
	// capabilities and their cost every round, so it reaches for the
	// architecture instead of doing the work itself. Omitted when the
	// catalog is empty (tool missing or the hook returns "").
	if caps := r.capabilities(); caps != "" {
		fmt.Fprintf(&b, "\nCAPABILITIES (jarvis-mq caps — the event toolbox; submit with `jarvis-mq submit <cap>`, the Result lands on $JARVIS_REPLY_QUEUE):\n%s\n%s\n", caps, capsCostModel)
	}
	// The mailbox drain step (plan §3.8, EVB-36): the driver's identity sees
	// its waiting mail at the start of the round — a review request, a
	// question, an fyi. Omitted when the inbox is empty, so an idle round is
	// prompt-identical to before.
	b.WriteString(r.mailboxSection(driver))
	// The message-board brief (plg-20), directly after MAILBOX: the board's
	// latest at round start. Omitted when the plugin is off, the board is
	// empty, or the fetch errors or times out — round start never waits on
	// the board, and jobs already running when this lands simply never see
	// the section.
	b.WriteString(r.boardBriefSection())
	fmt.Fprintf(&b, "\n=== YOUR JOB THIS ROUND: %s — %s ===\n", j.ID, j.Title)
	if j.Branch != "" {
		fmt.Fprintf(&b, "Branch: %s\n", j.Branch)
	}
	if cont := r.continuationBlock(j); cont != "" {
		b.WriteString(cont)
	}
	// A round cut off by a !fixnow preemption resumes with its saved context
	// (fixnow.go). The check always runs and is empty for a novel job; it
	// consumes the record so the block appears exactly once.
	if fc := TakeFixNowContext(j.ID); fc != nil {
		b.WriteString(fixNowResumeBlock(fc))
	}
	b.WriteString(j.Instructions)
	b.WriteString(r.acceptancePromptBlock(j))
	if r.Store != nil {
		b.WriteString(r.Store.answersBlock(j.ID))
	}
	b.WriteString(askOwnerNote)
	if note != "" {
		fmt.Fprintf(&b, "\n\nInstructions from me for this round (they take priority): %s\n", note)
	}
	// Messages the owner sent while the agent was idle (queue site or
	// `jarvis-jobs message`). The running session picks up mid-round
	// messages itself via the owner-message hook; this is the round-start
	// path for anything that was waiting.
	if msgs, err := inbox.Drain(); err == nil && strings.TrimSpace(msgs) != "" {
		fmt.Fprintf(&b, "\n\nMessages from me sent while the agent was idle (they take priority):\n%s\n", msgs)
	}
	// The job-notes spec (pgq-28): every round's closing instructions end
	// with the job-notes.md requirement, so the round that did the work
	// writes what a future round needs before its context dies. finish()
	// stores the file (or the result text when none was written) under the
	// job.
	b.WriteString("\n\n" + jobrunner.JobNotesSpec)
	return b.String()
}

// streamResultText returns the agent's final answer when the output is
// stream-json (a trailing {"type":"result","result":"..."} line), so
// summaries show the reply text instead of the raw event. Any other
// output (plain-text runs, error tails) is returned unchanged.
func streamResultText(out string) string {
	lines := strings.Split(out, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(line), &ev) != nil {
			break
		}
		if ev["type"] == "result" {
			if r, _ := ev["result"].(string); strings.TrimSpace(r) != "" {
				return r
			}
		}
		break
	}
	return out
}

// streamSessionID returns the Claude Code session id of a round whose
// output is a stream-json transcript — the final result event's id,
// falling back to the first system/init id. "" when the transcript
// carries no session id (the command died before init, or it is not a
// stream-json transcript at all).
func streamSessionID(out string) string {
	var initSID string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		sid, _ := ev["session_id"].(string)
		if sid == "" {
			continue
		}
		switch ev["type"] {
		case "system":
			if initSID == "" {
				initSID = sid
			}
		case "result":
			return sid
		}
	}
	return initSID
}

// recordSessionID stores the yielding round's Claude Code session id in
// the job's continuation.json (plan tasks 16/18): a future resume can
// re-attach the round's conversation with --resume <sid>. The RMW takes
// the job lock (the one Claim uses) so it does not race the switchboard's
// own continuation updates; a lost write only costs one result ref, which
// RecordResult re-adds and which results.json holds authoritatively.
func (r *Runner) recordSessionID(id, sid string) {
	lock, err := os.OpenFile(filepath.Join(r.Store.JobDir(id), "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	c, err := r.Store.ReadContinuation(id)
	if err != nil || c.SessionID == sid {
		return
	}
	c.SessionID = sid
	_ = r.Store.WriteContinuation(c)
}

// claudeSessionFile is the on-disk transcript of a Claude Code session:
// $HOME/.claude/projects/<cwd, non-alphanumerics → "-">/<sid>.jsonl — the
// same layout the claude binary uses, for the same working directory the
// round ran in. "" when HOME is unknown.
func claudeSessionFile(cwd, sid string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	slug := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, cwd)
	return filepath.Join(home, ".claude", "projects", slug, sid+".jsonl")
}

// resumeFitMargin is the headroom (tokens) a resumed session must leave
// under its driver's context window: the new round's prompt (job
// instructions + continuation + snapshot) plus the compaction request's
// own overhead. A session that grew past window−margin is not re-attached.
const resumeFitMargin = 16384

// resumeSessionID returns the session id a woken job's round should
// re-attach with --resume, or "" for the ordinary fresh round: the
// continuation must record a session id (finish records it when a round
// yields, plan tasks 16/18), the session file must still be on disk, and
// the session must still fit the CURRENT driver's context window.
// The experiment behind the flag: docs/benchmarks/resume-vs-continuation.md.
func (r *Runner) resumeSessionID(id, treeDir, driver string) string {
	c, err := r.Store.ReadContinuation(id)
	if err != nil || c.SessionID == "" {
		return ""
	}
	// The session file lives under the claude project dir of the cwd the
	// round runs in: the per-job tree when trees are on (J5), the inherited
	// cwd otherwise. claudeSessionFile slugifies it, so the lookup and the
	// round's cwd must agree or a woken round silently starts fresh.
	cwd := treeDir
	if cwd == "" {
		cwd, err = os.Getwd()
		if err != nil {
			return ""
		}
	}
	sf := claudeSessionFile(cwd, c.SessionID)
	if _, err := os.Stat(sf); err != nil {
		return ""
	}
	// Fit check: a session that outgrew the current driver's window must
	// not be re-attached. The driver can differ from the one that created
	// the session (a spec-driver job whose earlier wakes ran on the brain
	// lane), and a re-attach then dies on its first API call: the resumed
	// request — and the auto-compaction of it, which re-sends the whole
	// history — exceeds the engine's --ctx-size ("Prompt is too long",
	// job xolotl-dsv41-serve-1, 2026-12-22: a ~200K-token brain session
	// re-attached by the 64K igpu driver). A fresh round is the safe
	// fallback — the continuation block carries the job state.
	if w := contextWindowFor(driver); w > 0 {
		if s := sessionPromptTokens(sf); s > w-resumeFitMargin {
			log.Printf("agentjob: %s: session %s is ~%d tokens, does not fit the %s driver's %d-token window (margin %d): starting a fresh round instead of --resume",
				id, c.SessionID, s, driver, w, resumeFitMargin)
			return ""
		}
	}
	return c.SessionID
}

// contextWindowFor returns the fixed context window (tokens) of a driver's
// engine, mirroring what agent-local exports as
// CLAUDE_CODE_MAX_CONTEXT_TOKENS for that driver. 0 means no fixed local
// window: the paid API drivers manage their own, and an unknown driver is
// not second-guessed.
func contextWindowFor(driver string) int {
	switch driver {
	case "igpu":
		n, err := strconv.Atoi(igpuContextTokens())
		if err != nil || n < 1 {
			return 0
		}
		return n
	case "local", "":
		// agent-local honours a pre-set LOCAL_CONTEXT_TOKENS over its
		// 262144 (256K brain) default.
		if v := os.Getenv("LOCAL_CONTEXT_TOKENS"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				return n
			}
		}
		return 262144
	}
	return 0
}

// usageTokRe picks the four token counts of a session transcript's usage
// record. The leading quote keeps "cache_creation_input_tokens" and
// "ephemeral_*_input_tokens" from matching the bare "input_tokens" arm.
var usageTokRe = regexp.MustCompile(`"(input_tokens|cache_read_input_tokens|cache_creation_input_tokens|output_tokens)":([0-9]+)`)

// sessionPromptTokens returns the estimated prompt size (tokens) of a
// Claude Code session: the last real usage record in the session
// transcript — the same measurement scripts/context-guard-hook.sh takes
// before every tool call. Synthetic API-error records are skipped: they
// carry zeroed usage, and the record that killed a round ("Prompt is too
// long", 400) is written to the transcript as its LAST usage line —
// measuring it would report 0 and blind the resume guard on exactly the
// session it exists to catch (job xolotl-dsv41-serve-1, 2026-12-22).
// 0 when the file cannot be read or holds no real usage yet. Only a
// bounded tail is scanned: the newest usage always sits within one
// tool-result line of the file end.
func sessionPromptTokens(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	const tailBytes = 8 << 20 // the guard hook's 8 MiB tail
	if st, err := f.Stat(); err == nil && st.Size() > tailBytes {
		if _, err := f.Seek(-tailBytes, io.SeekEnd); err != nil {
			return 0
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return 0
	}
	var last string
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(line, `"usage":{`) {
			continue
		}
		// Synthetic API-error records carry zeroed usage and would mask
		// the last real measurement if they sit at the transcript's end.
		if strings.Contains(line, `"isApiErrorMessage":true`) || strings.Contains(line, `"model":"<synthetic>"`) {
			continue
		}
		last = line
	}
	if last == "" {
		return 0
	}
	seen := map[string]bool{}
	total := 0
	for _, m := range usageTokRe.FindAllStringSubmatch(last, -1) {
		if seen[m[1]] {
			continue // first occurrence per key wins, as in the guard hook
		}
		seen[m[1]] = true
		n, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		total += n
	}
	return total
}

// stripEnv returns env without any entries for key, so appending a fresh
// value below can never leave a duplicate behind.
func stripEnv(env []string, key string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return out
}

// Summary is the tail of the output, trimmed for the history and dashboard.
func Summary(out string) string {
	out = strings.TrimSpace(out)
	if len(out) > 600 {
		out = "…" + out[len(out)-600:]
	}
	return out
}

// saveSlot saves the work slot's KV cache to disk via the llama.cpp
// /slots/<id>?action=save API. No-op when EngineURL is empty (Ollama/vLLM).
func (r *Runner) saveSlot(jobID string) error {
	if r.EngineURL == "" {
		return nil
	}
	body, _ := json.Marshal(map[string]string{"filename": jobID + ".bin"})
	resp, err := http.Post(r.EngineURL+"/slots/"+fmt.Sprint(r.WorkSlotID)+"?action=save",
		"application/json", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode > 299 {
		return fmt.Errorf("save slot %d: HTTP %d", r.WorkSlotID, resp.StatusCode)
	}
	return nil
}

// restoreSlot restores the work slot's KV cache from disk. No-op when
// EngineURL is empty (Ollama/vLLM).
func (r *Runner) restoreSlot(jobID string) error {
	if r.EngineURL == "" {
		return nil
	}
	body, _ := json.Marshal(map[string]string{"filename": jobID + ".bin"})
	resp, err := http.Post(r.EngineURL+"/slots/"+fmt.Sprint(r.WorkSlotID)+"?action=restore",
		"application/json", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode > 299 {
		return fmt.Errorf("restore slot %d: HTTP %d", r.WorkSlotID, resp.StatusCode)
	}
	return nil
}

// Run claims job id, runs it on driver and records the outcome in the store
// and in jobs.jsonl. A nil error means the agent command exited 0.
// Photo-tagged jobs skip the model round entirely and run through the code
// executor instead (runPhoto).
func (r *Runner) Run(ctx context.Context, id, round, driver, note string) (Job, error) {
	if driver == "" {
		driver = "local"
	}
	// A round only saves its fixnow context if ITS OWN restart signal was a
	// !fixnow (fixnow.go); reset the captured signal so a reused Runner can
	// never carry one from a previous round into this round's save decision.
	r.setRestartSig("")
	// A stop signal left over from a previous round (one that landed after
	// that round's watcher was gone) must not park this round's job: clear
	// it before the claim. A stop pressed during this round lands after the
	// command has started, and the watcher picks it up from there.
	if r.StopSignalFile != "" {
		_ = os.Remove(r.StopSignalFile)
	}
	// ClaimHeld takes the durable round lock as well as the claim: the flock
	// on <job>/round.lock is held until this round returns, so no second
	// runner can start the same job even if something puts the job back to
	// ready underneath us (2026-12-13: three cloud workers ran one job at
	// once). It fails fast rather than blocking — a worker that loses the
	// race picks another job instead of waiting out the round.
	j, rl, err := r.Store.ClaimHeld(id, round, driver, r.Worker)
	if err != nil {
		return j, err
	}
	defer rl.Release()
	// Record the routing decision on the claim itself, so the photo path
	// (which returns below, before the Running transition) carries it too.
	// ClaimHeld replaced j.State wholesale, so this has to happen here.
	if r.DriverSpec != "" || r.DriverReason != "" {
		j.State.DriverSpec = r.DriverSpec
		j.State.DriverReason = r.DriverReason
		_ = r.Store.SetStatus(id, j.State)
	}
	// A self-requeue marker belongs to the round that wrote it; one left by
	// an earlier round must not keep this round's job queued.
	r.Store.takeSelfRequeue(id)
	// Build-slot lease (card lw-4): a local round takes one of the engine's
	// build slots before it starts, and gives it back when the round ends —
	// done, failed, killed, or owner death (the next dispatch reclaims a
	// lease whose owner is gone). A denial means the engine is full: put the
	// claim back and let the dispatcher poll again. The deferred rl.Release()
	// above drops the round lock on this error path too.
	releaseSlot, err := r.TakeSlot(ctx, id, driver)
	if err != nil {
		_ = r.Store.Release(id)
		return j, err
	}
	defer releaseSlot()
	pickup := r.Pickup
	if pickup == nil {
		pickup = defaultDiscordPickup
	}
	pickup(j)
	// A photo-tagged job needs no model round at all (not the brain, not the
	// iGPU helper): the executor is self-sufficient code. The driver argument
	// is irrelevant to it — the swap window that pulled the job guarantees
	// the 4090 is free, and the executor stands up the art service itself.
	if j.HasTag(photo.Tag) {
		return r.runPhoto(ctx, j)
	}
	j.Model = ModelFor(driver)
	j.State.Model = j.Model
	j.Status = Running
	j.Lane = r.Lane
	j.StartedAt = time.Now().UTC().Format(time.RFC3339)
	r.Store.SetStatus(id, j.State)

	// Sample GPU power for the whole run (nil disables it).
	var stopPower func() float64
	if r.Power != nil {
		stopPower = r.Power(r.Store.JobDir(id))
	}

	// Restore the work slot's KV cache (no-op when EngineURL is empty).
	if err := r.restoreSlot(id); err != nil {
		return j, fmt.Errorf("restore slot: %w", err)
	}

	// Per-job worktree (shared mainline J5): the round runs in its own tree
	// under the shared store, never in the inherited checkout. Same job id =
	// same tree across resume/continue rounds; released when the job finishes
	// done or failed (finish). A tree failure is fatal when trees are enabled:
	// silently running in the shared checkout would lose the isolation guarantee.
	// Zero-value runners (TreeSlug empty) retain the legacy inherited-cwd fallback.
	treeDir := ""
	if dir, err := r.treeGet(id, j.Branch); err != nil {
		if r.treesEnabled() {
			treeErr := fmt.Errorf("worktree: %w", err)
			j.Status, j.Error = Failed, treeErr.Error()
			j.FinishedAt = time.Now().UTC().Format(time.RFC3339)
			j.Summary = treeErr.Error()
			if settleErr := r.Store.SetStatus(id, j.State); settleErr != nil {
				return j, settleErr
			}
			r.publishAgentEvent(j, agentEventState(j.Status), "")
			if r.OnEnd != nil {
				r.OnEnd(j, "")
			}
			if r.History != nil {
				rec := r.History.Start(queue.Message{ID: id, Type: queue.KindAgent, Source: "agent-run"}, j.Model, j.RanWith == "local", queue.BackgroundQueue)
				rec.Kind, rec.Title, rec.Driver = queue.KindAgent, j.Title, j.RanWith
				rec.StartedAt = j.StartedAt
				r.History.Fail(rec, treeErr)
			}
			return j, treeErr
		}
		log.Printf("agentjob: %s: worktree: %v (round runs in the inherited cwd)", id, err)
	} else {
		treeDir = dir
	}

	// agent.<job>.started (plg-8): the round is claimed, its slot and tree
	// are in hand, and the agent command is about to run.
	r.publishAgentEvent(j, "started", treeDir)

	var rec *queue.JobRecord
	if r.History != nil {
		rec = r.History.Start(queue.Message{ID: id, Type: queue.KindAgent, Source: "agent-run"}, j.Model, driver == "local", queue.BackgroundQueue)
		rec.Kind, rec.Title, rec.Driver = queue.KindAgent, j.Title, driver
		rec.Owner = j.Owner // mu-3: the round's owner rides into jobs.jsonl
	}

	prompt := r.Prompt(j, driver, note)
	if treeDir != "" {
		prompt = withRoundNote(withTreeNote(prompt, treeDir, id), r.stackTree(j, treeDir))
	}
	effort := queue.CanonicalEffort(j.ReasoningEffort, "coding")
	cmdf := r.Command
	if cmdf == nil {
		cmdf = defaultCommand
	}
	cmd := cmdf(driver, prompt, effort)
	if treeDir != "" {
		cmd.Dir = treeDir
	}
	// A woken round re-attaches the session that yielded (EVB-18,
	// docs/benchmarks/resume-vs-continuation.md): the measured win is
	// 71-76% fewer fresh input tokens per round at equal correctness.
	// Only Claude Code drivers re-attach (superagent takes a plain goal);
	// a missing session id, session file, or a session that no longer fits
	// the driver's context window falls back to the fresh round, which is
	// what every round did before this.
	if driver != "superagent" {
		if sid := r.resumeSessionID(id, treeDir, driver); sid != "" {
			cmd.Args = append(cmd.Args[:1], append([]string{"--resume", sid}, cmd.Args[1:]...)...)
		}
	}
	// Tag the session so the owner-message hook (scripts/owner-message-hook.sh)
	// knows this is the job's own session and may drain the message inbox;
	// any other claude session in this repo leaves the inbox alone. cmdf may
	// have set its own env (the igpu driver points ENGINE_URL/LOCAL_MODEL at
	// the helper); start from that, falling back to the process env, so the
	// tag never clobbers the driver's env.
	base := cmd.Env
	if base == nil {
		base = os.Environ()
	}
	// Plus the round's reply queue (plan §3.5): results for this job's
	// correlation ids land on flow.<id>, and `jarvis-mq results flow.<id>`
	// is how a woken round reads them in full.
	base = stripEnv(base, "JARVIS_JOB_ID")
	base = stripEnv(base, "JARVIS_REPLY_QUEUE")
	// JARVIS_USER (mu-5, docs/multi-user.md §3): the job's owner, so the
	// round's Discord notices (jarvis-discord) route to that user's bot.
	base = stripEnv(base, "JARVIS_USER")
	cmd.Env = append(base, "JARVIS_JOB_ID="+id, "JARVIS_REPLY_QUEUE="+queue.FlowQueueName(id),
		"JARVIS_USER="+users.Resolve(j.Owner))
	if treeDir != "" {
		cmd.Env = append(cmd.Env, "JARVIS_WORKTREE="+treeDir)
	}
	// Own process group + death signal (run_linux.go / run_darwin.go): a
	// cancelled or aborted round takes its whole process tree with it
	// instead of orphaning the driver's grandchildren.
	attr := &syscall.SysProcAttr{}
	setChildSysProcAttr(attr)
	cmd.SysProcAttr = attr
	var buf bytes.Buffer
	var w io.Writer = &buf
	if r.Tee != nil {
		w = io.MultiWriter(&buf, r.Tee)
	}
	// Stream the same bytes into transcript.txt so a running job has a log.
	if tf, err := os.OpenFile(filepath.Join(r.Store.JobDir(id), "transcript.txt"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644); err == nil {
		defer tf.Close()
		w = io.MultiWriter(w, tf)
	}
	// Transcript sidecar (runner-transcript-ref): the raw event stream also
	// goes to <transcript-dir>/<job>-<round>.jsonl; at the round end it is
	// zstd-compressed and the .zst path is handed to SetTranscriptRef
	// (jobs.transcript_ref). The sidecar's Write never errors, so a dead
	// transcript directory can never break this chain or fail the round.
	sidecar := jobrunner.StartSidecar(id, round, sidecarLogf)
	w = io.MultiWriter(w, sidecar)
	// Live stream: publish each output line to the job's Redis stream so
	// the dashboard can show the worker's thoughts and progress as they
	// happen. The transcript file above stays the durable copy; a missing
	// or dead Redis never affects the job itself.
	if addr := StreamAddr(); addr != "off" && addr != "none" {
		if pub := NewStreamPublisher(addr, id); pub != nil {
			defer pub.Close()
			w = io.MultiWriter(w, pub)
		}
	}
	cmd.Stdout, cmd.Stderr = w, w

	// Start the command; if a signal file is set, poll it in a goroutine.
	if err := cmd.Start(); err != nil {
		return j, err
	}
	if r.SignalFile != "" || r.RestartSignalFile != "" || r.StopSignalFile != "" {
		go r.signalWatcher(j.ID, cmd)
	}
	// Context cancellation kills the round's whole process group too
	// (run_linux.go) — the watcher is stopped the moment Wait returns
	// below, so a finished round is never signalled.
	stopCtxWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			killChild(cmd)
		case <-stopCtxWatch:
		}
	}()
	// Time budget (Spec.MaxMinutes): kill a round that outlives it. The
	// error queue relies on this to move a stuck fixer up its ladder.
	// killChild takes the whole group, so a budget-killed round cannot
	// leave its driver's tool subprocesses running.
	var overBudget atomic.Bool
	if j.MaxMinutes > 0 {
		t := time.AfterFunc(time.Duration(j.MaxMinutes)*time.Minute, func() {
			overBudget.Store(true)
			killChild(cmd)
		})
		defer t.Stop()
	}
	runErr := cmd.Wait()
	close(stopCtxWatch)
	if ctx.Err() != nil && runErr == nil {
		runErr = ctx.Err()
	}
	if overBudget.Load() {
		runErr = fmt.Errorf("%s: %d min", ErrTimeBudget, j.MaxMinutes)
	}
	out := buf.String()
	// Round end: compress the sidecar and record its path. Best-effort by
	// contract — Finish returns "" when anything failed (logged inside),
	// and jobs.transcript_ref simply stays NULL for this round.
	if ref := sidecar.Finish(); ref != "" && r.SetTranscriptRef != nil {
		r.SetTranscriptRef(id, ref)
	}
	// A !fixnow preemption cut this round off: save what it was working on
	// (fixnow.go) so the job's re-run picks up where it stopped instead of
	// starting cold. A plain !restart is a deliberate fresh start and saves
	// nothing. Best-effort — a dead Redis only means the re-run starts cold.
	if sig := r.restartSig(); sig == FixNowSignal {
		tail := boundTranscript(out)
		// Durable copy of the cut-off round, kept separate from transcript.txt
		// (which the re-run truncates at the start of its own round) so the
		// resume block can point the model at the interrupted work. Best-effort:
		// a failed write only means the model has the inline tail, not more.
		if err := os.WriteFile(filepath.Join(r.Store.JobDir(id), FixNowPreemptedFile), []byte(tail), 0o644); err != nil {
			log.Printf("agentjob: write preempted transcript for %s: %v", id, err)
		}
		fc := &FixNowContext{
			JobID:      id,
			Title:      j.Title,
			Driver:     driver,
			Model:      j.Model,
			Round:      j.State.Round,
			SavedAt:    time.Now().UTC().Format(time.RFC3339),
			Transcript: tail,
		}
		if err := SaveFixNowContext(fc); err != nil {
			// The round was killed (runErr is set), so a save failure here is a
			// real Redis error worth seeing — it means the re-run starts cold.
			log.Printf("agentjob: save fixnow context for %s: %v", id, err)
		}
	}
	var wh float64
	if stopPower != nil {
		wh = stopPower()
	}
	return r.finish(j, rec, out, runErr, wh, treeDir)
}

// defaultPhotoCommand is the code executor for a photo job.
func defaultPhotoCommand(jobID string) *exec.Cmd {
	cmd := exec.Command("jarvis-photo", "make", "--job", jobID)
	cmd.Env = os.Environ()
	return cmd
}

// runPhoto runs a photo-tagged job through the code executor: no prompt
// building, no engine slot, no model. The executor's output is the
// transcript (and the Redis stream); its exit code and the delivery marker
// decide the outcome exactly like a model round's (finish() below applies
// the photo marker check — a done run without <id>.sent is a failure).
func (r *Runner) runPhoto(ctx context.Context, j Job) (Job, error) {
	id := j.ID
	j.Model = "jarvis-photo"
	j.State.Model = j.Model
	j.State.RanWith = "photo"
	j.Status = Running
	j.StartedAt = time.Now().UTC().Format(time.RFC3339)
	r.Store.SetStatus(id, j.State)

	// agent.<job>.started (plg-8): the executor runs as code, but the round
	// is a round — subscribers see the same started/terminal pair.
	r.publishAgentEvent(j, "started", "")

	// Sample GPU power for the whole run (nil disables it).
	var stopPower func() float64
	if r.Power != nil {
		stopPower = r.Power(r.Store.JobDir(id))
	}

	var rec *queue.JobRecord
	if r.History != nil {
		rec = r.History.Start(queue.Message{ID: id, Type: queue.KindAgent, Source: "agent-run"}, j.Model, false, queue.BackgroundQueue)
		rec.Kind, rec.Title, rec.Driver = queue.KindAgent, j.Title, "photo"
		rec.Owner = j.Owner // mu-3: the round's owner rides into jobs.jsonl
	}

	cmdf := r.PhotoCommand
	if cmdf == nil {
		cmdf = defaultPhotoCommand
	}
	cmd := cmdf(id)
	// Tag the session so any tooling watching the round knows which job is
	// running (mirrors Run's JARVIS_JOB_ID tag).
	base := cmd.Env
	if base == nil {
		base = os.Environ()
	}
	cmd.Env = append(stripEnv(stripEnv(base, "JARVIS_JOB_ID"), "JARVIS_USER"),
		"JARVIS_JOB_ID="+id, "JARVIS_USER="+users.Resolve(j.Owner))
	// Own process group + death signal, same as a model round: the Stop
	// button's kill (signalWatcher -> killChild) takes the executor's
	// whole tree, not just its pid.
	attr := &syscall.SysProcAttr{}
	setChildSysProcAttr(attr)
	cmd.SysProcAttr = attr
	var buf bytes.Buffer
	var w io.Writer = &buf
	if r.Tee != nil {
		w = io.MultiWriter(&buf, r.Tee)
	}
	// Stream the same bytes into transcript.txt so a running job has a log.
	if tf, err := os.OpenFile(filepath.Join(r.Store.JobDir(id), "transcript.txt"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644); err == nil {
		defer tf.Close()
		w = io.MultiWriter(w, tf)
	}
	// Transcript sidecar (runner-transcript-ref), same as Run: the photo
	// executor's raw output lands in <job>-<round>.jsonl too, compressed at
	// the round end. Never fails the round.
	sidecar := jobrunner.StartSidecar(id, j.State.Round, sidecarLogf)
	w = io.MultiWriter(w, sidecar)
	// Live stream: publish each output line to the job's Redis stream so
	// the dashboard can show the executor's progress as it happens.
	if addr := StreamAddr(); addr != "off" && addr != "none" {
		if pub := NewStreamPublisher(addr, id); pub != nil {
			defer pub.Close()
			w = io.MultiWriter(w, pub)
		}
	}
	cmd.Stdout, cmd.Stderr = w, w

	if err := cmd.Start(); err != nil {
		return j, err
	}
	// Stop/restart signals work on photo runs too: the owner can kill a
	// slow generation from the dashboard, and !restart re-runs it. (The
	// pause signal has no slot semantics here, but the watcher treats a
	// photo run like any other.)
	if r.SignalFile != "" || r.RestartSignalFile != "" || r.StopSignalFile != "" {
		go r.signalWatcher(id, cmd)
	}
	runErr := cmd.Wait()
	if ctx.Err() != nil && runErr == nil {
		runErr = ctx.Err()
	}
	// Round end: compress the sidecar and record its path (best-effort —
	// a failed transcript only leaves jobs.transcript_ref NULL).
	if ref := sidecar.Finish(); ref != "" && r.SetTranscriptRef != nil {
		r.SetTranscriptRef(id, ref)
	}
	var wh float64
	if stopPower != nil {
		wh = stopPower()
	}
	return r.finish(j, rec, buf.String(), runErr, wh, "")
}

// signalWatcher polls SignalFile, RestartSignalFile and StopSignalFile
// every second. A restart signal (a "!restart" DM) kills the running command
// and re-queues the job for a fresh run. A stop signal (the dashboard's Stop
// button or `jarvis-jobs stop`) kills the command and parks the job, so the
// agent-run loop skips to the next work. A pause signal (an incoming user
// message) checks whether the engine's chat slot is free. If free, it writes
// ReplySignalFile and lets the round finish (agent-run sends a light reply
// after completion). If the slot is busy, it kills the running command and
// pauses the job.
func (r *Runner) signalWatcher(id string, cmd *exec.Cmd) {
	for {
		if r.RestartSignalFile != "" {
			if _, err := os.Stat(r.RestartSignalFile); err == nil {
				// Capture what triggered the restart ("!fixnow", "!restart",
				// "!photonow") before consuming the file, so the killed round
				// can save its context for the re-run when a !fixnow cut it
				// off (Run() reads r.restartSig() after Wait). A plain restart
				// carries no context.
				r.setRestartSig(readRestartSignal(r.RestartSignalFile))
				// Kill first, then re-queue: if the command already exited,
				// Restart() is a no-op on a non-running job, so a late
				// signal can never re-run a finished job. killChild takes
				// the whole process group (run_linux.go) so the round's
				// subprocesses die with it.
				killChild(cmd)
				_ = r.Store.Restart(id)
				_ = os.Remove(r.RestartSignalFile) // consume; don't kill the next round
				return
			}
		}
		if r.StopSignalFile != "" {
			if _, err := os.Stat(r.StopSignalFile); err == nil {
				// Owner stopped the work: park before kill, like pause —
				// finish() reads the status after Wait returns, so a job
				// that is already Parked keeps it instead of showing up
				// as failed. The file is consumed so a stale stop never
				// hits the next round.
				if err := r.Store.Stop(id); err == nil {
					killChild(cmd)
				}
				_ = os.Remove(r.StopSignalFile)
				return
			}
		}
		if _, err := os.Stat(r.SignalFile); err == nil {
			// Signal file exists: user wants to talk.
			slotBusy := true
			if r.EngineSlotCheck != nil {
				slotBusy = r.EngineSlotCheck()
			}
			if !slotBusy && r.ReplySignalFile != "" {
				// Slot is free: defer reply until the round completes.
				// Write the reply-signal so agent-run knows to answer.
				_ = os.WriteFile(r.ReplySignalFile, nil, 0o644)
				return
			}
			// Slot busy (or no reply path configured): save cache, pause,
			// then kill. The pause must land in the store before the kill:
			// finish() reads the status after Wait returns, and a job that
			// is already Failed would refuse the Pause and show up as
			// failed instead of paused.
			_ = r.saveSlot(id) // best-effort; don't fail if engine is down
			if err := r.Store.Pause(id); err == nil {
				killChild(cmd)
			}
			return
		}
		time.Sleep(time.Second)
	}
}

// eventTimeout bounds one lifecycle publish. A confirmed publish waits for
// the broker's ack; a broker that never answers must not hold a round up
// (plg-8: 5 s).
const eventTimeout = 5 * time.Second

// agentEventState maps the status a round settles on to the state segment
// of the agent.<job>.<state> event. "" means no event: a round that ends
// paused, parked or back in the queue settled nothing.
func agentEventState(status string) string {
	switch status {
	case Done:
		return "done"
	case Failed:
		return "failed"
	case Waiting:
		// The round yielded: it parks on its own corrs and resumes later.
		return "yielded"
	}
	return ""
}

// ConnEvents adapts a broker connection to Runner.Events — the confirmed
// publish (persistent, awaits the broker's ack) of one event. nil stays
// nil, so an unwired runner publishes nothing.
func ConnEvents(conn *queue.Conn) func(context.Context, queue.Event) error {
	if conn == nil {
		return nil
	}
	return conn.PublishEventConfirmed
}

// agentEventData is the event payload: the real job id plus where the
// round ran. Empty fields are left out.
func agentEventData(j Job, treeDir string) map[string]any {
	m := map[string]any{"job_id": j.ID}
	for k, v := range map[string]string{
		"driver":   j.RanWith,
		"model":    j.Model,
		"epic":     j.Epic,
		"branch":   j.Branch,
		"worktree": treeDir,
	} {
		if v != "" {
			m[k] = v
		}
	}
	return m
}

// publishAgentEvent publishes one agent.<job>.<state> event for job j.
// The routing key's job segment is the id with "." replaced by "_" — a
// topic segment cannot carry a dot — while JobID and the payload keep the
// real id. A publish error logs exactly one line and stops there: an event
// is never worth failing a round over.
func (r *Runner) publishAgentEvent(j Job, state, treeDir string) {
	if r.Events == nil || state == "" {
		return
	}
	e := queue.AgentEvent(j.ID, state, agentEventData(j, treeDir))
	e.Subject = strings.ReplaceAll(j.ID, ".", "_")
	ctx, cancel := context.WithTimeout(context.Background(), eventTimeout)
	defer cancel()
	if err := r.Events(ctx, e); err != nil {
		log.Printf("agentjob: %s: publish %s: %v", j.ID, e.RoutingKey(), err)
	}
}

// Finish records the result of a round that ran outside Run (for example one
// resumed after a reboot), and of a mid-round `jarvis-jobs finish <id> <code>`
// — the CLI passes no output. exitCode 0 is done. No sampler ran in this
// process, so the energy comes from whatever the previous sampler persisted
// (power.json) before the reboot — at most one sampling interval is lost.
func (r *Runner) Finish(id string, exitCode int, output string) (Job, error) {
	j, err := r.Store.Get(id)
	if err != nil && r.Store.mirrorsFiles() && classify(err) {
		// The database is down but the mirror has the job: finish the
		// round from it, and let settle retry and spool the result.
		j, err = r.Store.getFiles(id)
	}
	if err != nil {
		return j, err
	}
	var runErr error
	if exitCode != 0 {
		runErr = fmt.Errorf("agent exited with status %d", exitCode)
	}
	if output == "" {
		// A mid-round finish: the round is still streaming to transcript.txt
		// (Run tees the agent's output there live), so read it back. Without
		// this the job settles with an empty summary and the error queue
		// files a report whose Error is the bare "agent exited with status 1"
		// and whose log tail is empty — 2026-12-15 a blocked round's honest
		// finish 1 (jmc-8, waiting on eight unmerged PRs) filed a fix job the
		// fixer had to reconstruct entirely from the state files. With the
		// transcript the settled job keeps the round's last words: summary,
		// PR lookup, and the errq report's log tail.
		if b, rerr := os.ReadFile(filepath.Join(r.Store.JobDir(id), "transcript.txt")); rerr == nil {
			output = string(b)
		}
	}
	wh, _ := power.LoadPersisted(r.Store.JobDir(id))
	return r.finish(j, nil, output, runErr, wh, r.treePath(id))
}

func (r *Runner) finish(j Job, rec *queue.JobRecord, out string, runErr error, wh float64, treeDir string) (Job, error) {
	id := j.ID
	r.Store.WriteFile(id, "transcript.txt", []byte(out))
	// With stream-json the tail of out is a result event; keep summaries
	// human-readable by showing the agent's final answer instead.
	r.Store.WriteFile(id, "output.txt", []byte(Summary(streamResultText(out))+"\n"))

	// Job notes (pgq-28): the round's job-notes.md — or, when it wrote
	// none, its final result text capped at 200 lines — stored under the
	// job. Read from the round's working directory (the per-job worktree
	// when trees are on, the inherited cwd otherwise), before the tree is
	// released at the end of this function. A long note is truncated, a
	// missing one falls back; neither fails the round — a store failure is
	// logged and the round settles normally.
	notesDir := treeDir
	if notesDir == "" {
		notesDir, _ = os.Getwd()
	}
	if err := jobrunner.SaveRoundNotes(r.Store, id, notesDir, streamResultText(out), log.Printf); err != nil {
		log.Printf("agentjob: %s: job notes: %v", id, err)
	}

	// Local job cost: sampled energy at the configured $/kWh rate.
	if kwh := power.Kwh(wh); kwh > 0 {
		j.Kwh, j.PowerCost = kwh, power.Cost(wh, power.Rate())
	}

	pr := ""
	if m := prRe.FindAllString(out, -1); len(m) > 0 {
		pr = m[len(m)-1]
	} else if j.Branch != "" {
		lookup := r.PRLookup
		if lookup == nil {
			lookup = defaultPRLookup
		}
		pr = lookup(j.Branch)
	}
	// If signalWatcher already paused or restarted the job, don't
	// overwrite its status with the kill's error.
	cur, _ := r.Store.Get(id)
	yielded := cur.Status == Waiting
	// A round that yielded leaves its session id in continuation.json so a
	// resume can re-attach it (plan tasks 16/18 — the EVB-18 experiment
	// measures whether a re-attached session is worth it).
	if yielded {
		if sid := streamSessionID(out); sid != "" {
			r.recordSessionID(id, sid)
		}
	}
	now := time.Now().UTC()
	if !yielded {
		j.FinishedAt = now.Format(time.RFC3339)
		if st, err := time.Parse(time.RFC3339, j.StartedAt); err == nil {
			j.Duration = now.Sub(st).Round(time.Second).String()
		}
	}
	j.PRURL, j.Summary, j.PID = pr, Summary(streamResultText(out)), 0
	restarted := false
	selfRequeued := r.Store.takeSelfRequeue(id)
	switch {
	case cur.Status == Paused:
		j.Status = Paused
	case cur.Status == Parked:
		// Stop: the watcher already took the job out of the queue.
		j.Status = Parked
	case cur.Status == Ready && r.restartSig() != "":
		// !restart: THIS round's watcher saw the restart signal and put the
		// job back in the queue.
		j.Status = Ready
		restarted = true
	case cur.Status == Ready && selfRequeued:
		// The round requeued its own job (a hand-off to another driver,
		// MarkSelfRequeue): it ends on purpose and the job stays ready.
		j.Status = Ready
	case cur.Status == Ready && yieldedSince(cur.WaitingSince, j.StartedAt):
		// This round yielded (Store.Yield) and its results came in before
		// the runner got here: Wake already put it back in the queue to
		// resume with them. Leave it ready.
		j.Status = Ready
	// A job that reads ready here without this round's restart signal was
	// reset by someone else mid-round (a recovery sweep, a stray requeue).
	// It is NOT a restart: fall through and settle the round's real
	// outcome. Reading it as one left the job queued and ran it again — on
	// 2026-12-13 worker 1 re-ran fix-deploy-74643f6-4711440-1 the moment
	// its 18-minute opus round ended.
	case yielded:
		// The round yielded (Store.Yield): it ended on purpose and the job
		// stays waiting for its results — not done, not failed, and it has
		// no FinishedAt (it is not finished).
		j.Status = Waiting
	case cur.Status == Failed && runErr == nil:
		// The round's own `jarvis-jobs finish <id> 1` already settled this
		// job failed — an honest verdict from inside the round (a blocked
		// job, a dead end) — and the agent process then exited 0. Without
		// this case the settle below reads "no runErr" as success and
		// flips the verdict to Done whenever the error queue did not park
		// the job on a fix (queue disabled, a billing failure, an
		// error-fix-tagged source). Keep the failed verdict and its error.
		j.Status, j.Error = Failed, cur.Error
	case runErr != nil:
		j.Status, j.Error = Failed, runErr.Error()
	default:
		j.Status, j.Error = Done, ""
	}
	// Photo jobs: the code executor (jarvis-photo) exits 0 only when the
	// image was generated AND delivered — and the marker is what makes that
	// guarantee checkable after the fact. So a photo run that ends done
	// without the delivery marker is a failure, not a done job: the image
	// was never sent, and the job must stay re-queueable instead of being
	// silently lost.
	photoFailed := false
	if j.Status == Done && j.HasTag(photo.Tag) {
		if _, err := os.Stat(photo.SentPath(r.Store.Dir(), id)); err != nil {
			j.Status, j.Error = Failed, "photo round ended but no delivery marker ("+
				filepath.Base(photo.SentPath(r.Store.Dir(), id))+"): the image was not sent — re-queue to retry"
			photoFailed = true
		}
	}
	// The finish gate: a round that ended done must pass the runnable
	// part of its acceptance check (acceptance.go). A failure requeues the
	// job with the report, or fails it after MaxGateFails.
	var gateErr, gateRequeued error
	if j.Status == Done && len(j.Acceptance) > 0 {
		g := RunAcceptance(context.Background(), treeDir, j.Acceptance, r.CheckRunner)
		r.Store.WriteFile(id, AcceptanceFile, []byte(g.Report))
		switch {
		case g.Passed:
			j.GateFails = 0
		case j.GateFails+1 >= MaxGateFails:
			j.GateFails++
			j.Status = Failed
			j.Error = fmt.Sprintf("acceptance check failed %d times (last: %s); see %s", j.GateFails, g.Failed, AcceptanceFile)
			gateErr = errors.New(j.Error)
		default:
			j.GateFails++
			j.Status, j.Error, j.FinishedAt = Ready, "", ""
			j.Summary = fmt.Sprintf("acceptance check failed (%s); requeued (%d of %d) — ", g.Failed, j.GateFails, MaxGateFails) + j.Summary
			gateRequeued = fmt.Errorf("acceptance check failed (%s); requeued", g.Failed)
		}
	}
	if err := r.settle(id, j.State); err != nil {
		return j, err
	}
	// agent.<job>.<done|failed|yielded> (plg-8), next to the error-queue
	// hook below: the status the round settled on, published before OnEnd
	// can park the job again.
	r.publishAgentEvent(j, agentEventState(j.Status), treeDir)
	// Terminal statuses publish and release the per-job worktree (J5). Notes
	// are copied back first; repository changes are committed/pushed and an
	// open PR is ensured before the tree goes. Waiting/Paused/Parked/Ready
	// keep the tree for a later round.
	var publishErr error
	if j.Status == Done || j.Status == Failed {
		var published string
		published, publishErr = r.releaseTree(id, treeDir, j.Branch)
		if publishErr != nil {
			wasDone := j.Status == Done
			j.Status = Failed
			if wasDone {
				j.Error = fmt.Sprintf("automatic worktree publication failed: %v", publishErr)
			} else if j.Error != "" {
				j.Error = fmt.Sprintf("%s; automatic worktree publication failed: %v", j.Error, publishErr)
			} else {
				j.Error = fmt.Sprintf("automatic worktree publication failed: %v", publishErr)
			}
			if err := r.Store.SetStatus(id, j.State); err != nil {
				log.Printf("agentjob: %s: store publication failure: %v", id, err)
			}
		} else if published != "" {
			pr = published
			j.PRURL = published
			if err := r.Store.SetStatus(id, j.State); err != nil {
				log.Printf("agentjob: %s: store PR URL: %v", id, err)
			}
		}
		if r.OnEnd != nil {
			r.OnEnd(j, out)
		}
	}
	if r.History != nil {
		if rec == nil {
			rec = r.History.Start(queue.Message{ID: id, Type: queue.KindAgent, Source: "agent-run"}, j.Model, j.RanWith == "local", queue.BackgroundQueue)
			rec.Kind, rec.Title, rec.Driver = queue.KindAgent, j.Title, j.RanWith
			rec.StartedAt = j.StartedAt
		}
		rec.PRURL, rec.Summary = pr, j.Summary
		rec.Kwh, rec.PowerCost = j.Kwh, j.PowerCost
		if runErr != nil || photoFailed || gateErr != nil || gateRequeued != nil || publishErr != nil || j.Status == Failed {
			failErr := runErr
			switch {
			case photoFailed:
				failErr = errors.New(j.Error)
			case gateErr != nil:
				failErr = gateErr
			case gateRequeued != nil:
				failErr = gateRequeued
			case restarted:
				failErr = errors.New("restarted by owner")
			case cur.Status == Parked:
				failErr = errors.New("stopped by owner")
			case publishErr != nil:
				failErr = publishErr
			case j.Status == Failed:
				// The round's own finish settled the job failed and the
				// process exited 0 — record the verdict, not a nil error.
				failErr = errors.New(j.Error)
			}
			r.History.Fail(rec, failErr)
		} else {
			r.History.Complete(rec)
		}
	}
	// A photo run that ended without its delivery marker is a failure even
	// though the executor exited 0: the marker IS the proof the image was
	// sent, and callers decide the round's outcome from the returned error
	// (the agent-run loop would otherwise notify a done that never happened).
	if photoFailed {
		return j, errors.New(j.Error)
	}
	if gateErr != nil {
		return j, gateErr
	}
	if publishErr != nil {
		return j, publishErr
	}
	return j, runErr
}
