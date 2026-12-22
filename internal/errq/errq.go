// Package errq is the error queue core (card eq-1 of the Error queue
// plan): a failed job files a Report, a fix job on the configured fixer
// driver is ingested, and the failed job waits (status waiting, reason
// "error-fix:<fix id>") until the fix ends or the deadline passes.
//
// State beyond the job store is one file per fix job,
// <store>/errq/<fix id>.json (Record): the fingerprint, every source job
// that ever reported it, and the sources still waiting.
package errq

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// AttachWindow: a fingerprint seen again within this long of the open
// fix job's creation attaches to it instead of making a new fix job.
const AttachWindow = time.Hour

// LogTailMax is how much of a log tail a report keeps.
const LogTailMax = 4096

// Report is one failure handed to the error queue.
type Report struct {
	SourceJob string // job id that failed
	Source    string // "agent-round" | "worker" | "task-runner" | "deploy-apply" | "plane-sync" | ...
	Error     string // the error text (redacted)
	LogTail   string // last ~4 KB of output (redacted)
	Owner     string // "nathan" until multi-user
	At        time.Time
	// Anchor marks a source job that is only a store entry for a failure
	// with no round to resume (a task-runner card, a failed deploy, a
	// dead-lettered write): when its fix is done it is settled done, not
	// put back in the ready queue where agent-run would run it as a build
	// round. A failed or timed-out fix fails it either way.
	Anchor bool
}

// Waiter is a source job parked on a fix job.
type Waiter struct {
	Job      string    `json:"job"`
	Deadline time.Time `json:"deadline"`
	Minutes  int       `json:"minutes"` // the wait that was granted
	Anchor   bool      `json:"anchor,omitempty"`
}

// Record is <store>/errq/<fix id>.json.
type Record struct {
	FixID       string    `json:"fix_id"`
	Fingerprint string    `json:"fingerprint"`
	CreatedAt   time.Time `json:"created_at"`
	Sources     []string  `json:"sources"`            // every job that reported this fingerprint to this fix
	Waiters     []Waiter  `json:"waiters"`            // still waiting
	Outcomes    []Outcome `json:"outcomes,omitempty"` // how each waiter ended (the Errors page)
	// Driver is the fixer rung this fix job runs on; EscalatedTo the fix
	// job that took over when it failed (the ladder).
	Driver      string `json:"driver,omitempty"`
	EscalatedTo string `json:"escalated_to,omitempty"`
}

var mu sync.Mutex // serialises record read-modify-write within a process

