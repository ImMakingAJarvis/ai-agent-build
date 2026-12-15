package agentjob

import (
	"os"
	"os/user"
	"path/filepath"
)

// Event kinds — the vocabulary of everything that happens to a job. A
// mutator names the event it raises (the Store's create/update seam, card
// pgq-7); the kind says what happened, Detail carries the specifics.
//
// The events are carried but not stored: the event log that records them
// hangs off the same seam (a later card). They exist here so every write
// path already has the one event to emit, and the log lands without
// touching a mutator again.
const (
	// Arrival and re-work.
	EventIngested    = "ingested"     // job landed in the store
	EventRefreshed   = "refreshed"    // finished job re-triggered with new instructions
	EventEdited      = "edited"       // title/instructions rewritten
	EventSpecChanged = "spec_changed" // one spec field rewritten (field/from/to)

	// The run.
	EventClaimed  = "claimed"  // a worker took it
	EventStarted  = "started"  // the round is running
	EventYielded  = "yielded"  // the round parked itself on results
	EventWaiting  = "waiting"  // parked on something (yield or error queue)
	EventResult   = "result"   // a result arrived for a WaitOn corr
	EventWoken    = "woken"    // a waiting job went back to ready
	EventUnparked = "unparked" // error-queue wake without results

	// The ending.
	EventFinished = "finished" // done
	EventFailed   = "failed"
	EventSkipped  = "skipped"
	EventRequeued = "requeued" // back to ready after a run

	// The owner's hand on the queue.
	EventHeld      = "held"
	EventReleased  = "released"
	EventPaused    = "paused"
	EventStopped   = "stopped"
	EventRestarted = "restarted"

	// Dependencies.
	EventDepBlocked      = "dep_blocked"
	EventDepUnblocked    = "dep_unblocked"
	EventNightlyEnqueued = "nightly_enqueued"

	// Recovery and health.
	EventBackoff        = "backoff"         // resource skip, wait doubled
	EventBackoffCleared = "backoff_cleared" // resources came back
	EventCheckpoint     = "checkpoint"      // a resumable point was written
	EventRecovered      = "recovered"       // owner process gone, job re-queued

	// Faults (raised by the reader of a write, not by the writer).
	EventLeaseExpired = "lease_expired"
	EventLegacyLease  = "legacy_lease"
	EventStaleWrite   = "stale_write"
	EventDispatched   = "dispatched"

	// Housekeeping.
	EventBackfilled  = "backfilled"
	EventPurged      = "purged"
	EventNodeDrained = "node_drained"
)

// Event is one thing that happened to a job: Kind is one of the Event*
// constants, Detail the specifics (field/from/to for a spec change, the
// worker/lane/round for a claim, ...). Detail is optional.
type Event struct {
	Kind   string         `json:"kind"`
	Detail map[string]any `json:"detail,omitempty"`
}

// statusKinds maps a status the job moves to onto the event it raises.
// A status with no entry (claimed — the worker names that one itself — and
// any future status) raises nothing until someone names it.
var statusKinds = map[string]string{
	Ready:   EventRequeued,
	Done:    EventFinished,
	Failed:  EventFailed,
	Skipped: EventSkipped,
	Running: EventStarted,
	Waiting: EventWaiting,
	Parked:  EventStopped,
	Paused:  EventPaused,
}

// DeriveKind is the event a status change raises, for callers that only
// know the before and after (the write seam fills an empty Event.Kind with
// it). from is the job's status before, to after; the result is "" when the
// status did not change or has no event of its own — no status change, no
// event.
func DeriveKind(from, to string) string {
	if from == to {
		return ""
	}
	return statusKinds[to]
}

// Actor names who made a change: JARVIS_WORKER_ID when the runtime sets it
// (the cloud lane's workers, the loop's dispatch), else this process —
// "<binary>:<user>@<host>", which is enough to tell two boxes' agents
// apart in a log.
func Actor() string {
	if w := os.Getenv("JARVIS_WORKER_ID"); w != "" {
		return w
	}
	bin := "agent"
	if len(os.Args) > 0 && os.Args[0] != "" {
		if b := filepath.Base(os.Args[0]); b != "" && b != "." {
			bin = b
		}
	}
	who := "?"
	if u, err := user.Current(); err == nil && u.Username != "" {
		who = u.Username
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "localhost"
	}
	return bin + ":" + who + "@" + host
}

// specEvent is the spec_changed event of one field changing from one value
// to another (multi-field setters name the fields and pass slices).
func specEvent(field string, from, to any) Event {
	return Event{
		Kind:   EventSpecChanged,
		Detail: map[string]any{"field": field, "from": from, "to": to},
	}
}
