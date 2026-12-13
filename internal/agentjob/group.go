// group.go — epic heads, round-robin and back-off (plan pq-2,
// docs/work-board/parallel-queue-plan.md).
//
// The queue used to be one order for everyone: band, priority, age — so a
// big epic that queued first ran to the end before the next epic's first
// card got a turn. The picker now groups runnable jobs by epic (Spec.Group),
// serves the group that was served least recently first (the clock is
// settings/served.json, written on every claim), and keeps at most
// PerEpicParallel of a group's jobs in flight. A job skipped because its
// resource is down (engine, game hold, runtime hold) is backed off —
// not_before set, 5m then doubling to a 30m cap — instead of being
// re-scanned and re-probed on every poll.
package agentjob

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Group returns the job's round-robin group (plan pq-2): the Epic field
// when set; else the id prefix before the first "-<digit>" — which is also
// the Plane project prefix for Plane-referencing ids, so "T2I-3" → "T2I",
// "livekit-3" → "livekit", "pf-2" → "pf"; else the job id itself, so a
// one-off (no "-<n>" suffix) is its own group.
func (sp Spec) Group() string {
	if sp.Epic != "" {
		return sp.Epic
	}
	for i := 0; i < len(sp.ID)-1; i++ {
		if sp.ID[i] == '-' && sp.ID[i+1] >= '0' && sp.ID[i+1] <= '9' {
			return sp.ID[:i]
		}
	}
	return sp.ID
}

// settingsDir is where the queue's own settings live, next to the jobs
// (plan pq-2): served.json (last claim time per group) and
// per_epic_parallel.json (the group cap). Separate from the dashboard's
// <dataDir>/settings.json (internal/settings): the store stays
// self-contained per the card.
func (s *Store) settingsDir() string { return filepath.Join(s.dir, "settings") }
func (s *Store) servedPath() string  { return filepath.Join(s.settingsDir(), "served.json") }
func (s *Store) perEpicPath() string { return filepath.Join(s.settingsDir(), "per_epic_parallel.json") }

// DefaultPerEpicParallel is the per-group parallel cap a fresh install
// runs with (plan pq-2: "per_epic_parallel (setting, default 2)").
const DefaultPerEpicParallel = 2

// PerEpicParallel returns the per-group parallel cap. A missing or
// invalid file answers the default — the cap is a preference, never a
// wedge.
func (s *Store) PerEpicParallel() int {
	b, err := os.ReadFile(s.perEpicPath())
	if err != nil {
		return DefaultPerEpicParallel
	}
	var n int
	if err := json.Unmarshal(b, &n); err != nil || n < 1 {
		return DefaultPerEpicParallel
	}
	return n
}

// writeSettings writes v to a path under the settings dir, creating the
// dir if needed (writeJSON itself does not mkdir).
func (s *Store) writeSettings(path string, v any) error {
	if err := os.MkdirAll(s.settingsDir(), 0o755); err != nil {
		return err
	}
	return writeJSON(path, v)
}

// SetPerEpicParallel persists the cap (n must be ≥ 1).
func (s *Store) SetPerEpicParallel(n int) error {
	if n < 1 {
		return fmt.Errorf("per_epic_parallel must be >= 1, got %d", n)
	}
	return s.writeSettings(s.perEpicPath(), n)
}

// ServedTimes returns the last claim time per group — the round-robin
// clock (plan pq-2). A missing file answers empty (every group never
// served); a corrupt file is an error the callers treat as empty.
func (s *Store) ServedTimes() (map[string]time.Time, error) {
	b, err := os.ReadFile(s.servedPath())
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]time.Time{}, nil
		}
		return nil, err
	}
	var raw map[string]string
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	out := make(map[string]time.Time, len(raw))
	for g, v := range raw {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			out[g] = t
		}
	}
	return out, nil
}

