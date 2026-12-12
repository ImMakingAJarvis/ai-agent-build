// children.go — card m8-1d: child results. Each terminal child delivers
// exactly one capped result note to its waiting parent, and the parent
// wakes when its last child finishes.
package loop

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// childResultNote is the one note a terminal child delivers to its
// parent (card m8-1d): the child's id and status, a clip500 of its
// summary (done) or error (any other terminal status), and a pointer to
// the child's transcript — its own messages.jsonl in the child's job
// directory — read back with read_archive.
func childResultNote(j agentjob.Job) string {
	body := clip500(j.Error)
	if j.Status == agentjob.Done {
		body = clip500(j.Summary)
	}
	return fmt.Sprintf("[child %s %s] %s Transcript: read_archive(%q, %q)",
		j.ID, j.Status, body, j.ID, "<query>")
}

// childNotePrefix is the start of a child result note: "[child <id> ".
// A parent counts a child as noted when one of its saved user messages
// starts with this prefix, which is what keeps the note at one per
// child.
func childNotePrefix(childID string) string {
	return "[child " + childID + " "
}

// childTerminal is a status in which a child is closed for the task
// tree — the statuses Store.OpenChildren does not count as open.
func childTerminal(status string) bool {
	switch status {
	case agentjob.Done, agentjob.Failed, agentjob.Skipped, agentjob.Parked:
		return true
	}
	return false
}

// userNoteHasPrefix reports whether one of the user messages in msgs
// holds a plain-text note starting with prefix (the other message
// shapes — assistant and tool objects — never match).
func userNoteHasPrefix(msgs []agentjob.LoopMessage, prefix string) bool {
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		var text string
		if err := json.Unmarshal(m.Content, &text); err != nil {
			continue
		}
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

// SweepChildren delivers child results to their waiting parents (card
// m8-1d). For every job that waits on its children (waiting,
// wait_reason child), each child in a terminal status (done, failed,
// skipped, parked) that is not yet noted gets exactly one result note
// appended to the parent's message log — the "[child <id> " prefix keeps
// a later sweep from delivering the same child twice. When no children
// are open any more, the parent goes ready with an empty wait reason and
// is resubmitted, so it wakes on its notes. Step calls it before it
// picks work, like the approval sweep.
func (l *Loop) SweepChildren() error {
	jobs, err := l.deps.Store.List()
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if j.Status != agentjob.Waiting || j.WaitReason != agentjob.WaitChild {
			continue
		}
		if err := l.sweepOneParent(j.ID); err != nil {
			return err
		}
	}
	return nil
}

// sweepOneParent notes every terminal child of one waiting parent and,
// with none left open, wakes it.
func (l *Loop) sweepOneParent(parentID string) error {
	msgs, err := l.deps.Store.Messages(parentID)
	if err != nil {
		return err
	}
	children, err := l.deps.Store.Children(parentID)
	if err != nil {
		return err
	}
	for _, c := range children {
		if !childTerminal(c.Status) || userNoteHasPrefix(msgs, childNotePrefix(c.ID)) {
			continue
		}
		if err := l.appendUserNote(parentID, childResultNote(c)); err != nil {
			return err
		}
	}
	open, err := l.deps.Store.OpenChildren(parentID)
	if err != nil {
		return err
	}
	if open > 0 {
		return nil // still has open children: it keeps waiting on them
	}
	// Re-read the state before writing: the job may have changed between
	// the List above and now (the same pattern as the child park in
	// HandleOpDone).
	j, err := l.deps.Store.Get(parentID)
	if err != nil {
		return err
	}
	st := j.State
	st.Status = agentjob.Ready
	st.WaitReason = ""
	if err := l.deps.Store.SetStatus(parentID, st); err != nil {
		return err
	}
	return l.Submit(parentID)
}
