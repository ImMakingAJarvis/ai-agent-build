package dashboard

import "strings"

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
