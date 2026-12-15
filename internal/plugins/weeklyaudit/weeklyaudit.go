// Package weeklyaudit is the weekly-audit plugin (plg-10,
// docs/work-board/plugins-plan.md): it moves the sched-audit tick
// logic out of cmd/sched-audit. On each sched.weekly tick it enqueues
// one agentjob — a brain round (class background, driver local) that
// audits every note and file the brain uses and writes a report. It
// does not call the model itself: enqueuing a job is the established
// way to have the brain do work, so the existing agent-run loop runs
// the round.
//
// The audit job is idempotent per week — its id embeds the anchor-day
// date (e.g. audit-weekly-2026-11-09) — so a redelivered tick, or a
// manual fire landing in the same week, does not queue a second audit.
package weeklyaudit

import (
	"context"
	"fmt"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/sched"
)

// ID is the plugin's manifest id: the queue plugin.weekly-audit, the
// settings key and specs/plugin-weekly-audit.md.
const ID = "weekly-audit"

// weekdayOptions are the anchor enum's values — full weekday names,
// lowercase. sched.AnchorWeekday also accepts 0-6 and three-letter
// abbreviations, but the setting is declarative, so it offers the names.
var weekdayOptions = []string{
	"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday",
}

// Plugin turns weekly ticks into one idempotent audit job. It holds no
// state.
type Plugin struct{}

// New returns the weekly-audit plugin instance.
func New() Plugin { return Plugin{} }

// Manifest declares the plugin: it listens on the weekly tick's
// routing key, defaults on (it runs today as the sched-audit
// container), and carries one setting, anchor — the weekday the audit
// week starts on, defaulting to the Monday cmd/sched-audit uses.
func (Plugin) Manifest() plugin.Manifest {
	return plugin.Manifest{
		ID:      ID,
		Name:    "Weekly audit",
		Summary: "the weekly notes & files audit: a sched.weekly tick enqueues one idempotent brain round",
		Listens: []string{"sched.weekly.tick"},
		Settings: []plugin.Field{
			{
				Key:     "anchor",
				Label:   "Week anchor",
				Help:    "weekday the audit week starts on; the tick that crosses it opens a new audit week",
				Type:    plugin.TypeEnum,
				Options: weekdayOptions,
				Default: "monday",
			},
		},
		DefaultEnabled: true,
		Concurrency:    plugin.DefaultConcurrency,
		Timeout:        plugin.DefaultTimeout,
		// MaxAttempts is not a manifest field: the attempt budget is
		// queue.MaxAttempts (3, internal/queue/dlx.go), which the host
		// already enforces for every plugin delivery.
	}
}

// auditJobSpec builds the brain's audit job for the tick at time at.
// The week key (the anchor-day date, in the container's local zone)
// makes the id stable per week; the report date gives the brain a
// deterministic output path. Moved verbatim from cmd/sched-audit
// (plg-10); that binary is deleted in the cutover card.
func auditJobSpec(at time.Time, anchor time.Weekday) agentjob.Spec {
	local := at.In(time.Local)
	weekKey := sched.WeekKey(local, anchor)
	return agentjob.Spec{
		ID:           "audit-weekly-" + weekKey,
		Title:        "Weekly notes & files audit (week of " + weekKey + ")",
		Instructions: auditInstructions(weekKey, local.Format("2006-01-02")),
		Driver:       "local",
		Class:        agentjob.ClassBackground,
		Priority:     1,
		CreatedAt:    at.UTC(),
		Source:       "sched-audit",
	}
}

func auditInstructions(weekKey, reportDate string) string {
	return fmt.Sprintf(`You are running the scheduled WEEKLY AUDIT (week of %s) of the notes and files the Jarvis brain relies on.
This is a read-only audit: inspect and report. Do NOT edit, move, or delete any audited file — the report only proposes changes; a later job or Nathan applies them.

Read the brain's own material (partial-read large files, stay within context):
- notes/agent/done.md, notes/agent/system.md, notes/agent/asked.md (the standing notes)
- the most recent ~10 notes/conversations/agent-*.md sections (recent rounds)
- CLAUDE.md (repo root) and ~/.claude/CLAUDE.md (the agent's own standing instructions)
- the memory dir's MEMORY.md and the memory files it points to
- docs/ — skim the index (ls docs/); read only a runbook that looks stale or contradicted
- scripts/jarvis-helper-context.md (the iGPU helper's setup brief)

Audit it all against what the stack actually looks like now. For each file/section decide one of: still needed, could use changing, should be removed. Watch specifically for: stale ports/paths/service names, facts the code has since changed, duplicated or contradictory notes, dead pointers (files or commands that no longer exist), and topics Nathan stopped asking about.

Write the report to notes/audits/audit-%s.md with exactly three sections:
  ## Still needed
  ## Could use changing
  ## Should be removed
Under each, one line per item: the file/section, then the concrete evidence and why it is in that bucket. Keep it focused — no filler.

When done:
- jarvis-discord notify with a one-paragraph summary of the three buckets and the report path.
- Do not open a PR for this: the report is the deliverable and it lives under notes/.`, weekKey, reportDate)
}

// Handle processes one weekly delivery: resolve the anchor setting,
// decode the tick, build the audit job for its week and enqueue it
// through the one queue. A redelivery of the same week finds the job
// already enqueued (Env.Enqueue reports added=false) and is a no-op,
// so a duplicate tick never double-books the audit. It returns an
// error only for a malformed tick, a bad anchor or a store failure —
// the host then retries within the attempt budget and dead-letters.
func (Plugin) Handle(ctx context.Context, d plugin.Delivery, env plugin.Env) error {
	anchorName, err := env.Values().String("anchor")
	if err != nil {
		return err
	}
	anchor, err := sched.AnchorWeekday(anchorName)
	if err != nil {
		return fmt.Errorf("weekly-audit: %w", err)
	}
	return handleTick(d.Body, anchor, env)
}

// handleTick is the moved sched-audit tick handler, now enqueuing
// through the plugin Env instead of holding its own store.
func handleTick(body []byte, anchor time.Weekday, env plugin.Env) error {
	e, err := queue.DecodeEvent(body)
	if err != nil {
		return fmt.Errorf("decode tick: %w", err)
	}
	if e.Kind != "" && e.Kind != queue.SchedKind {
		return fmt.Errorf("unexpected kind %q on %s (want %q)", e.Kind, sched.QueueName(sched.Weekly), queue.SchedKind)
	}
	at := e.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	sp := auditJobSpec(at, anchor)
	added, err := env.Enqueue(sp)
	if err != nil {
		return fmt.Errorf("enqueue %s: %w", sp.ID, err)
	}
	if !added {
		env.Log().Info("weekly-audit: already queued — duplicate tick, skipping", "id", sp.ID)
		return nil
	}
	env.Log().Info("weekly-audit: enqueued", "id", sp.ID, "title", sp.Title)
	return nil
}

var _ plugin.Plugin = Plugin{}
