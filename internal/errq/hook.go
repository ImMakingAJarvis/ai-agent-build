package errq

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// Producers (card eq-3) call these. Every one is best effort: the error
// queue never makes a failing job fail differently, so errors are logged
// and swallowed.

// SettingsPath is the settings file the dashboard writes:
// $JARVIS_SETTINGS_FILE, else <$JARVIS_DATA_DIR or ~/.local/share/jarvis>/settings.json.
func SettingsPath() string {
	if p := os.Getenv("JARVIS_SETTINGS_FILE"); p != "" {
		return p
	}
	dir := os.Getenv("JARVIS_DATA_DIR")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".local", "share", "jarvis")
	}
	return filepath.Join(dir, "settings.json")
}

// LoadSettings reads the settings, falling back to the defaults when the
// file is unreadable (logged) so a corrupt file cannot silence the queue.
func LoadSettings() settings.Settings {
	s, err := settings.Load(SettingsPath())
	if err != nil {
		log.Printf("errq: settings: %v — using defaults", err)
		return settings.Default()
	}
	return s
}

// Reporter files reports against one job store. Settings is read per
// report so a dashboard change applies at once; Submit is replaceable in
// tests.
type Reporter struct {
	Store    *agentjob.Store
	Settings func() settings.Settings
	Submit   func(*agentjob.Store, settings.Settings, Report) (string, bool, error)
}

// NewReporter is the production reporter for store.
func NewReporter(store *agentjob.Store) *Reporter {
	return &Reporter{Store: store, Settings: LoadSettings, Submit: Submit}
}

// Report files r and returns the fix job id ("" when nothing was filed:
// queue disabled, loop guard, or an error). Failures are logged.
func (rp *Reporter) Report(r Report) string {
	if rp == nil || rp.Store == nil {
		return ""
	}
	submit, set := rp.Submit, settings.Default()
	if submit == nil {
		submit = Submit
	}
	if rp.Settings != nil {
		set = rp.Settings()
	}
	id, attached, err := submit(rp.Store, set, r)
	if err != nil {
		log.Printf("errq: report for %s (%s): %v", r.SourceJob, r.Source, err)
		return ""
	}
	if id != "" {
		log.Printf("errq: %s (%s) waits on fix %s (attached=%v)", r.SourceJob, r.Source, id, attached)
	}
	return id
}

// ReportNew files r for a failure that has no job in the store yet (a
// queue message, a deploy range, a dead-lettered write): an entry for
// r.SourceJob is made first if missing and settled failed, then the
// report parks it. title and instructions describe the entry.
func (rp *Reporter) ReportNew(r Report, title, instructions string) string {
	if rp == nil || rp.Store == nil {
		return ""
	}
	if _, err := rp.Store.Get(r.SourceJob); err != nil {
		if _, ierr := rp.Store.Ingest(agentjob.Spec{
			ID: r.SourceJob, Title: title, Instructions: instructions,
			Source: r.Source, CreatedAt: time.Now().UTC(),
		}); ierr != nil {
			log.Printf("errq: entry for %s: %v", r.SourceJob, ierr)
			return ""
		}
		_ = rp.Store.SetStatus(r.SourceJob, agentjob.State{
			Status: agentjob.Failed, Error: Redact(r.Error),
			FinishedAt: time.Now().UTC().Format(time.RFC3339),
		})
	}
	return rp.Report(r)
}

