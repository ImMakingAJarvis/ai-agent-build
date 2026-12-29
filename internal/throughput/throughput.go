// Package throughput measures what the local (brain) lane actually gets
// done — card lw-5, docs/work-board/local-workers-plan.md.
//
// A "local round" is one job the local lane ran on the brain: a finished
// (done or failed) job whose RanWith is the local driver. The package reads
// those out of the agent job store, attaches the engine's own numbers for
// the round's window (Strata's /metrics keeps the last 500 requests with
// their token counts and decode time), and folds them into the two views
// the owner asked for:
//
//   - per hour: jobs finished, tokens in and out;
//   - "1 worker vs 2 workers": rounds split by how many local rounds were
//     running alongside them, with the median per-round decode tok/s, the
//     combined tok/s and jobs/hour for each side.
//
// The same numbers feed the auto guard (guard.go), which drops the worker
// count when two rounds together do no more work than one.
//
// Attribution is by time window, not by request id: the engine sees every
// request (chat included), so a round's tokens are the engine requests that
// completed inside its wall time. That over-counts a round that shares the
// engine with a chat reply and under-counts nothing; the panel says so
// (EngineOK is false for a round whose window fell out of the engine's
// retained request log — the engine keeps ~500 requests, not 24 hours).
package throughput

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// Round is one finished local round, with whatever the engine could tell us
// about it.
type Round struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Status     string    `json:"status"` // done or failed
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	// Wall is the round's own duration (finished - started), the number
	// that matters when comparing 1 and 2 workers on the same work.
	Wall time.Duration `json:"wall_ns"`
	// Slot is the build slot the round leased (card lw-4), nil when the
	// round ran without a lease.
	Slot *int `json:"slot,omitempty"`
	// Concurrency is how many local rounds were running when this one
	// started, itself included: 1 for a solo round, 2+ for a round that
	// shared the engine. It is the axis the 1-vs-2 comparison splits on.
	Concurrency int `json:"concurrency"`
	// PromptTokens and OutputTokens are the engine's counts for the
	// requests inside the round's window.
	PromptTokens int `json:"prompt_tokens"`
	OutputTokens int `json:"output_tokens"`
	// DecodeSec is the engine's decode time inside the window, in
	// seconds — the denominator of TokS.
	DecodeSec float64 `json:"decode_s"`
	// TokS is the round's decode throughput: OutputTokens / DecodeSec.
	TokS float64 `json:"tok_s"`
	// EngineOK is false when the engine's retained request log does not
	// cover the round (it restarts and forgets, and it keeps ~500
	// requests, not a day). Such a round still counts towards jobs/hour
	// and wall time, but never towards a tok/s median.
	EngineOK bool `json:"engine_ok"`
}

// Collect lists the local rounds that finished at or after `since`, oldest
// first. A round with no finished_at (killed, or still winding down) or no
// started_at (a job whose store never recorded one: its wall would be
// meaningless and its window would overlap every other round's) is
// skipped — without both ends there is no window to attribute.
func Collect(st *agentjob.Store, since time.Time) ([]Round, error) {
	jobs, err := st.List()
	if err != nil {
		return nil, err
	}
	out := make([]Round, 0, 16)
	for _, j := range jobs {
		if !isFinishedLocal(j) {
			continue
		}
		start, err1 := parseTime(j.State.StartedAt)
		end, err2 := parseTime(j.State.FinishedAt)
		if err1 != nil || err2 != nil || start.IsZero() || end.IsZero() {
			continue
		}
		if end.Before(since) {
			continue
		}
		r := Round{
			ID:         j.ID,
			Title:      j.Title,
			Status:     j.Status,
			StartedAt:  start.UTC(),
			FinishedAt: end.UTC(),
			Wall:       end.Sub(start),
			Slot:       j.State.Slot,
		}
		if r.Wall < 0 {
			r.Wall = 0
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, k int) bool { return out[i].StartedAt.Before(out[k].StartedAt) })
	AssignConcurrency(out)
	return out, nil
}

