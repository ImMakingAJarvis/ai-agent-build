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
//
// Owner first (mu-8 × pq-2, Nathan 2026-12-14): with several users the
// picker is two-level. Within a band it first picks the OWNER whose turn
// it is (least recently served — owner clock below), then, inside that
// owner's work, the epic group pq-2 would pick. Round-robin over epics
// alone would give a user with five live epics five times the share of a
// user with one; fairness is between people first, between epics inside
// one person's work. The per-user priority bump (mu-8) applies at the
// owner level; per_epic_parallel and back-off are unchanged.
package agentjob

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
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

// The queue's own pq-2 settings live in settingsDir (settings.go, card
// pq-1), next to the jobs, and go through the settings seam (card pgq-8):
// served (last claim time per group) and per_epic_parallel (the group cap),
// named here as setting names — the paths are the seam's business. Separate
// from the dashboard's <dataDir>/settings.json (internal/settings): the
// store stays self-contained per the card.
const (
	settingServed          = "served"
	settingOwnersServed    = "owners_served"
	settingPerEpicParallel = "per_epic_parallel"
)

// The path helpers below seed corrupt/legacy files in tests; production
// code reads and writes these settings only through the seam.
func (s *Store) servedPath() string  { return s.settingPath(settingServed) }
func (s *Store) perEpicPath() string { return s.settingPath(settingPerEpicParallel) }

// ownersServedPath is the owner round-robin clock (mu-8 × pq-2): last
// claim time per owner, written by the same claims that stamp served.
func (s *Store) ownersServedPath() string {
	return s.settingPath(settingOwnersServed)
}

// DefaultPerEpicParallel is the per-group parallel cap a fresh install
// runs with (plan pq-2: "per_epic_parallel (setting, default 2)").
const DefaultPerEpicParallel = 2

// PerEpicParallel returns the per-group parallel cap. A missing or
// invalid file answers the default — the cap is a preference, never a
// wedge.
func (s *Store) PerEpicParallel() int {
	b, err := s.getSetting(settingPerEpicParallel)
	if err != nil || b == nil {
		return DefaultPerEpicParallel
	}
	var n int
	if err := json.Unmarshal(b, &n); err != nil || n < 1 {
		return DefaultPerEpicParallel
	}
	return n
}

// writeSettings writes v to a path under the settings dir, creating the
// dir if needed (writeJSON itself does not mkdir). Tests seed corrupt and
// legacy files with it; production code goes through the seam.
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
	return s.putSetting(settingPerEpicParallel, n)
}

// ServedTimes returns the last claim time per group — the round-robin
// clock (plan pq-2). A missing file answers empty (every group never
// served); a corrupt file is an error the callers treat as empty.
func (s *Store) ServedTimes() (map[string]time.Time, error) {
	b, err := s.getSetting(settingServed)
	if err != nil {
		return nil, err
	}
	return decodeClock(b)
}

// OwnerServedTimes returns the last claim time per owner — the owner
// round-robin clock. Same file rules as ServedTimes.
func (s *Store) OwnerServedTimes() (map[string]time.Time, error) {
	b, err := s.getSetting(settingOwnersServed)
	if err != nil {
		return nil, err
	}
	return decodeClock(b)
}