var (
	reBearer = regexp.MustCompile(`(?i)(authorization\s*[:=]\s*)(bearer\s+|basic\s+|token\s+)?[^\s"',;]+`)
	reBare   = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`)
	reKV     = regexp.MustCompile(`(?i)\b([A-Za-z0-9_]*(?:api[_-]?key|secret|token|passw(?:or)?d|credential)[A-Za-z0-9_]*)(\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s"',;]+)`)
	reSK     = regexp.MustCompile(`\b(sk-[A-Za-z0-9_-]{8,}|gh[pousr]_[A-Za-z0-9]{16,}|xox[abp]-[A-Za-z0-9-]{10,})`)

	// reURLUser matches the password half of a URL's userinfo — the
	// "amqp://jarvis:secret@host" a broker dial error carries verbatim.
	// The username stays: it is an account name, not a credential, and
	// keeping it is what makes the redacted line diagnosable.
	reURLUser = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.\-]*://[^/\s@:]+:)[^@\s]+(@)`)

	reTime = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?`)
	reUUID = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reJob  = regexp.MustCompile(`(?i)\b[a-z][a-z0-9]*-\d{6,}(?:-[0-9a-f]+)*\b`)
	reHex  = regexp.MustCompile(`(?i)\b(?:0x)?[0-9a-f]{6,}\b`)
	reNum  = regexp.MustCompile(`\d+`)
	reWS   = regexp.MustCompile(`\s+`)
)

// Redact removes credentials from s: Authorization headers, bearer
// tokens, key/token/password assignments, well-known key shapes, and the
// password half of a URL's userinfo (the "amqp://user:pass@host" a broker
// or database dial error carries back verbatim — it is the one credential
// shape an error message always arrives holding).
func Redact(s string) string {
	s = reBearer.ReplaceAllString(s, "${1}[REDACTED]")
	s = reBare.ReplaceAllString(s, "Bearer [REDACTED]")
	s = reKV.ReplaceAllString(s, "${1}${2}[REDACTED]")
	s = reSK.ReplaceAllString(s, "[REDACTED]")
	s = reURLUser.ReplaceAllString(s, "${1}[REDACTED]${2}")
	return s
}

// Fingerprint identifies a failure: the source plus the error text with
// timestamps, uuids, hex ids and numbers stripped, hashed with sha1. Two
// failures of the same kind (a 401 on job A and on job B) share it.
func Fingerprint(r Report) string {
	e := strings.ToLower(r.Error)
	e = reTime.ReplaceAllString(e, "T")
	e = reUUID.ReplaceAllString(e, "ID")
	e = reJob.ReplaceAllString(e, "ID")
	e = reHex.ReplaceAllString(e, "ID")
	e = reNum.ReplaceAllString(e, "N")
	e = reWS.ReplaceAllString(strings.TrimSpace(e), " ")
	sum := sha1.Sum([]byte(r.Source + "\x00" + e))
	return hex.EncodeToString(sum[:])
}

// Ladder is the error fixer's escalation order (Nathan, 2026-12-13): the
// local brain tries first, for free; a fix job that fails, runs out of its
// time budget or gives up (EscalateMarker) is handed to the next rung with
// what it learned. settings.ErrorFixer picks the starting rung.
var Ladder = []string{"local", "haiku", "sonnet", "opus"}

// FixTierMinutes is each fixer rung's time budget (Spec.MaxMinutes).
const FixTierMinutes = 60

// EscalateMarker is how a fixer that cannot find the cause hands the
// problem up: its final message carries a line starting with it.
const EscalateMarker = "ESCALATE:"

// BlockedMarker is how a round says "there is nothing to fix — the job
// cannot run yet because a precondition outside the repo is unmet"
// (IsBlocked). Unlike EscalateMarker it does not climb the ladder: a
// stronger model on a busier driver meets the same unmet precondition.
const BlockedMarker = "BLOCKED:"

// FixerDriver maps settings.ErrorFixer (a registry id or a driver) to a
// job driver. Empty means the bottom of the ladder (local).
func FixerDriver(fixer string) string {
	f := strings.ToLower(strings.TrimSpace(fixer))
	switch {
	case f == "", f == "local", strings.Contains(f, "mistral"), strings.Contains(f, "qwen"), strings.Contains(f, "glm"),
		strings.Contains(f, "brain"):
		return "local"
	case strings.Contains(f, "haiku"):
		return "haiku"
	case strings.Contains(f, "opus"):
		return "opus"
	case strings.Contains(f, "sonnet"):
		return "sonnet"
	case strings.Contains(f, "fable"):
		return "fable"
	}
	return f
}

// nextRung is the driver after driver on the Ladder, or "" at the top (or
// for a driver that is not on it).
func nextRung(driver string) string {
	for i, d := range Ladder {
		if d == driver && i+1 < len(Ladder) {
			return Ladder[i+1]
		}
	}
	return ""
}

func recDir(store *agentjob.Store) string { return filepath.Join(store.Dir(), "errq") }

func recPath(store *agentjob.Store, fixID string) string {
	return filepath.Join(recDir(store), fixID+".json")
}

func readRecord(path string) (Record, error) {
	var rec Record
	data, err := os.ReadFile(path)
	if err != nil {
		return rec, err
	}
	return rec, json.Unmarshal(data, &rec)
}

func writeRecord(store *agentjob.Store, rec Record) error {
	if err := os.MkdirAll(recDir(store), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	tmp := recPath(store, rec.FixID) + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, recPath(store, rec.FixID))
}

func records(store *agentjob.Store) ([]Record, error) {
	ents, err := os.ReadDir(recDir(store))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Record
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		rec, err := readRecord(filepath.Join(recDir(store), e.Name()))
		if err != nil {
			return nil, fmt.Errorf("errq: read %s: %w", e.Name(), err)
		}
		out = append(out, rec)
	}
	return out, nil
}

func ended(status string) bool {
	return status == agentjob.Done || status == agentjob.Failed || status == agentjob.Skipped
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

const instructions = `An error was reported to the error queue. Find the root cause and fix it.

- Fix code by pull request (one PR, spec updated in the same PR), or fix
  config/state directly when that is what is broken.
- Never put secrets, tokens or Authorization headers into a PR, a note or
  a report; the text below is already redacted — keep it that way.
- When done, report what you did (root cause, change, how you checked it)
  in the job result. Job %s is waiting on you and is retried when this job
  finishes OK.
- Time budget: ` + "%d" + ` minutes; the round is stopped when it runs out.
  If you cannot find and fix the cause in that time, do not guess and do
  not keep trying: stop, and end your final message with one line
  starting "` + EscalateMarker + `" followed by what you tried, what you
  ruled out and your best lead. A stronger model picks the problem up
  with those notes.
- If the source job is not broken but simply cannot run yet — a
  prerequisite outside this repo is unmet (predecessor PRs unmerged, a
  binary without the subcommand it needs, a store still in the old mode) —
  say so on one line starting "` + BlockedMarker + `" instead of climbing
  the ladder: no driver can merge a PR for you.

Source job: %s
Source: %s
Owner: %s
Reported: %s
Fingerprint: %s

Error:
%s

Log tail:
%s
`

// Submit files a report. It returns ("", false, nil) when nothing was
// done: the queue is disabled, the source job is itself an error-fix
// job, or this source job already had a fix for this fingerprint (no
// loop). Otherwise the source job is parked waiting and the fix job id is
// returned; attached is true when an open fix job for the same
// fingerprint (created under AttachWindow ago) was reused.
func Submit(store *agentjob.Store, set settings.Settings, r Report) (fixID string, attached bool, err error) {
	if !set.ErrorQueueEnabled {
		return "", false, nil
	}
	if r.SourceJob == "" || !agentjob.ValidID(r.SourceJob) {
		return "", false, fmt.Errorf("errq: bad source job id %q", r.SourceJob)
	}
	src, err := store.Get(r.SourceJob)
	if err != nil {
		return "", false, fmt.Errorf("errq: source job: %w", err)
	}
	if src.HasTag(agentjob.TagErrorFix) {
		return "", false, nil
	}
	r.Error = Redact(r.Error)
	r.LogTail = Redact(tail(r.LogTail, LogTailMax))
	if r.Owner == "" {
		r.Owner = "nathan"
	}
	now := r.At
	if now.IsZero() {
		now = time.Now().UTC()
	}
	fp := Fingerprint(r)
	minutes := set.ErrorWaitMinutes
	if minutes <= 0 {
		minutes = settings.Default().ErrorWaitMinutes
	}
	// The park deadline must be in the future for the store; a report
	// stamped in the past (a replayed one) is timed from now.
	deadline := now.Add(time.Duration(minutes) * time.Minute)
	if !deadline.After(time.Now()) {
		deadline = time.Now().Add(time.Duration(minutes) * time.Minute)
	}

	mu.Lock()
	defer mu.Unlock()
	recs, err := records(store)
	if err != nil {
		return "", false, err
	}
	var open *Record
	for i, rec := range recs {
		if rec.Fingerprint != fp {
			continue
		}
		if contains(rec.Sources, r.SourceJob) {
			return "", false, nil // this source already had a fix for it
		}
		if open != nil || now.Sub(rec.CreatedAt) >= AttachWindow {
			continue
		}
		if fj, err := store.Get(rec.FixID); err == nil && !ended(fj.Status) {
			open = &recs[i]
		}
	}

	var rec Record
	if open != nil {
		rec = *open
		attached = true
	} else {
		rec = Record{Fingerprint: fp, CreatedAt: now}
		first := strings.SplitN(strings.TrimSpace(r.Error), "\n", 2)[0]
		if len(first) > 80 {
			first = first[:80]
		}
		for n := 1; ; n++ {
			id := fmt.Sprintf("fix-%s-%d", r.SourceJob, n)
			added, err := store.Ingest(agentjob.Spec{
				ID:    id,
				Title: fmt.Sprintf("Fix error in %s (%s): %s", r.SourceJob, r.Source, first),
				Instructions: fmt.Sprintf(instructions, r.SourceJob, FixTierMinutes, r.SourceJob, r.Source,
					r.Owner, now.UTC().Format(time.RFC3339), fp, r.Error, r.LogTail),
				Driver:     FixerDriver(set.ErrorFixer),
				MaxMinutes: FixTierMinutes,
				Class:      agentjob.ClassFix,
				Tags:       []string{agentjob.TagErrorFix},
				Source:     "errq",
				CreatedAt:  now,
			})
			if err != nil {
				return "", false, err
			}
			if added {
				rec.FixID = id
				rec.Driver = FixerDriver(set.ErrorFixer)
				break
			}
		}
	}

	reason := agentjob.WaitErrorFixPrefix + rec.FixID
	if err := store.ParkWaiting(r.SourceJob, reason, deadline,
		"waiting for error fix "+rec.FixID); err != nil {
		return "", false, err
	}
	rec.Sources = append(rec.Sources, r.SourceJob)
	rec.Waiters = append(rec.Waiters, Waiter{Job: r.SourceJob, Deadline: deadline, Minutes: minutes, Anchor: r.Anchor})
	if err := writeRecord(store, rec); err != nil {
		return "", false, err
	}
	noticeReported(r.SourceJob, r.Error, rec.FixID, FixerDriver(set.ErrorFixer), minutes, attached)
	return rec.FixID, attached, nil
}

// stillWaiting reports whether job is parked on this fix (the owner may
// have moved it by hand since).
func stillWaiting(store *agentjob.Store, job, fixID string) bool {
	j, err := store.Get(job)
	return err == nil && j.Status == agentjob.Waiting && j.WaitReason == agentjob.WaitErrorFixPrefix+fixID
}

func failWaiter(store *agentjob.Store, job, fixID, summary string) error {
	j, err := store.Get(job)
	if err != nil {
		return err
	}
	st := j.State
	st.Status = agentjob.Failed
	st.WaitReason = ""
	st.Summary = summary
	st.Error = summary
	st.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	return store.SetStatus(job, st)
}

func settleAnchor(store *agentjob.Store, job, summary string) error {
	j, err := store.Get(job)
	if err != nil {
		return err
	}
	st := j.State
	st.Status = agentjob.Done
	st.WaitReason = ""
	st.Error = ""
	st.Summary = summary
	st.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	return store.SetStatus(job, st)
}

// Resolve is called when a fix job ends. Fix done: every waiter goes back
// to ready (retried). Fix failed or skipped: every waiter fails with
// "error fix <id> failed: <its summary>". A fix job that has not ended is
// an error. Waiters that were moved by hand meanwhile are left alone.
func Resolve(store *agentjob.Store, fixID string) error {
	mu.Lock()
	defer mu.Unlock()
	rec, err := readRecord(recPath(store, fixID))
	if err != nil {
		return fmt.Errorf("errq: no record for fix %s: %w", fixID, err)
	}
	fj, err := store.Get(fixID)
	if err != nil {
		return fmt.Errorf("errq: fix job: %w", err)
	}
	if !ended(fj.Status) {
		return fmt.Errorf("errq: fix job %s is %s, not ended", fixID, fj.Status)
	}
	if next := escalation(rec, fj); next != "" {
		return escalate(store, rec, fj, next)
	}
	var firstErr error
	for _, w := range rec.Waiters {
		if !stillWaiting(store, w.Job, fixID) {
			continue
		}
		if fj.Status == agentjob.Done && w.Anchor {
			err = settleAnchor(store, w.Job, fmt.Sprintf("error fix %s done: %s", fixID, firstLine(fj.Summary)))
		} else if fj.Status == agentjob.Done {
			_, err = store.Unpark(w.Job)
			if err == nil {
				rec.addOutcome(w.Job, OutcomeResumed, "")
			}
		} else {
			note := fj.Summary
			if note == "" {
				note = fj.Error
			}
			if note == "" {
				note = fj.Status
			}
			err = failWaiter(store, w.Job, fixID, fmt.Sprintf("error fix %s failed: %s", fixID, note))
			if err == nil {
				rec.addOutcome(w.Job, OutcomeFailed, note)
			}
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return firstErr // keep the waiters on record; a retry finishes the rest
	}
	rec.Waiters = nil
	return writeRecord(store, rec)
}

// escalation is the fixer rung the ended fix job fj hands its problem to,
// or "" when it does not escalate: it succeeded, a human skipped it, it was
// refused for money (every paid rung would be too), it found the job blocked
// on a precondition no rung can supply, or it was the top rung.
// A fixer that failed, ran out of its time budget, or finished with the
// EscalateMarker escalates.
func escalation(rec Record, fj agentjob.Job) string {
	gaveUp := fj.Status == agentjob.Done && strings.Contains(fj.Summary, EscalateMarker)
	if fj.Status != agentjob.Failed && !gaveUp {
		return ""
	}
	if IsBilling(fj.Error + " " + fj.Summary) {
		return ""
	}
	if IsBlocked(fj.Error + " " + fj.Summary) {
		return ""
	}
	d := rec.Driver
	if d == "" {
		d = fj.Driver
	}
	if d == "" {
		d = "local"
	}
	return nextRung(d)
}

// escalate files the next fix job (driver next) with the failed attempt's
// notes, moves every waiter onto it with a fresh wait, and closes rec.
// Caller holds mu.
func escalate(store *agentjob.Store, rec Record, fj agentjob.Job, next string) error {
	note := strings.TrimSpace(fj.Summary)
	if fj.Status == agentjob.Failed && fj.Error != "" {
		note = strings.TrimSpace(fj.Error + "\n" + note)
	}
	if note == "" {
		note = fj.Status
	}
	note = Redact(tail(note, 3000))
	from := rec.Driver
	if from == "" {
		from = fj.Driver
	}

	title := fj.Title
	if i := strings.Index(title, " — escalated to "); i >= 0 {
		title = title[:i]
	}
	prefix := fj.ID
	if i := strings.LastIndex(prefix, "-"); i > 0 {
		prefix = prefix[:i]
	}
	now := time.Now().UTC()
	var newID string
	for n := 1; ; n++ {
		id := fmt.Sprintf("%s-%d", prefix, n)
		added, err := store.Ingest(agentjob.Spec{
			ID:    id,
			Title: title + " — escalated to " + next,
			Instructions: fj.Instructions + fmt.Sprintf(
				"\n\nEarlier attempt (%s, job %s) did not fix it. Its notes:\n%s\n", from, fj.ID, note),
			Driver:     next,
			Class:      agentjob.ClassFix,
			Tags:       []string{agentjob.TagErrorFix},
			Source:     "errq",
			MaxMinutes: FixTierMinutes,
			CreatedAt:  now,
		})
		if err != nil {
			return err
		}
		if added {
			newID = id
			break
		}
	}

	nrec := Record{FixID: newID, Fingerprint: rec.Fingerprint, CreatedAt: now,
		Sources: rec.Sources, Driver: next}
	var firstErr error
	for _, w := range rec.Waiters {
		if !stillWaiting(store, w.Job, rec.FixID) {
			continue
		}
		deadline := now.Add(time.Duration(w.Minutes) * time.Minute)
		if err := store.RepointWaiting(w.Job, agentjob.WaitErrorFixPrefix+rec.FixID,
			agentjob.WaitErrorFixPrefix+newID, deadline, "waiting for error fix "+newID); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		w.Deadline = deadline
		nrec.Waiters = append(nrec.Waiters, w)
		rec.addOutcome(w.Job, OutcomeEscalated, fmt.Sprintf("%s gave up; %s takes over as %s", from, next, newID))
	}
	if err := writeRecord(store, nrec); err != nil {
		return err
	}
	rec.Waiters = nil
	rec.EscalatedTo = newID
	if err := writeRecord(store, rec); err != nil {
		return err
	}
	return firstErr
}

// Sweep fails every waiter whose deadline has passed ("error fix timed
// out after N min"). The fix job itself is left running.
func Sweep(store *agentjob.Store, now time.Time) error {
	mu.Lock()
	defer mu.Unlock()
	recs, err := records(store)
	if err != nil {
		return err
	}
	var firstErr error
	for _, rec := range recs {
		var keep []Waiter
		for _, w := range rec.Waiters {
			if !now.After(w.Deadline) {
				keep = append(keep, w)
				continue
			}
			if !stillWaiting(store, w.Job, rec.FixID) {
				continue
			}
			if err := failWaiter(store, w.Job, rec.FixID,
				fmt.Sprintf("error fix timed out after %d min", w.Minutes)); err != nil {
				keep = append(keep, w)
				if firstErr == nil {
					firstErr = err
				}
			} else {
				rec.addOutcome(w.Job, OutcomeTimedOut, fmt.Sprintf("after %d min", w.Minutes))
			}
		}
		if len(keep) != len(rec.Waiters) {
			rec.Waiters = keep
			if err := writeRecord(store, rec); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}