// isFinishedLocal reports whether a job is a finished local (brain) round:
// done or failed, and run by the local driver. Cloud rounds (sonnet, opus),
// the igpu helper, photo executors and loopd's loop jobs are not the local
// lane's throughput — the worker count does not cap them.
func isFinishedLocal(j agentjob.Job) bool {
	switch j.Status {
	case agentjob.Done, agentjob.Failed:
	default:
		return false
	}
	return j.RanWith == "" || j.RanWith == "local"
}

// parseTime reads one of the store's RFC3339 timestamps; "" is the zero
// time and no error (the caller skips the round).
func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("agentjob: bad time %q: %w", s, err)
	}
	return t, nil
}

// AssignConcurrency fills in each round's Concurrency: the greatest number
// of local rounds that were running at any moment while this one ran itself
// included. Two overlapping rounds both get 2 — the figure says "this round
// shared the engine", not "the engine was busier when it started".
func AssignConcurrency(rounds []Round) {
	for i := range rounds {
		r := rounds[i]
		best := 1
		// The overlap count only changes at a round's start, so the
		// moments worth checking are this round's start and the starts of
		// the rounds that begin inside it.
		moments := []time.Time{r.StartedAt}
		for k := range rounds {
			if k != i && rounds[k].StartedAt.After(r.StartedAt) && rounds[k].StartedAt.Before(r.FinishedAt) {
				moments = append(moments, rounds[k].StartedAt)
			}
		}
		for _, at := range moments {
			n := 0
			for k := range rounds {
				o := rounds[k]
				if !o.StartedAt.After(at) && o.FinishedAt.After(at) {
					n++
				}
			}
			if n > best {
				best = n
			}
		}
		if best > r.Concurrency {
			rounds[i].Concurrency = best
		}
	}
}

// MetricsWindow is what one engine /metrics scrape gives us about the
// requests it retained.
type MetricsWindow struct {
	// Since is the engine's own "counters start here" timestamp: every
	// request it lists completed at or after it.
	Since time.Time
	// Requests are the retained requests, oldest first.
	Requests []EngineRequest
}

// EngineRequest is one entry of Strata's /metrics "requests" array.
type EngineRequest struct {
	Time         time.Time
	PromptTokens int
	OutputTokens int
	DecodeMS     float64
}

// Engine reads the brain's /metrics. The zero value is usable.
type Engine struct {
	// URL is the engine's metrics endpoint. A non-empty URL wins over
	// BRAIN_METRICS_URL; otherwise the environment supplies the default,
	// else http://127.0.0.1:11434/metrics.
	URL string
	// KeyFile holds the engine's Bearer key (Strata gates /metrics; the
	// llama.cpp rollback engines ignore the header). Empty uses the default
	// key path; an unreadable or empty file sends no Authorization header.
	KeyFile string
	// Key is an already-loaded Bearer key. When non-empty it takes precedence
	// over KeyFile, letting callers reuse the key their server already loaded.
	Key string
	// HTTP client (default 5 s timeout — a dead engine must not stall the
	// panel or the guard).
	HTTP *http.Client
}

const (
	defaultEngineURL  = "http://127.0.0.1:11434/metrics"
	defaultEngineKey  = "/var/lib/jarvis/engine/strata-api-key"
	defaultEngineTOut = 5 * time.Second
)

func (e *Engine) url() string {
	if e.URL != "" {
		return e.URL
	}
	if u := os.Getenv("BRAIN_METRICS_URL"); u != "" {
		return u
	}
	return defaultEngineURL
}

func (e *Engine) keyFile() string {
	if p := os.Getenv("BRAIN_METRICS_KEY_FILE"); p != "" {
		return p
	}
	if e.KeyFile != "" {
		return e.KeyFile
	}
	return defaultEngineKey
}

func (e *Engine) client() *http.Client {
	if e.HTTP != nil {
		return e.HTTP
	}
	return &http.Client{Timeout: defaultEngineTOut}
}

