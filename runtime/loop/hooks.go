// The hook wiring of the tick (card ELR-132, M4.9c): a PreToolUse hook
// may stop a tool call before it starts (tick.startOp) and a Stop hook
// may hold a task back from the finish step (tick). Both run through the
// hooks.Runner built from .claude/settings.json (card ELR-131); a nil
// runner in Deps leaves the loop exactly as it ran before.
package loop

import (
	"encoding/json"
	"strings"
)

// stopBlockNotePrefix marks the user note the loop appends when a Stop
// hook blocks the finish step. The loop counts these notes in the job's
// message log to learn how many Stop blocks the task has already
// survived (stopBlocks) — counted from the log rather than held in
// memory, the same way trailingBad counts the runtime notes, so a
// restart cannot reset the count.
const stopBlockNotePrefix = "[stop hook] "

// stopBlockNote renders the user note for one Stop hook block: the
// prefix, the hook's reason, and the instruction the model needs to get
// the hook to let go.
func stopBlockNote(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "the Stop hook blocked the finish"
	}
	return stopBlockNotePrefix + reason + ". Continue the task; the finish is blocked until the hook lets it through."
}

// stopBlocks counts the Stop hook blocks the job has already survived:
// every user message in the job's log whose note starts with
// stopBlockNotePrefix. A tick that passes the hook ends the job, so the
// cumulative count is the consecutive count (card ELR-132).
func (l *Loop) stopBlocks(jobID string) (int, error) {
	msgs, err := l.deps.Store.Messages(jobID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		var note string
		if err := json.Unmarshal(m.Content, &note); err != nil {
			continue
		}
		if strings.HasPrefix(note, stopBlockNotePrefix) {
			n++
		}
	}
	return n, nil
}
