package main

// lanes.go — dispatch lanes (docs/agent-lanes.md). agent-run used to be
// the only consumer of the job store, so a sonnet round and a local round
// could never overlap: 9.3 h of sonnet rounds in the week to 2026-11-30
// ran with the brain idle beside them. With split lanes agent-run takes
// the local lane and scripts/agent-cloud takes the cloud lane; each lane
// has its own running marker and signal files, and the needs-brain tag
// keeps benches and gates exclusive.

import (
	"path/filepath"
	"strconv"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

const (
	laneLocal = "local"
	laneCloud = "cloud"
)

func validLane(l string) bool { return l == "" || l == laneLocal || l == laneCloud }

// laneOf is the lane a driver belongs to: the paid API drivers run on the
// cloud lane; everything that runs on this machine (local, igpu,
// superagent, photo) on the local lane.
func laneOf(driver string) string {
	// The paid drivers are the registry's location:cloud models
	// (agentjob.IsCloudDriver). This used to be a hand-written list of
	// three, so fable — a registry cloud executor since PR #363 — mapped to
	// the local lane and its jobs waited for a consumer that would run them
	// on the wrong model (imp-20261214-adb1d2).
	if agentjob.IsCloudDriver(driver) {
		return laneCloud
	}
	return laneLocal
}

// laneSignalDir is where a lane's runner polls its signal files. The
// default lane ("") and the local lane keep $JARVIS_CONF itself — the
// paths jarvis-chat and the dashboard already write — so agent-run is
// unchanged. The cloud lane uses $JARVIS_CONF/lanes/cloud, or
// $JARVIS_CONF/lanes/cloud-<n> for worker n of a multi-worker cloud lane
// (card pq-1): each worker's Stop/pause/restart signals reach only that
// worker's round. The local lane does the same for its extra workers
// (card lw-4): worker 0 (and the single-worker default) keeps $CONF, so
// today's agent-run round is unchanged; workers 1..N poll
// $CONF/lanes/local-<n>.
func laneSignalDir(lane string, worker int) string {
	conf := confDir()
	if conf == "" || lane == "" {
		return conf
	}
	if lane == laneLocal {
		if worker > 0 {
			return filepath.Join(conf, "lanes", lane+"-"+strconv.Itoa(worker))
		}
		return conf
	}
	if worker > 0 {
		return filepath.Join(conf, "lanes", lane+"-"+strconv.Itoa(worker))
	}
	return filepath.Join(conf, "lanes", lane)
}

// brainHoldFile is the brain-hold marker path (agentjob.BrainHoldFile).
func brainHoldFile() string { return agentjob.BrainHoldFile() }

// brainHolder returns the id of the job that holds or has reserved the
// brain, or "" (agentjob.Store.BrainHolder).
func brainHolder(store *agentjob.Store) string { return store.BrainHolder(time.Now()) }

// brainJobRunning returns a claimed or running job that uses the brain —
// agent-run's local rounds, loopd's loop jobs and the task-runner's cards
// (which record no driver) — or "".
func brainJobRunning(store *agentjob.Store) string { return store.BrainJobRunning("") }

// takeBrainHold takes the brain-hold marker for a needs-brain job on the
// cloud lane (agentjob.Store.TakeBrainHold). With brain work still
// running, held names it and the marker stays as a reservation: no new
// local round or task-runner card starts, so the job gets the brain as
// soon as the running work drains. Any other job or lane is a no-op.
func takeBrainHold(store *agentjob.Store, id, lane string) (release func(), held string, err error) {
	noop := func() {}
	if lane != laneCloud {
		return noop, "", nil
	}
	j, err := store.Get(id)
	if err != nil || !j.HasTag(agentjob.TagNeedsBrain) {
		return noop, "", nil
	}
	return store.TakeBrainHold(id)
}

// otherBrainUse is what keeps a needs-brain cloud job from being offered:
// another job holding or reserving the brain. Running brain work does not
// block the offer — the run takes the hold as a reservation and waits for
// it to drain (exit 3), so a stream of short local jobs cannot starve it.
func otherBrainUse(store *agentjob.Store, id string) string {
	if h := brainHolder(store); h != "" && h != id {
		return h
	}
	return ""
}

// Dispatch pools (card jobs-lanes-and-next-wait). A pool names the worker
// class a job needs, and the dispatch contract routes every doorbell to
// "<pool>.<affinity>" (internal/queue/dispatch.go), so the pool is the
// half of the routing key a lane decides.
//
// The table is the whole of a lane's reach: a lane offers exactly the
// pools named here, in this order, and nothing else. A pool that is not
// in the table — a test pool such as pgqtest, or one another machine
// invented — is never offered to a lane worker, so a stray test publish
// cannot wake agent-run and take a job off the real queue.
const (
	PoolBrain = "brain"
	PoolIGPU  = "igpu"
	PoolCloud = "cloud"
)

// lanePools is the lane→pool table. The unset lane ("") takes every
// pool: one agent-run, as before the split, serves whatever this machine
// can run. The local lane takes the two pools that run on this machine;
// the cloud lane takes only the API drivers.
var lanePools = map[string][]string{
	"":        {PoolBrain, PoolIGPU, PoolCloud},
	laneLocal: {PoolBrain, PoolIGPU},
	laneCloud: {PoolCloud},
}

// poolsForLane returns the pools a lane offers, in subscription order.
// A lane that is not in the table gets nothing: the caller then
// subscribes to no doorbell rather than guessing at a reach.
func poolsForLane(lane string) []string { return lanePools[lane] }

// laneServesPool reports whether a lane offers a pool. This is the gate
// that keeps a pool outside the table — pgqtest above all — away from a
// lane worker.
func laneServesPool(lane, pool string) bool {
	for _, p := range lanePools[lane] {
		if p == pool {
			return true
		}
	}
	return false
}

// laneAffinity is the affinity a lane's worker binds to alongside "any"
// and its own node when it carries no $JARVIS_NODE. Affinity narrows by
// device, not by lane — the lane has already narrowed by pool — so a
// lane whose worker IS this box binds the box affinity (the jobs table
// default), and a lane with no box of its own takes anything.
var laneAffinity = map[string]string{
	"":        "any",
	laneLocal: "box",
	laneCloud: "any",
}

// DefaultAffinityForLane returns the affinity key a lane maps to; the
// second result is false for a lane that is not in the table. It is what
// `jarvis-jobs db default-affinity <lane>` prints and what
// doorbellAffinities subscribes to beside "any" and the node.
func DefaultAffinityForLane(lane string) (string, bool) {
	a, ok := laneAffinity[lane]
	return a, ok
}

// doorbellAffinities is the set of affinity keys a lane worker listens
// on, deduplicated and in a fixed order: the catch-all, the lane's
// default, then this worker's own node. A job published for any of them
// reaches this worker; a job bound to some other node does not.
func doorbellAffinities(lane, node string) []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range []string{"any", func() string { a, _ := DefaultAffinityForLane(lane); return a }(), node} {
		if a == "" || seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	return out
}
