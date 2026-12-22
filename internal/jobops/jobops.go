// Package jobops holds every job operation and the rules for who may run it
// (card jmc-1, docs/work-board/jobs-mcp-plan.md). The jarvis-jobs CLI, the
// dashboard and the MCP server (internal/mcpserver, card jmc-5) all go
// through Ops, so the rules cannot drift between front doors: one place
// decides that an agent may requeue its own job but never Nathan's, and
// that no agent puts a job on a driver that costs money.
//
// A Caller says who is asking — an identity ("nathan-mac", "local",
// "sonnet") and a Role. The table lives in rules.go; every attempted write
// is recorded through Ops.Audit (card jmc-3 writes the JSON lines).
//
// Ops sits on the agentjob.Store methods, so when the jobs DB (pgq-*) swaps
// the store for Postgres this layer does not change.
package jobops

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// Role is what a caller is allowed to do.
type Role string

const (
	// RoleOwner: Nathan, and Claude Code acting for him on his machine.
	RoleOwner Role = "owner"
	// RoleAgent: a bot on the box (local, sonnet, opus, superagent). It
	// reads everything, adds jobs, messages any job, and changes only the
	// jobs it created.
	RoleAgent Role = "agent"
	// RoleReader: read tools only (the MCP read surface, card jmc-5).
	RoleReader Role = "reader"
)

// Op names, as they appear in check and in the audit log.
const (
	OpQueue   = "queue"
	OpShow    = "show"
	OpAdd     = "add"
	OpMessage = "message"
	OpRequeue = "requeue"
	OpSkip    = "skip"
	OpHold    = "hold"
	OpRelease = "release"
	OpStop    = "stop"

	// OpMCPAddToken / OpMCPRevokeToken are not job operations — they are
	// about the token store itself, not a queued job — but they go through
	// the same audit log so the whole MCP surface (reads, writes, and the
	// tokens that authorise them) is one trail to read back. The dashboard's
	// "MCP tokens" page (POST/GET/DELETE /api/mcp-tokens) writes them.
	OpMCPAddToken    = "mcp_token_add"
	OpMCPRevokeToken = "mcp_token_revoke"
)

// Caller is who is asking. ID is the identity the token or the CLI carried
// ("nathan-mac", "local", "sonnet", ...); JobID is the caller's own running
// job when it has one (JARVIS_JOB_ID) — a round handing its own job to
// another driver is the one requeue a live round lock allows (PR #467).
type Caller struct {
	ID    string
	Role  Role
	JobID string
}

// Entry is one audited call. The type is declared here because Ops.Audit
// takes it; card jmc-3 adds audit.go with FileAudit/ReadAudit and the
// <dataDir>/jobops-audit.jsonl log, and must not redeclare it.
type Entry struct {
	At     time.Time      `json:"at"`
	Caller string         `json:"caller"`
	Role   Role           `json:"role"`
	Op     string         `json:"op"`
	Job    string         `json:"job,omitempty"`
	Args   map[string]any `json:"args,omitempty"`
	OK     bool           `json:"ok"`
	Error  string         `json:"error,omitempty"`
}

// Ops is the job-operations surface. Store must be set; Audit and Now may be
// nil (no audit; time.Now).
type Ops struct {
	Store *agentjob.Store
	// Audit records every attempted write, refused ones included — the
	// refusals are the ones worth reading back (jmc-3's dashboard card).
	Audit func(Entry)
	// Now stamps the entries; nil means time.Now.
	Now func() time.Time
}

// ErrForbidden is unwrapped by every refusal the rules produce: a caller
// that is not allowed gets an error that satisfies errors.Is(err,
// ErrForbidden), so a front door can answer "no" differently from "the
// store failed".
var ErrForbidden = errors.New("forbidden")

// ErrExists is Add's answer when the store already holds a job with that
// id: Store.Ingest is idempotent, so nothing was written and nothing
// changed. The CLI prints "exists" for it (cmdAdd), so jmc-2 keeps today's
// output when it routes `jarvis-jobs add` through here.
var ErrExists = errors.New("already exists")

