package dashboard

import (
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// untitled is shown when a job has neither a title nor an id (a job
// always has an id, so this is a backstop, not a path).
const untitled = "(untitled)"

// displayTitle is the title a job is shown by. Title is optional in the
// job store: a child spawned through spawn_task (runtime/tools/spawn.go)
// carries only its brief and no title, so its job.json holds
// "title": "" and every view that prints the title prints nothing. In
// the Workers panel that is an empty link — a comma-separated list with
// invisible entries — so the id is the fallback: unique, always present,
// and the reader can act on it. The store keeps the empty title; this is
// presentation only.
func displayTitle(title, id string) string {
	if t := strings.TrimSpace(title); t != "" {
		return t
	}
	if id == "" {
		return untitled
	}
	return id
}

// jobTitles indexes a loaded job list by id -> stored title, so a view can
// name a job it did not load as a row (a side-task's parent). The callers
// already hold the whole store in hand, so this is a map build, never a
// second read.
func jobTitles(jobs []agentjob.Job) map[string]string {
	titles := make(map[string]string, len(jobs))
	for _, j := range jobs {
		titles[j.ID] = j.Title
	}
	return titles
}

// jobLabel is the title a triage list shows for one job. The pile pages
// (/parked, /failed) print the id as a link and the title under it, so an
// empty title is not merely terse — it is a blank line under a link the
// reader cannot act on any more than they could without it. Those jobs are
// side-tasks: spawn_task writes "title": "" and puts the whole brief in
// instructions, and every one of them opens with the same boilerplate
// ("Fix side-task. Your parent job's tool call failed…"), so the brief's
// first line would fill the row with identical text and say nothing about
// which job this one belongs to. The parent does: it is unique, and it is
// where the failure being fixed actually happened. So the chain is the
// stored title, else the parent's title (or the parent's id when that
// parent is itself untitled), else the job's own id.
//
// One level only — a side-task of a side-task names its immediate parent and
// stops, which keeps the label one line and the lookup a single map hit.
func jobLabel(j agentjob.Job, titles map[string]string) string {
	if t := strings.TrimSpace(j.Title); t != "" {
		return t
	}
	if p := strings.TrimSpace(j.ParentID); p != "" {
		if pt := strings.TrimSpace(titles[p]); pt != "" {
			return "side-task of " + pt
		}
		return "side-task of " + p
	}
	return displayTitle(j.Title, j.ID)
}