// decodeClock decodes a name → RFC3339 time map (the served / owners_served
// shape). Empty bytes answer empty — nothing served yet; unparseable entries
// are skipped; a corrupt file is an error the callers treat as empty.
func decodeClock(b []byte) (map[string]time.Time, error) {
	if len(b) == 0 {
		return map[string]time.Time{}, nil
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

// markServed records that j was just claimed: its epic group's clock
// (pq-2) and its owner's clock (mu-8 × pq-2). Both read-modify-writes go
// through updateSetting, so the whole cycle holds settings/.lock: a burst
// of concurrent claims (the loop's workers, the cloud lane) serialises
// there instead of dropping each other's stamps — pgq-8's 50-claim test.
// A failure is not fatal — the claim stands, the turn simply stays where it
// was; a corrupt clock file is rewritten from here.
func (s *Store) markServed(j Job, now time.Time) error {
	gerr := s.updateSetting(settingServed, func(cur []byte) (any, error) {
		served, err := decodeClock(cur)
		if err != nil {
			served = map[string]time.Time{}
		}
		served[j.Group()] = now.UTC()
		return served, nil
	})
	oerr := s.updateSetting(settingOwnersServed, func(cur []byte) (any, error) {
		owners, err := decodeClock(cur)
		if err != nil {
			owners = map[string]time.Time{}
		}
		owners[users.Resolve(j.Owner)] = now.UTC()
		return owners, nil
	})
	if oerr != nil {
		return oerr
	}
	return gerr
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
	_, err := s.update(id, Event{Kind: EventBackoff, Detail: map[string]any{"reason": reason}}, func(j *Job) error {
		if j.Status != Ready {
			return ErrNoChange
		}
		step := j.BackoffStep
		j.State.NotBefore = now.Add(backoffDuration(step)).UTC().Format(time.RFC3339)
		j.State.NotBeforeReason = reason
		j.State.BackoffStep = step + 1
		return nil
	})
	return err
}

// ClearBackoff clears one job's back-off fields (manual clear, or its
// resource came back).
func (s *Store) ClearBackoff(id string) error {
	_, err := s.update(id, Event{Kind: EventBackoffCleared}, func(j *Job) error {
		if j.NotBefore == "" && j.NotBeforeReason == "" && j.BackoffStep == 0 {
			return ErrNoChange
		}
		j.State.NotBefore = ""
		j.State.NotBeforeReason = ""
		j.State.BackoffStep = 0
		return nil
	})
	return err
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

// groupSlot is one (owner, epic group) pair's best candidate and its pick
// comparison values: band rank (asc), owner clock (asc; zero = never
// served = first), effective priority (desc: the job's priority plus the
// owner's per-user bump), group last-served time (asc).
type groupSlot struct {
	best   Job
	group  string
	rank   int
	owner  time.Time
	prio   int
	served time.Time
}

// slotKey keys a slot by owner and epic group: two owners working in the
// same epic each get their own turn.
func slotKey(j Job) string { return users.Resolve(j.Owner) + "\x1f" + j.Group() }

// groupOrder builds each candidate (owner, group) slot and returns the
// slot keys in picker order: better band first; then the owner whose turn
// it is (owner clock — the later of the owner's last claim,
// owners_served.json, and last start, mu-8's derived clock — oldest
// first); then effective priority ("priority still wins across groups"
// inside one owner's work); then the group served least recently. Ties
// keep List order, so the result is deterministic.
func (s *Store) groupOrder(cands, jobs []Job) ([]string, map[string]groupSlot, error) {
	rank, err := s.bandRank()
	if err != nil {
		return nil, nil, err
	}
	served, err := s.ServedTimes()
	if err != nil {
		served = map[string]time.Time{} // a corrupt clock must not wedge the picker
	}
	ownerServed, err := s.OwnerServedTimes()
	if err != nil {
		ownerServed = map[string]time.Time{}
	}
	fair := fairnessFactsFor(jobs)
	var order []string
	best := map[string]groupSlot{}
	for _, j := range cands {
		k := slotKey(j)
		if _, seen := best[k]; seen {
			continue
		}
		owner := users.Resolve(j.Owner)
		clock := ownerServed[owner]
		if t := fair.lastStarted[owner]; t.After(clock) {
			clock = t
		}
		order = append(order, k)
		best[k] = groupSlot{
			best:   j,
			group:  j.Group(),
			rank:   rank[EffectiveClass(j.Class, j.Source)],
			owner:  clock,
			prio:   j.Priority + fair.bump[owner],
			served: served[j.Group()], // zero = never served = oldest
		}
	}
	sortSlots(order, best)
	return order, best, nil
}

// slotLess is the picker comparison: band, owner turn, effective
// priority, group last-served.
func slotLess(a, b groupSlot) bool {
	if a.rank != b.rank {
		return a.rank < b.rank
	}
	if !a.owner.Equal(b.owner) {
		return a.owner.Before(b.owner)
	}
	if a.prio != b.prio {
		return a.prio > b.prio
	}
	return a.served.Before(b.served)
}

// sortSlots orders slot keys by slotLess, keeping first-seen order on ties.
func sortSlots(order []string, best map[string]groupSlot) {
	for i := 1; i < len(order); i++ {
		for j := i; j > 0 && slotLess(best[order[j]], best[order[j-1]]); j-- {
			order[j], order[j-1] = order[j-1], order[j]
		}
	}
}

// pickGrouped chooses among runnable candidates (plan pq-2, owner first
// per mu-8): slots whose epic group is at the per-epic cap are skipped;
// across the rest the order is groupOrder's (band → owner turn →
// effective priority → group last-served); within the chosen slot the
// first candidate in List order wins. running counts the group's
// in-flight jobs (claimed or running) across the whole store, all owners.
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
	for _, k := range order {
		if running[best[k].group] >= limit {
			continue
		}
		// best[g].best is the group's first candidate — List order
		// within the group (band → priority → age).
		j := best[k].best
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
	bySlot := map[string][]Job{}
	for _, c := range cands {
		bySlot[slotKey(c)] = append(bySlot[slotKey(c)], c)
	}
	out := make([]Job, 0, len(cands))
	for _, k := range order {
		out = append(out, bySlot[k]...)
	}
	return out, nil
}