// Queue returns the jobs in the active queue — ready, running, waiting and
// claimed — in Store.List order (the order the picker serves them in).
// Finished and parked jobs are not the queue: they are the backlog.
func (o *Ops) Queue(c Caller) ([]agentjob.Job, error) {
	if err := check(c, OpQueue, nil, ""); err != nil {
		return nil, err
	}
	jobs, err := o.Store.List()
	if err != nil {
		return nil, err
	}
	out := make([]agentjob.Job, 0, len(jobs))
	for _, j := range jobs {
		switch j.Status {
		case agentjob.Ready, agentjob.Running, agentjob.Waiting, agentjob.Claimed:
			out = append(out, j)
		}
	}
	return out, nil
}

// Show returns one job. Reads are not audited: the dashboard polls the
// queue every few seconds and the audit log is for changes.
func (o *Ops) Show(c Caller, id string) (agentjob.Job, error) {
	if err := check(c, OpShow, nil, ""); err != nil {
		return agentjob.Job{}, err
	}
	if !agentjob.ValidID(id) {
		return agentjob.Job{}, fmt.Errorf("jobops: bad job id %q", id)
	}
	return o.Store.Get(id)
}

// Add queues a new job and records the caller on it (Spec.CreatedBy), so an
// agent may change the job it created later. An agent's driver is checked
// here: no cloud driver without Nathan.
func (o *Ops) Add(c Caller, sp agentjob.Spec) (agentjob.Job, error) {
	args := map[string]any{
		"title":    sp.Title,
		"driver":   sp.Driver,
		"class":    sp.Class,
		"priority": sp.Priority,
	}
	if err := check(c, OpAdd, nil, sp.Driver); err != nil {
		o.audit(c, OpAdd, sp.ID, args, err)
		return agentjob.Job{}, err
	}
	if !agentjob.ValidID(sp.ID) {
		err := fmt.Errorf("jobops: bad job id %q", sp.ID)
		o.audit(c, OpAdd, sp.ID, args, err)
		return agentjob.Job{}, err
	}
	sp.CreatedBy = c.ID
	added, err := o.Store.Ingest(sp)
	if err != nil {
		o.audit(c, OpAdd, sp.ID, args, err)
		return agentjob.Job{}, err
	}
	if !added {
		err = fmt.Errorf("jobops: job %s %w", sp.ID, ErrExists)
		o.audit(c, OpAdd, sp.ID, args, err)
		return agentjob.Job{}, err
	}
	o.audit(c, OpAdd, sp.ID, args, nil)
	return o.Store.Get(sp.ID)
}

// RequeueOpts is what a requeue may change; the zero value changes nothing
// but the status. Priority is a pointer because 0 is a priority, not
// "keep".
type RequeueOpts struct {
	Driver   string // "" keeps
	Class    string // "" keeps
	Priority *int   // nil keeps
}

// Requeue puts a job back in the queue (status ready), optionally re-setting
// its driver, class and priority. It is today's `jarvis-jobs requeue` moved
// here, so the CLI, the dashboard and the MCP server share one path.
func (o *Ops) Requeue(c Caller, id string, opts RequeueOpts) error {
	args := map[string]any{}
	if opts.Driver != "" {
		args["driver"] = opts.Driver
	}
	if opts.Class != "" {
		args["class"] = opts.Class
	}
	if opts.Priority != nil {
		args["priority"] = *opts.Priority
	}
	return o.change(c, OpRequeue, id, opts.Driver, args, func() error {
		return o.requeue(c, id, opts)
	})
}