// markServed records that a job of group was just claimed. A failure is
// not fatal — the claim stands, the group's turn simply stays where it
// was; a corrupt clock file is rewritten from here.
func (s *Store) markServed(group string, now time.Time) error {
	served, err := s.ServedTimes()
	if err != nil {
		served = map[string]time.Time{}
	}
	served[group] = now.UTC()
	return s.writeSettings(s.servedPath(), served)
}

// Back-off reasons (plan pq-2). The engine-down reason carries the driver
// ("engine-down:local") so an engine-healthy check clears exactly the jobs
// that waited on that engine. Brain-hold and needs-brain-busy are not
// back-off reasons: they clear the moment the holder ends and the next
// poll re-probes, so a timer would only add latency.
const (
	BackoffEngineDown  = "engine-down"
	BackoffGameHold    = "game-hold"
	BackoffRuntimeHold = "runtime-hold"
)

const (
	backoffBase = 5 * time.Minute
	backoffMax  = 30 * time.Minute
)

// backoffDuration is the wait after step skips: 5m, then doubling to the
// 30m cap (5m, 10m, 20m, 30m, 30m, ...).
func backoffDuration(step int) time.Duration {
	d := backoffBase
	for i := 0; i < step && d < backoffMax; i++ {
		d *= 2
	}
	if d > backoffMax {
		d = backoffMax
	}
	return d
}

// NotBeforeTime parses the job's not_before. Unset or unparseable answers
// false — an unreadable back-off never wedges the queue.
func (st State) NotBeforeTime() (time.Time, bool) {
	if st.NotBefore == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, st.NotBefore)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// MarkBackoff records a resource skip on a ready job (plan pq-2):
// not_before = now + backoffDuration(step) (5m, doubling to the 30m cap),
// the reason, and the step count. Non-ready jobs are left alone; a second
// skip doubles the wait.
func (s *Store) MarkBackoff(id, reason string, now time.Time) error {
	j, err := s.Get(id)
	if err != nil {
		return err
	}
	if j.Status != Ready {
		return nil
	}
	step := j.BackoffStep
	j.State.NotBefore = now.Add(backoffDuration(step)).UTC().Format(time.RFC3339)
	j.State.NotBeforeReason = reason
	j.State.BackoffStep = step + 1
	return s.setState(id, j.State)
}

// ClearBackoff clears one job's back-off fields (manual clear, or its
// resource came back).
func (s *Store) ClearBackoff(id string) error {
	j, err := s.Get(id)
	if err != nil {
		return err
	}
	if j.NotBefore == "" && j.NotBeforeReason == "" && j.BackoffStep == 0 {
		return nil
	}
	j.State.NotBefore = ""
	j.State.NotBeforeReason = ""
	j.State.BackoffStep = 0
	return s.setState(id, j.State)
}