// JobEnded is the agent-round producer and the resolver: called when a
// round settles a job. A failed job files a report (source "agent-round");
// any job tagged error-fix that ended resolves its waiters.
func (rp *Reporter) JobEnded(j agentjob.Job, logTail string) {
	if rp == nil || rp.Store == nil {
		return
	}
	// A round that hit the Anthropic spend cap or ran out of credit is not
	// a bug to fix: a fix job would run on a paid driver too and fail the
	// same way (2026-12-13: five opus plan jobs and their five opus fix
	// jobs all died on "reached your specified API usage limits").
	// agent-cloud turns the paid lane off for these instead.
	if j.Status == agentjob.Failed && IsBilling(j.Error+" "+j.Summary) {
		log.Printf("errq: %s failed on the API spend limit / credit — no fix job", j.ID)
	} else if j.Status == agentjob.Failed && IsBlocked(j.Error+" "+j.Summary) {
		// Same reasoning one step further out: the round says its job is
		// waiting on work that is not merged, not on a defect in the repo.
		// The job stays failed (visible on the Errors page) and the owner
		// is told by the round's own Discord note; only the fix job — which
		// could not fix it and would climb the ladder to a paid driver — is
		// skipped. 2026-12-15: pgq-22 and the fix job it filed.
		log.Printf("errq: %s is blocked on an unmet precondition — no fix job", j.ID)
	} else if j.Status == agentjob.Failed && !j.HasTag(agentjob.TagErrorFix) {
		// "agent exited with status 1" alone would make every failed round
		// one fingerprint; the round's last words tell failures apart.
		msg := j.Error
		if sum := strings.TrimSpace(j.Summary); sum != "" {
			msg += ": " + sum
		}
		rp.Report(Report{SourceJob: j.ID, Source: "agent-round", Error: msg, LogTail: logTail})
	}
	if j.HasTag(agentjob.TagErrorFix) && ended(j.Status) {
		if err := Resolve(rp.Store, j.ID); err != nil {
			// A fix job with no record (made by hand) has nothing to resolve.
			if !errors.Is(err, os.ErrNotExist) {
				log.Printf("errq: resolve %s: %v", j.ID, err)
			}
		}
	}
}

var (
	reHTTPAuth = regexp.MustCompile(`(?i)(?:returned|status|http|code)[ :=]*\b(401|403)\b|\b(401|403) (?:unauthorized|forbidden)`)
	reHTTP5xx  = regexp.MustCompile(`(?i)(?:returned|status|http|code)[ :=]*\b5\d\d\b|\b5\d\d (?:internal|bad gateway|service unavailable|gateway timeout)`)
	reConn     = regexp.MustCompile(`(?i)connection (?:refused|reset)|dial tcp|no such host|broken pipe|unexpected eof|i/o timeout|server closed idle|engine (?:is )?(?:restarting|loading)|service unavailable`)
	// reConnClosed matches what net/http returns when the peer goes away
	// while a call is already on the wire: a bare EOF (the connection
	// closed with no response at all), a socket the program itself closed,
	// or a "connection closed" from the server. Case-sensitive on purpose:
	// "EOF" from net/http is always this, while a lowercase "eof" inside
	// prose (or "unexpected end of JSON input") is not an engine failure.
	reConnClosed = regexp.MustCompile(`\bEOF\b|use of closed network connection|connection closed`)
)

var reBilling = regexp.MustCompile(`(?i)reached your specified API usage limits|credit balance is too low`)

// IsBilling reports whether an error text is the Anthropic API refusing
// for money — the owner's spend cap or an empty credit balance — rather
// than anything a fix job could repair.
func IsBilling(errText string) bool { return reBilling.MatchString(errText) }

// reBlockedSays names the thing that is missing, reBlockedUnmet says it is
// missing. Both must appear in the same sentence for IsBlocked to fire, so
// a round that merely mentions a prerequisite somewhere does not silence
// the queue.
var (
	reBlockedSays  = regexp.MustCompile(`(?i)\bprereq(?:uisites?|uisite)?\b|\bpreconditions?\b|\bpre[- ]requests?\b`)
	reBlockedUnmet = regexp.MustCompile(`(?i)\b(?:are|is|was|were|have|has|'s|'re)?\s*(?:still\s+)?(?:not|n't|never)\s+(?:yet\s+)?(?:been\s+)?(?:met|satisfied|fulfilled|done|complete[d]?|merged|available|deployed|installed|in\s+place)\b|\bunmet\b|\bunmerged\b|\bunsatisfied\b|\bnot\s+yet\b`)
)

