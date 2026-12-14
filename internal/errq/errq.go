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
}

var mu sync.Mutex // serialises record read-modify-write within a process

var (
	reBearer = regexp.MustCompile(`(?i)(authorization\s*[:=]\s*)(bearer\s+|basic\s+|token\s+)?[^\s"',;]+`)
	reBare   = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`)
	reKV     = regexp.MustCompile(`(?i)\b([A-Za-z0-9_]*(?:api[_-]?key|secret|token|passw(?:or)?d|credential)[A-Za-z0-9_]*)(\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s"',;]+)`)
	reSK     = regexp.MustCompile(`\b(sk-[A-Za-z0-9_-]{8,}|gh[pousr]_[A-Za-z0-9]{16,}|xox[abp]-[A-Za-z0-9-]{10,})`)

	reTime = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?`)
	reUUID = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reJob  = regexp.MustCompile(`(?i)\b[a-z][a-z0-9]*-\d{6,}(?:-[0-9a-f]+)*\b`)
	reHex  = regexp.MustCompile(`(?i)\b(?:0x)?[0-9a-f]{6,}\b`)
	reNum  = regexp.MustCompile(`\d+`)
	reWS   = regexp.MustCompile(`\s+`)
)

// Redact removes credentials from s: Authorization headers, bearer
// tokens, key/token/password assignments and well-known key shapes.
func Redact(s string) string {
	s = reBearer.ReplaceAllString(s, "${1}[REDACTED]")
	s = reBare.ReplaceAllString(s, "Bearer [REDACTED]")
	s = reKV.ReplaceAllString(s, "${1}${2}[REDACTED]")
	s = reSK.ReplaceAllString(s, "[REDACTED]")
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

// FixerDriver maps settings.ErrorFixer (a registry id or a driver) to a
// job driver.
func FixerDriver(fixer string) string {
	f := strings.ToLower(strings.TrimSpace(fixer))
	switch {
	case f == "", strings.Contains(f, "opus"):
		return "opus"
	case strings.Contains(f, "sonnet"):
		return "sonnet"
	case strings.Contains(f, "fable"):
		return "fable"
	}
	return f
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
  finishes OK; if this job fails, it fails too with your note.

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
				Instructions: fmt.Sprintf(instructions, r.SourceJob, r.SourceJob, r.Source,
					r.Owner, now.UTC().Format(time.RFC3339), fp, r.Error, r.LogTail),
				Driver:    FixerDriver(set.ErrorFixer),
				Class:     agentjob.ClassFix,
				Tags:      []string{agentjob.TagErrorFix},
				Source:    "errq",
				CreatedAt: now,
			})
			if err != nil {
				return "", false, err
			}
			if added {
				rec.FixID = id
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