// ClearBackoffs clears the back-off of every ready job whose reason is one
// of reasons — the "resources came back" path (an engine-healthy check, a
// hold that ended). One List walk for the whole set; answers how many jobs
// it cleared.
func (s *Store) ClearBackoffs(reasons ...string) (int, error) {
	if len(reasons) == 0 {
		return 0, nil
	}
	want := make(map[string]bool, len(reasons))
	for _, r := range reasons {
		want[r] = true
	}
	jobs, err := s.List()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, j := range jobs {
		if j.Status == Ready && want[j.NotBeforeReason] {
			if err := s.ClearBackoff(j.ID); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

// readyCandidates filters jobs to the runnable set the picker may offer:
// ready, not excluded, not task-runner-owned, keep(j) (the caller's driver
// filter), dependencies done, and not_before passed. List order (band →
// priority → age) is preserved, so a group's first candidate is its best.
func (s *Store) readyCandidates(jobs []Job, exclude map[string]bool, keep func(Job) bool, now time.Time) []Job {
	status := make(map[string]string, len(jobs))
	for _, j := range jobs {
		status[j.ID] = j.Status
	}
	var out []Job
	for _, j := range jobs {
		if j.Status != Ready || exclude[j.ID] || TaskRunnerOwned(j.ID) || !keep(j) {
			continue
		}
		ok := true
		for _, d := range j.DependsOn {
			if status[d] != Done {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		if t, ok := j.NotBeforeTime(); ok && now.Before(t) {
			continue
		}
		out = append(out, j)
	}
	return out
}

// groupSlot is a group's best candidate and its pick comparison values:
// band rank (asc), priority (desc), last-served time (asc; zero = never
// served = oldest).
type groupSlot struct {
	best   Job
	rank   int
	prio   int
	served time.Time
}

// groupOrder builds each candidate group's slot and returns the groups in
// picker order: better band first, then priority ("priority still wins
// across groups" — an urgent fix outranks a build even when round-robin
// favours the build's group), then least-recently-served. Ties keep List
// order, so the result is deterministic.
func (s *Store) groupOrder(cands, jobs []Job) ([]string, map[string]groupSlot, error) {
	rank, err := s.bandRank()
	if err != nil {
		return nil, nil, err
	}
	served, err := s.ServedTimes()
	if err != nil {
		served = map[string]time.Time{} // a corrupt clock must not wedge the picker
	}
	var order []string
	best := map[string]groupSlot{}
	for _, j := range cands {
		g := j.Group()
		if _, seen := best[g]; !seen {
			order = append(order, g)
			best[g] = groupSlot{
				best:   j,
				rank:   rank[EffectiveClass(j.Class, j.Source)],
				prio:   j.Priority,
				served: served[g], // zero = never served = oldest
			}
		}
	}
	sortSlots(order, best)
	return order, best, nil
}

// sortSlots orders group names by their slots (asc rank, desc priority,
// asc served), keeping first-seen order on ties.
func sortSlots(order []string, best map[string]groupSlot) {
	for i := 1; i < len(order); i++ {
		for j := i; j > 0; j-- {
			a, b := best[order[j]], best[order[j-1]]
			if a.rank < b.rank ||
				(a.rank == b.rank && a.prio > b.prio) ||
				(a.rank == b.rank && a.prio == b.prio && a.served.Before(b.served)) {
				order[j], order[j-1] = order[j-1], order[j]
				continue
			}
			break
		}
	}
}

// pickGrouped chooses among runnable candidates (plan pq-2): groups at the
// per-epic cap are skipped; across the rest the better band, then priority,
// wins, and ties break by least-recently-served (round-robin over
// served.json); within the chosen group the first candidate in List order
// (band → priority → age) wins. running counts the group's in-flight jobs
// (claimed or running) across the whole store.
func (s *Store) pickGrouped(cands, jobs []Job, now time.Time) (*Job, error) {
	if len(cands) == 0 {
		return nil, nil
	}
	order, best, err := s.groupOrder(cands, jobs)
	if err != nil {
		return nil, err
	}
	limit := s.PerEpicParallel()
	running := map[string]int{}
	for _, j := range jobs {
		if j.Status == Claimed || j.Status == Running {
			running[j.Group()]++
		}
	}
	for _, g := range order {
		if running[g] >= limit {
			continue
		}
		// best[g].best is the group's first candidate — List order
		// within the group (band → priority → age).
		j := best[g].best
		return &j, nil
	}
	return nil, nil
}

// orderReady flattens the candidates in picker group order — the whole
// list, capped groups included (the overview is a view, not the picker:
// their jobs run when the cap clears). ListReadyLoop uses it so the panel
// names the jobs in the order loopd will run them (plan pq-2).
func (s *Store) orderReady(cands, jobs []Job) ([]Job, error) {
	if len(cands) == 0 {
		return nil, nil
	}
	order, _, err := s.groupOrder(cands, jobs)
	if err != nil {
		return nil, err
	}
	byGroup := map[string][]Job{}
	for _, c := range cands {
		byGroup[c.Group()] = append(byGroup[c.Group()], c)
	}
	out := make([]Job, 0, len(cands))
	for _, g := range order {
		out = append(out, byGroup[g]...)
	}
	return out, nil
}
