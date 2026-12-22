// slotlease.go — build-slot leases for local rounds (card lw-4,
// docs/agent-lanes.md step 3).
//
// A local round needs one of the engine's build slots (config/runtime.yaml
// `slots` minus `chat_slot`). resourced owns the count and hands out the
// leases; the runner takes one right after it claims the job and releases
// it when the round ends, however it ends. A round whose owner process
// dies with the lease still out is reclaimed on the next dispatch
// (Store.StaleLeases) — the same dead-owner rule a claim follows.
//
// Two ways the lease is NOT taken, both fail open rather than wedge the
// queue: a round that is not on the brain (photo code runs in the swap
// window with the engine down; the iGPU helper and the cloud drivers are
// other devices), and a box where resourced has no pool at all (no runtime
// config, or the broker is down) — then the local_workers count is the
// only cap, and the dispatcher checked it before handing the job out.

package agentjob

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/brainlease"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/photo"
)

// releaseTimeout bounds the release call at the end of a round: the round
// is over, so a slow broker must not hold the loop up.
const releaseTimeout = 10 * time.Second

// SlotRound reports whether a round runs on the brain and so needs one of
// its build slots: the local driver (an empty driver is local), on a job
// that is not photo code.
func SlotRound(j Job, driver string) bool {
	if j.HasTag(photo.Tag) {
		return false
	}
	return driver == "" || driver == "local"
}

// TakeSlot acquires one build-slot lease for the round and records it on
// the job's state (lease id, the engine slot it drew, and how many local
// rounds were already running — lw-5's panel splits by that). It returns
// the release func, or an error when resourced has slots and denied this
// round one: the caller puts the job back and the dispatcher polls again.
func (r *Runner) TakeSlot(ctx context.Context, id, driver string) (func(), error) {
	noop := func() {}
	j, err := r.Store.Get(id)
	if err != nil {
		return noop, err
	}
	if !SlotRound(j, driver) {
		return noop, nil
	}
	c := r.Leases
	if c == nil {
		c = &brainlease.Client{}
	}
	pool := c.Pool(ctx)
	if !pool.OK {
		// No pool: resourced is down or has no runtime config. The worker
		// count still caps concurrency; say so and run.
		log.Printf("agentjob: %s: no brain-slot pool (resourced %s) — running without a lease", id, brainlease.URL())
		return noop, nil
	}
	rounds, _ := r.Store.LocalRounds()
	atStart := 0
	for _, r := range rounds {
		if r.ID != id {
			atStart++
		}
	}
	res := c.Acquire(ctx, "job:"+id, "agent-round", id)
	if !res.Granted {
		return noop, fmt.Errorf("no build slot: %s", res.Reason)
	}
	slot := res.Lease.Slot
	if err := r.Store.RecordBrainLease(id, res.Lease.ID, slot, atStart); err != nil {
		log.Printf("agentjob: %s: record slot lease: %v", id, err)
	}
	return func() {
		rel, cancel := context.WithTimeout(context.Background(), releaseTimeout)
		defer cancel()
		if err := c.Release(rel, res.Lease.ID); err != nil {
			log.Printf("agentjob: %s: release build slot %s: %v", id, res.Lease.ID, err)
		}
	}, nil
}
