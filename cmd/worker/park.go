package main

// Engine-down parking for plan jobs (2026-12-14, fix-plan-review-bot-plan-
// 1797287312-1). A local plan job dispatched while the brain is out (voice
// swap window, redeploy, maintenance) fails with a connection error; the
// eq-3 transient rule waits for /health for up to 5 min and retries once.
// When the engine stays down past that wait the job used to fail into the
// error queue even though nothing was broken — the 2026-12-14 voice window
// missed the 5-min deadline by 89 s. Now, when the failure is transient and
// the engine still does not answer /health after the wait, the job is put
// back on its queue and retried when the engine returns — the same
// convention agent-run follows (jarvis-jobs keeps a job ready while its
// driver's engine is down, BackoffEngineDown).
//
// Parking is bounded: each park costs one transient health wait (~5 min),
// and past maxEngineDownParks the job fails into the error queue as before,
// so a permanently dead engine still surfaces instead of looping forever.

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// maxEngineDownParks is how many times a plan job may be put back on the
// queue because the engine was down before the worker reports it as failed.
const maxEngineDownParks = 3

// engineDownParkKey is the payload counter that tracks the parks. It rides
// in the republished message, so a worker restart cannot lose it.
const engineDownParkKey = "engine_down_parks"

// engineDownParks returns the number of times msg has already been parked
// for an engine-down window (0 when never parked).
func engineDownParks(msg queue.Message) int {
	n, _ := strconv.Atoi(msg.Payload[engineDownParkKey])
	if n < 0 {
		return 0
	}
	return n
}

// shouldParkEngineDown reports whether a failed local plan job should be
// parked (put back on the queue) instead of failed: the planner is local,
// the error looks like an engine that is restarting or down, the engine
// still does not answer /health after the transient wait, and the job has
// not exhausted its parks.
func shouldParkEngineDown(err error, local, probeOK bool, parks int) bool {
	return err != nil && local && errq.IsTransient(err.Error(), local) && !probeOK && parks < maxEngineDownParks
}

// reparkPlanJob publishes msg back to its queue with the park counter set
// to park, so the job runs again once the engine is back. The original
// delivery is acked by the caller; priority and CreatedAt ride along.
func reparkPlanJob(conn *queue.Conn, msg queue.Message, park int) error {
	switch msg.Type {
	case queue.VoiceQueue, queue.FixQueue, queue.ImageQueue, queue.CodingQueue, queue.BackgroundQueue:
	default:
		return fmt.Errorf("unknown queue %q — cannot republish", msg.Type)
	}
	if conn == nil {
		return errors.New("no broker connection")
	}
	m := msg
	if m.Payload == nil {
		m.Payload = map[string]string{}
	}
	m.Payload[engineDownParkKey] = strconv.Itoa(park)
	return conn.Publish(m, msg.Type+".default")
}