// IsBlocked reports whether a round's own words say its job cannot run yet
// because a precondition outside the repo is unmet — the predecessor PRs
// are not merged, the binary lacks a subcommand, the store is still in the
// old mode. That is not a defect: a fix job runs the same job against the
// same unmet precondition, concludes the same thing, and (being a failed
// fix job) climbs the ladder to a paid driver that concludes it too.
//
// 2026-12-15: plan task pgq-22 (a live migration whose own text lists
// "pgq-16 has run 7 days", "pgq-21 is deployed", "`db verify` is clean")
// was dispatched, reported exactly that, and filed a fix job whose only
// possible outcome was the same sentence.
func IsBlocked(errText string) bool {
	if strings.Contains(errText, BlockedMarker) {
		return true
	}
	for _, sentence := range strings.FieldsFunc(errText, func(r rune) bool {
		return r == '.' || r == '\n' || r == ';' || r == '!' || r == '?'
	}) {
		if reBlockedSays.MatchString(sentence) && reBlockedUnmet.MatchString(sentence) {
			return true
		}
	}
	return false
}

// IsTransient reports whether an error text looks like an engine that is
// restarting rather than a real failure: a 5xx, a connection error, or —
// only when the engine is local — a 401/403 (the brain answers those
// while its key file or container is being replaced).
func IsTransient(errText string, localEngine bool) bool {
	if reHTTP5xx.MatchString(errText) || reConn.MatchString(errText) ||
		reConnClosed.MatchString(errText) {
		return true
	}
	return localEngine && reHTTPAuth.MatchString(errText)
}

// HealthProbe returns a probe that is true when GET url answers 200.
func HealthProbe(url string) func() bool {
	c := &http.Client{Timeout: 5 * time.Second}
	return func() bool {
		resp, err := c.Get(url)
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}
}

// WaitHealthy polls probe every poll until it is true, up to max.
func WaitHealthy(ctx context.Context, probe func() bool, max, poll time.Duration) bool {
	deadline := time.Now().Add(max)
	for {
		if probe() {
			return true
		}
		if !time.Now().Add(poll).Before(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(poll):
		}
	}
}

// Retry settings for the transient rule.
const (
	TransientWaitMax  = 5 * time.Minute
	TransientWaitPoll = 5 * time.Second
	// TransientWaitMaxLocal is the same wait for the LOCAL engine. The
	// brain is the one engine that goes down on purpose: a swap window
	// stops the container and `jarvis-swap in` waits up to 15 minutes for
	// it to answer again (docs/brain-swap.md). A 5-minute bound gave up
	// inside the window, so a job whose call was already on the wire when
	// the window opened failed instead of resuming — 2026-12-14, a plan
	// step got a bare EOF from a stopped brain and was reported. A window
	// longer than this still fails the job; it is requeueable.
	TransientWaitMaxLocal = 15 * time.Minute
)

// transientWait returns the health-wait bound and poll interval for an
// engine: the longer local bound for the brain, the short one for a cloud
// engine (whose outage is not a window and does not come back on a
// schedule). max/poll are the caller's overrides; zero keeps the default.
func transientWait(localEngine bool, max, poll time.Duration) (time.Duration, time.Duration) {
	if max <= 0 {
		max = TransientWaitMax
		if localEngine {
			max = TransientWaitMaxLocal
		}
	}
	if poll <= 0 {
		poll = TransientWaitPoll
	}
	return max, poll
}

// RetryTransient runs call; when it fails with a transient error it waits
// for the engine's health (probe, up to the transientWait bound) and calls
// once more. Only the second error (or a non-transient first one) is
// returned, so only that one is worth a report. sleepMax/poll override the
// defaults when non-zero (tests).
func RetryTransient(ctx context.Context, localEngine bool, probe func() bool, max, poll time.Duration, call func() error) error {
	err := call()
	if err == nil || !IsTransient(err.Error(), localEngine) {
		return err
	}
	max, poll = transientWait(localEngine, max, poll)
	log.Printf("errq: transient failure (%s) — waiting up to %v for engine health, then retrying once", firstLine(err.Error()), max)
	if !WaitHealthy(ctx, probe, max, poll) {
		return err
	}
	return call()
}
