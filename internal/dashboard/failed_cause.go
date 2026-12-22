// Categorising the failed pile: GET /failed lists failures newest first, but
// a flat list of 100+ rows answers none of the questions a triage pass asks —
// which of these are the same failure, which are worth retrying, and which are
// old enough to retire. This file turns the recorded error (falling back to the
// round's output tail when the error says only "exit status N") into a small
// set of causes, each with the action that cause implies.
//
// The cause is a label, not a status: nothing here changes what the store
// holds or requeues anything. Retiring a job is a queue operation and belongs
// to the CLI (see the improve-loop proposal for a `retire` verb).
package dashboard

import (
	"regexp"
	"strings"
)

// failedCause is one bucket of the failed pile.
type failedCause struct {
	ID     string // stable, used in ?cause= links
	Label  string // shown as the row pill
	Action string // what this cause implies for the job
}

// failedCauses is ordered: the first rule that matches wins, so the specific
// causes come before the general ones ("not in registry" before "unclassified").
// Each regex is matched case-insensitively against the lowercased evidence.
var failedCauses = []struct {
	failedCause
	re *regexp.Regexp
}{
	{failedCause{"cloud-quota", "Cloud API quota", "wait for the quota to reset, then requeue"},
		regexp.MustCompile(`api usage limits|specified usage limit`)},
	{failedCause{"budget", "Budget exhausted", "retry with a smaller scope"},
		regexp.MustCompile(`budget: (tick or token )?limit`)},
	{failedCause{"model-registry", "Model not in registry", "point the job at a registered model, then retry"},
		regexp.MustCompile(`not in registry|unrecognized model|unknown model`)},
	{failedCause{"harness-noop", "Harness made no progress", "leave it — the task it points at is usually already done"},
		regexp.MustCompile(`unusable replies|made no changes`)},
	{failedCause{"context-thrash", "Context thrashing", "retry with a smaller scope"},
		regexp.MustCompile(`autocompact is thrashing|context refilled`)},
	{failedCause{"prompt-too-long", "Prompt too long", "retry with a smaller scope"},
		regexp.MustCompile(`prompt is too long|exceeds the available context size`)},
	{failedCause{"output-token-max", "Output token cap hit", "raise CLAUDE_CODE_MAX_OUTPUT_TOKENS, or split the ask"},
		regexp.MustCompile(`output token maximum`)},
	// Before engine-server-error: an unsupported image also arrives as a 500,
	// and "the driver cannot do vision" is the actionable half of that.
	{failedCause{"vision-unsupported", "Image input unsupported", "retry on a driver with vision"},
		regexp.MustCompile(`image input is not supported|mmproj`)},
	{failedCause{"engine-server-error", "Engine server error", "the engine 500'd mid-round — retry once the engine is healthy"},
		regexp.MustCompile(`api error: 5\d\d|server-side issue`)},
	{failedCause{"engine-unreachable", "Engine unreachable", "transient — the engine was down, retry"},
		regexp.MustCompile(`connection refused|econnrefused`)},
	{failedCause{"auth", "Rejected credentials", "fix the key the job uses, then retry"},
		regexp.MustCompile(`invalid api key|returned 401|unauthorized`)},
	{failedCause{"broker-config", "Broker not configured", "fix the unit's env, then retry"},
		regexp.MustCompile(`rabbitmq_url is not set|connect to broker`)},
	{failedCause{"swap-window", "Swap window / delivery", "retry inside the photo window"},
		regexp.MustCompile(`swap window|photo window|no delivery marker`)},
	{failedCause{"timeout", "Timed out", "narrow the job, then retry"},
		regexp.MustCompile(`timed out after`)},
	{failedCause{"interrupted", "Interrupted", "killed rather than broken — retry"},
		regexp.MustCompile(`exit status (130|137|143|152)|signal: (terminated|killed)`)},
	{failedCause{"no-error", "No error recorded", "inspect the job — the round left nothing behind"},
		nil},
	{failedCause{"other", "Unclassified", "read the tail"}, nil},
}

// failedCauseOf classifies one failed job. evidence is the recorded error and
// the round's output tail; the error wins when it says something, because it
// is what the loop chose to record, and the tail is only consulted for the
// errors that say nothing ("exit status 1", or empty).
func failedCauseOf(jobErr, tail string) failedCause {
	ev := failedEvidence(jobErr, tail)
	if ev == "" {
		return failedCauseOfID("no-error")
	}
	for _, c := range failedCauses {
		if c.re != nil && c.re.MatchString(ev) {
			return c.failedCause
		}
	}
	return failedCauseOfID("other")
}

// failedCauseOfID looks a cause up by id; the ids in failedCauses are a closed
// set, so an unknown id is a programming error and falls back to "unclassified"
// rather than rendering an empty pill.
func failedCauseOfID(id string) failedCause {
	for _, c := range failedCauses {
		if c.ID == id {
			return c.failedCause
		}
	}
	return failedCause{"other", "Unclassified", "read the tail"}
}

// failedEvidence picks the text to classify: the error when it carries more
// than a bare exit status, otherwise the tail, otherwise the bare status itself
// — "exit status 143" says nothing about the work but it does say the round was
// killed rather than broken, which is a cause worth naming.
func failedEvidence(jobErr, tail string) string {
	e := strings.ToLower(strings.TrimSpace(jobErr))
	if e != "" && !bareExitRe.MatchString(e) {
		return e
	}
	if t := strings.ToLower(strings.TrimSpace(tail)); t != "" {
		return t
	}
	return e
}

// failedCauseCounts is the page's summary bar: every cause present in the
// whole store, biggest first, so the triage question "what is this pile made
// of" is answered before the table is scrolled.
type failedCauseCount struct {
	failedCause
	N      int
	Oldest string // age of the oldest failure in this cause, e.g. "41d"
}