// Window scrapes the engine once. An engine that is down, slow or answers
// with something else is not an error: the caller shows the rounds without
// engine numbers rather than failing the panel.
func (e *Engine) Window(ctx context.Context) (MetricsWindow, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.url(), nil)
	if err != nil {
		return MetricsWindow{}, err
	}
	// Strata content-negotiates /metrics: an openmetrics/text Accept gets
	// the Prometheus rendering (a "#" comment stream that does not parse
	// as JSON), while application/json — or no Accept at all — gets the
	// JSON document this package decodes (requests[], totals). Pinning
	// anything else silently zeroes every round's tok/s (improve-lw5).
	req.Header.Set("Accept", "application/json")
	if e.Key != "" {
		req.Header.Set("Authorization", "Bearer "+e.Key)
	} else if key, err := os.ReadFile(e.keyFile()); err == nil {
		if k := strings.TrimSpace(string(key)); k != "" {
			req.Header.Set("Authorization", "Bearer "+k)
		}
	}
	resp, err := e.client().Do(req)
	if err != nil {
		return MetricsWindow{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return MetricsWindow{}, fmt.Errorf("throughput: engine metrics: %s", resp.Status)
	}
	var raw struct {
		Requests []struct {
			Time         float64 `json:"time"`
			PromptTokens int     `json:"prompt_tokens"`
			OutputTokens int     `json:"output_tokens"`
			DecodeMS     float64 `json:"decode_ms"`
		} `json:"requests"`
		Totals struct {
			Since float64 `json:"since"`
		} `json:"totals"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return MetricsWindow{}, fmt.Errorf("throughput: engine metrics decode: %w", err)
	}
	out := MetricsWindow{}
	if raw.Totals.Since > 0 {
		out.Since = time.Unix(int64(raw.Totals.Since), 0).UTC()
	}
	for _, r := range raw.Requests {
		if r.Time <= 0 {
			continue
		}
		out.Requests = append(out.Requests, EngineRequest{
			Time:         time.Unix(int64(r.Time), 0).UTC(),
			PromptTokens: r.PromptTokens,
			OutputTokens: r.OutputTokens,
			DecodeMS:     r.DecodeMS,
		})
	}
	sort.Slice(out.Requests, func(i, k int) bool { return out.Requests[i].Time.Before(out.Requests[k].Time) })
	return out, nil
}

// Attach fills each round's engine numbers from one metrics window. A round
// the window does not cover (it finished before the engine's retained log
// starts, or no request completed inside it) keeps EngineOK=false and zero
// tokens: the panel and the guard then leave it out of every tok/s figure.
func Attach(rounds []Round, w MetricsWindow) []Round {
	if len(w.Requests) == 0 {
		return rounds
	}
	for i := range rounds {
		r := &rounds[i]
		var prompt, output int
		var decodeMS float64
		matched := false
		for _, q := range w.Requests {
			// A request belongs to the round that was running when it
			// completed: inside the round's wall time (a second of slack
			// at the front for the first token after the claim).
			if q.Time.Before(r.StartedAt.Add(-time.Second)) || q.Time.After(r.FinishedAt) {
				continue
			}
			if !w.Since.IsZero() && q.Time.Before(w.Since) {
				continue
			}
			matched = true
			prompt += q.PromptTokens
			output += q.OutputTokens
			decodeMS += q.DecodeMS
		}
		if !matched {
			continue
		}
		r.PromptTokens = prompt
		r.OutputTokens = output
		r.DecodeSec = decodeMS / 1000
		if r.DecodeSec > 0 && output > 0 {
			r.TokS = float64(output) / r.DecodeSec
		}
		r.EngineOK = true
	}
	return rounds
}

// Hour is one clock hour of local throughput.
type Hour struct {
	// At is the hour's start, UTC, truncated to the hour.
	At time.Time `json:"at"`
	// Jobs is how many local rounds finished in the hour.
	Jobs int `json:"jobs"`
	// PromptTokens and OutputTokens are the engine's totals for those
	// rounds; zero when the engine log did not cover the hour.
	PromptTokens int `json:"prompt_tokens"`
	OutputTokens int `json:"output_tokens"`
	// Parallel is how many of the hour's rounds ran alongside another
	// round (Concurrency > 1) — the 2-worker part of the hour.
	Parallel int `json:"parallel"`
}

// ByHour buckets rounds into clock hours, oldest first, filling every hour
// between the window's start and now (an empty hour is a real zero, not a
// gap the panel has to guess at).
func ByHour(rounds []Round, since, now time.Time) []Hour {
	if len(rounds) == 0 {
		return nil
	}
	trunc := func(t time.Time) time.Time {
		return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, time.UTC)
	}
	first := trunc(rounds[0].FinishedAt)
	if s := trunc(since); s.Before(first) {
		first = s
	}
	byAt := map[time.Time]*Hour{}
	var order []time.Time
	for _, r := range rounds {
		at := trunc(r.FinishedAt)
		h, ok := byAt[at]
		if !ok {
			h = &Hour{At: at}
			byAt[at] = h
			order = append(order, at)
		}
		h.Jobs++
		h.PromptTokens += r.PromptTokens
		h.OutputTokens += r.OutputTokens
		if r.Concurrency > 1 {
			h.Parallel++
		}
	}
	// Walk the whole span so an hour with no rounds is a real zero row,
	// not a hole the panel has to guess at.
	out := make([]Hour, 0, 25)
	for at := first; !at.After(trunc(now)); at = at.Add(time.Hour) {
		h := byAt[at]
		if h == nil {
			h = &Hour{At: at}
		}
		out = append(out, *h)
	}
	return out
}

// Side is one half of the "1 worker vs 2 workers" summary.
type Side struct {
	// Workers is 1 or 2: how many local rounds ran together.
	Workers int `json:"workers"`
	// Rounds is how many rounds are in this side.
	Rounds int `json:"rounds"`
	// MedianTokS is the median per-round decode tok/s over the rounds the
	// engine could measure.
	MedianTokS float64 `json:"median_tok_s"`
	// CombinedTokS is what the side produced per second while it was
	// running: the tokens it produced divided by the wall time it spanned.
	// For a 2-worker side that is the number the 1-worker median must be
	// beaten by (the guard's 115%).
	CombinedTokS float64 `json:"combined_tok_s"`
	// JobsPerHour is the side's finished jobs over the wall time it spanned.
	JobsPerHour float64 `json:"jobs_per_hour"`
	// Wall is the wall time the side's rounds span (first start to last
	// finish); zero when the side is empty.
	Wall time.Duration `json:"wall_ns"`
	// Measured is how many of the rounds had engine numbers.
	Measured int `json:"measured"`
}

// Summary splits rounds into the 1-worker and 2+-worker sides and gives the
// comparison row the owner asked for.
func Summary(rounds []Round) (one, two Side) {
	one = summarize(rounds, func(r Round) bool { return r.Concurrency <= 1 })
	two = summarize(rounds, func(r Round) bool { return r.Concurrency > 1 })
	return
}

func summarize(rounds []Round, keep func(Round) bool) Side {
	var sel []Round
	for _, r := range rounds {
		if keep(r) {
			sel = append(sel, r)
		}
	}
	s := Side{Rounds: len(sel)}
	if len(sel) == 0 {
		return s
	}
	s.Workers = maxConcurrency(sel)
	var toks []float64
	var output int
	first, last := sel[0].StartedAt, sel[0].FinishedAt
	for _, r := range sel {
		if r.StartedAt.Before(first) {
			first = r.StartedAt
		}
		if r.FinishedAt.After(last) {
			last = r.FinishedAt
		}
		output += r.OutputTokens
		if r.EngineOK && r.TokS > 0 {
			toks = append(toks, r.TokS)
			s.Measured++
		}
	}
	s.Wall = last.Sub(first)
	s.MedianTokS = Median(toks)
	if s.Wall > 0 {
		hours := s.Wall.Hours()
		s.JobsPerHour = float64(len(sel)) / hours
		if output > 0 {
			s.CombinedTokS = float64(output) / s.Wall.Seconds()
		}
	}
	return s
}

func maxConcurrency(rounds []Round) int {
	n := 0
	for _, r := range rounds {
		if r.Concurrency > n {
			n = r.Concurrency
		}
	}
	return n
}

// Median returns the median of xs (sorted in place), or 0 for an empty set.
func Median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	sort.Float64s(xs)
	m := len(xs) / 2
	if len(xs)%2 == 1 {
		return xs[m]
	}
	return (xs[m-1] + xs[m]) / 2
}

// Baseline is the 1-worker reference the guard compares against.
type Baseline struct {
	// MedianTokS is the median per-round decode tok/s of the 1-worker
	// rounds in the window.
	MedianTokS float64
	// Samples is how many 1-worker rounds the engine could measure.
	Samples int
}

// BaselineOf builds the 1-worker reference from the last `window` of rounds:
// the median per-round tok/s of the rounds that ran solo. Fewer than
// `minSamples` measured rounds is not a baseline — the guard skips rather
// than compares against noise.
func BaselineOf(rounds []Round, now time.Time, window time.Duration, minSamples int) Baseline {
	cutoff := now.Add(-window)
	var toks []float64
	for _, r := range rounds {
		if r.Concurrency > 1 || r.FinishedAt.Before(cutoff) {
			continue
		}
		if r.EngineOK && r.TokS > 0 {
			toks = append(toks, r.TokS)
		}
	}
	return Baseline{MedianTokS: Median(toks), Samples: len(toks)}
}

// RecentParallel lists the rounds that finished in the last `window` and ran
// alongside at least one other local round — the measurement the guard acts
// on.
func RecentParallel(rounds []Round, now time.Time, window time.Duration) []Round {
	cutoff := now.Add(-window)
	var out []Round
	for _, r := range rounds {
		if r.Concurrency > 1 && !r.FinishedAt.Before(cutoff) {
			out = append(out, r)
		}
	}
	return out
}

// Report is the body of /api/local-throughput.
type Report struct {
	// Since is the start of the window the panel covers.
	Since time.Time `json:"since"`
	// EngineOK is false when the engine's metrics could not be read at
	// all (down, or no key): the rounds are listed without token numbers.
	EngineOK bool `json:"engine_ok"`
	// Rounds are the window's local rounds, oldest first.
	Rounds []Round `json:"rounds"`
	// Hours is the per-hour rollup.
	Hours []Hour `json:"hours"`
	// One and Two are the summary row: what 1 worker got, what 2 did.
	One Side `json:"one_worker"`
	Two Side `json:"two_workers"`
	// Baseline is the 1-worker reference (7 days, the guard's window).
	Baseline Baseline `json:"baseline"`
	// Note explains an empty or partial report ("no local rounds in the
	// last 24 h", "engine metrics unavailable"). Empty when it is fine.
	Note string `json:"note,omitempty"`
}

// MinBaselineSamples is how many measured 1-worker rounds a baseline needs
// before the guard compares against it (card lw-5: skip when fewer than 5).
const MinBaselineSamples = 5

// DefaultWindow is how far back the panel looks.
const DefaultWindow = 24 * time.Hour

// Build assembles the report: collect the window, attach one engine scrape,
// roll it up. A dead engine is not an error — the rounds and the wall-time
// numbers still stand.
func Build(st *agentjob.Store, eng *Engine, now time.Time, window time.Duration) (Report, error) {
	if window <= 0 {
		window = DefaultWindow
	}
	since := now.Add(-window)
	rounds, err := Collect(st, since)
	if err != nil {
		return Report{}, err
	}
	rep := Report{Since: since.UTC(), Rounds: rounds}
	if eng != nil {
		if w, err := eng.Window(context.Background()); err == nil {
			rep.EngineOK = true
			rounds = Attach(rounds, w)
			rep.Rounds = rounds
		} else {
			rep.Note = "engine metrics unavailable: " + err.Error()
		}
	}
	measured := 0
	for _, r := range rounds {
		if r.EngineOK {
			measured++
		}
	}
	if len(rounds) == 0 {
		if rep.Note == "" {
			rep.Note = "no local rounds in the window"
		}
	} else if measured == 0 && rep.EngineOK {
		if rep.Note != "" {
			rep.Note += "; "
		}
		rep.Note += "the engine's retained requests do not cover these rounds"
	}
	rep.Hours = ByHour(rounds, since, now)
	rep.One, rep.Two = Summary(rounds)
	rep.Baseline = BaselineOf(rounds, now, 7*24*time.Hour, MinBaselineSamples)
	return rep, nil
}

// KeyPath is the engine key file the default Engine reads (exported for the
// specs and the deploy docs).
func KeyPath() string {
	if p := os.Getenv("BRAIN_METRICS_KEY_FILE"); p != "" {
		return p
	}
	return defaultEngineKey
}
