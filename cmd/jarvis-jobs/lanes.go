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
	"strings"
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
	switch driver {
	case "haiku", "sonnet", "opus":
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

// lanePools returns the pools a lane serves (card pgq-18, Design §3). A
// pool outside the set is never offered to that lane, which is how a test
// pool (driver "pgqtest", or any driver no machine serves) stays out of
// agent-run's queue:
//
//	""      every pool — the pre-split loop and one-off tooling
//	local   brain, igpu — this machine's two engines
//	cloud   cloud — the paid API drivers
//
// `-pool` overrides the table for nodes and tests.
func lanePools(lane string) []string {
	switch lane {
	case laneLocal:
		return []string{agentjob.PoolBrain, agentjob.PoolIGPU}
	case laneCloud:
		return []string{agentjob.PoolCloud}
	default:
		return []string{agentjob.PoolBrain, agentjob.PoolIGPU, agentjob.PoolCloud}
	}
}

// parsePools splits a `-pool p1,p2` list into pool names. Empty entries are
// dropped; an empty list means "no override".
func parsePools(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// jobPool is the pool a job needs (agentjob.PoolFor: driver and tags).
func jobPool(j agentjob.Job) string { return agentjob.PoolFor(j.Spec) }

// inPools reports whether pool is in the set (a nil or empty set is "any").
func inPools(pools []string, pool string) bool {
	if len(pools) == 0 {
		return true
	}
	for _, p := range pools {
		if p == pool {
			return true
		}
	}
	return false
}