// requeue is the body of cmdRequeue (cmd/jarvis-jobs/main.go): SetDriver →
// SetOrder → SetStatus(Ready).
//
// A job whose round is still live (its round.lock held, PR #467) is not put
// back by anyone else: the round would finish and a second one would start
// on it. The round itself may hand its own job off — Caller.JobID is
// JARVIS_JOB_ID, carried by the model or by a hook it ran — and that is
// marked, so the finish keeps the job ready.
func (o *Ops) requeue(c Caller, id string, opts RequeueOpts) error {
	if o.Store.RoundLocked(id) {
		if c.JobID != id {
			return fmt.Errorf("job %s is in flight in a live round — stop it first (jarvis-jobs stop %s) or send !restart", id, id)
		}
		if err := o.Store.MarkSelfRequeue(id); err != nil {
			return err
		}
	}
	if opts.Driver != "" {
		if err := o.Store.SetDriver(id, opts.Driver); err != nil {
			return err
		}
	}
	if opts.Class != "" || (opts.Priority != nil && *opts.Priority >= 0) {
		switch opts.Class {
		case "", agentjob.ClassFix, agentjob.ClassBuild, agentjob.ClassBackground:
		default:
			return fmt.Errorf("bad class %q (fix, build or background)", opts.Class)
		}
		j, err := o.Store.Get(id)
		if err != nil {
			return err
		}
		class, priority := opts.Class, -1
		if class == "" {
			class = j.Class
		}
		if opts.Priority == nil || *opts.Priority < 0 {
			priority = j.Priority
		} else {
			priority = *opts.Priority
		}
		if err := o.Store.SetOrder(id, class, priority); err != nil {
			return err
		}
	}
	return o.Store.SetStatus(id, agentjob.State{Status: agentjob.Ready})
}

// Skip marks a job skipped: it leaves the queue for good, and the dependency
// sweep parks anything that depended on it.
func (o *Ops) Skip(c Caller, id string) error {
	return o.change(c, OpSkip, id, "", nil, func() error {
		return o.Store.SetStatus(id, agentjob.State{Status: agentjob.Skipped})
	})
}

// Hold takes a ready job out of the active queue with the caller's reason;
// only a ready job can be held (Store.Hold).
func (o *Ops) Hold(c Caller, id, reason string) error {
	return o.change(c, OpHold, id, "", map[string]any{"reason": reason}, func() error {
		return o.Store.Hold(id, reason)
	})
}

// Release puts a held job back to ready; only a held job can be released
// (Store.Release).
func (o *Ops) Release(c Caller, id string) error {
	return o.change(c, OpRelease, id, "", nil, func() error {
		return o.Store.Release(id)
	})
}

// Stop parks a running job: the round is killed and the job leaves the
// active queue. It refuses a job that is not running (Store.Stop).
func (o *Ops) Stop(c Caller, id string) error {
	return o.change(c, OpStop, id, "", nil, func() error {
		return o.Store.Stop(id)
	})
}

// Message appends a line to one job's conversation log (messages.jsonl) —
// the same write the runtime API makes for the task it serves
// (runtime/api/write.go). It is NOT `jarvis-jobs message`, which queues text
// on the agent's inbox (inbox.Send) and has nothing to do with a single job.
func (o *Ops) Message(c Caller, id, text string) error {
	content, err := json.Marshal(text)
	if err != nil {
		return err
	}
	return o.change(c, OpMessage, id, "", map[string]any{"text": text}, func() error {
		_, err := o.Store.AppendMessages(id, agentjob.LoopMessage{
			Role:    "user",
			Content: content,
		})
		return err
	})
}

// change runs one job operation. It loads the job first because the rules
// ask who created it, checks the caller, and only then writes: a refused
// caller leaves the store untouched. The attempt is audited whatever the
// outcome, with the failure recorded.
func (o *Ops) change(c Caller, op, id string, newDriver string, args map[string]any, write func() error) error {
	if !agentjob.ValidID(id) {
		err := fmt.Errorf("jobops: bad job id %q", id)
		o.audit(c, op, id, args, err)
		return err
	}
	j, err := o.Store.Get(id)
	if err != nil {
		o.audit(c, op, id, args, err)
		return err
	}
	if err := check(c, op, &j, newDriver); err != nil {
		o.audit(c, op, id, args, err)
		return err
	}
	err = write()
	o.audit(c, op, id, args, err)
	return err
}

// audit records one attempted write. Reads are not audited: the dashboard
// polls the queue every few seconds, and the log is for changes.
func (o *Ops) audit(c Caller, op, job string, args map[string]any, err error) {
	if o.Audit == nil {
		return
	}
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	e := Entry{
		At:     now().UTC(),
		Caller: c.ID,
		Role:   c.Role,
		Op:     op,
		Job:    job,
		Args:   args,
		OK:     err == nil,
	}
	if err != nil {
		e.Error = err.Error()
	}
	o.Audit(e)
}
