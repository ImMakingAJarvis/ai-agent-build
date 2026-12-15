package errq

import (
	"sort"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// Entry is one error report for the dashboard: the record joined with its
// fix job.
type Entry struct {
	Fingerprint string
	FixID       string
	FixTitle    string
	FixStatus   string // the fix job's status ("" when the job is gone)
	FixSummary  string
	FixDriver   string
	// IsQuota marks an entry whose error text is a cloud API quota
	// refusal (errq.IsQuotaError over the fix job's title, summary and
	// instructions — the title alone is truncated at 80 chars).
	IsQuota bool
	// QuotaReset is the "regain access on" date from the error text,
	// "" when it carries none.
	QuotaReset string
	SourceJob  string // the first job that reported it
	FirstSeen  time.Time
	Count      int       // jobs that reported this fingerprint to this fix
	Waiters    []Waiter  // still waiting
	Deadline   time.Time // latest waiter deadline (zero when none)
	Outcomes   []Outcome
	ResolvedAt time.Time // zero while open
}

// Open reports whether the entry still needs attention: its fix job has
// not ended, or jobs are still waiting on it.
func (e Entry) Open() bool { return len(e.Waiters) > 0 || !e.resolved() }

func (e Entry) resolved() bool { return e.FixStatus == "" || ended(e.FixStatus) }

// List returns the open entries (oldest first) and the last `resolved`
// resolved ones (newest first).
func List(store *agentjob.Store, resolved int) (open, done []Entry, err error) {
	recs, err := records(store)
	if err != nil {
		return nil, nil, err
	}
	for _, rec := range recs {
		e := Entry{
			Fingerprint: rec.Fingerprint, FixID: rec.FixID, FirstSeen: rec.CreatedAt,
			Count: len(rec.Sources), Waiters: rec.Waiters, Outcomes: rec.Outcomes,
		}
		if len(rec.Sources) > 0 {
			e.SourceJob = rec.Sources[0]
		}
		fixEnded := time.Time{}
		if fj, err := store.Get(rec.FixID); err == nil {
			e.FixTitle, e.FixStatus, e.FixSummary, e.FixDriver = fj.Title, fj.Status, fj.Summary, fj.Driver
			blob := fj.Title + "\n" + fj.Summary + "\n" + fj.Instructions
			e.IsQuota = IsQuotaError(blob)
			e.QuotaReset = QuotaResetDate(blob)
			if t, err := time.Parse(time.RFC3339, fj.FinishedAt); err == nil {
				fixEnded = t
			}
		}
		for _, w := range rec.Waiters {
			if w.Deadline.After(e.Deadline) {
				e.Deadline = w.Deadline
			}
		}
		if e.Open() {
			open = append(open, e)
			continue
		}
		e.ResolvedAt = e.FirstSeen
		for _, o := range rec.Outcomes {
			if o.At.After(e.ResolvedAt) {
				e.ResolvedAt = o.At
			}
		}
		// A fix that ended with nothing parked on it (a deploy-apply report,
		// a source settled elsewhere) leaves no outcome: the fix job's own
		// end time is when the entry resolved, not the report's creation.
		if len(rec.Outcomes) == 0 && fixEnded.After(e.ResolvedAt) {
			e.ResolvedAt = fixEnded
		}
		done = append(done, e)
	}
	sort.Slice(open, func(i, j int) bool { return open[i].FirstSeen.Before(open[j].FirstSeen) })
	sort.Slice(done, func(i, j int) bool { return done[i].ResolvedAt.After(done[j].ResolvedAt) })
	if resolved > 0 && len(done) > resolved {
		done = done[:resolved]
	}
	return open, done, nil
}
