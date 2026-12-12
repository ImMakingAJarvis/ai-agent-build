// Package router decides where a work item runs (M9.4, cards m9-4a..i).
package router

import (
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
)

// Decision is where a work item runs: the capability it is (empty = a plain model round), the model that should serve it (empty = the runtime's default local model) and its queue position.
type Decision struct {
	Capability string
	Model      string
	Class      string
	Priority   int
}

// Match runs the routes table against the job: the first route whose Tags intersect the job's tags or whose Keywords occur in the job's title+instructions (case-insensitive) wins; its non-empty action fields fill the decision. ok is false when no route matches.
func Match(routes []config.Route, job agentjob.Job) (Decision, bool) {
	text := strings.ToLower(job.Title + "\n" + job.Instructions)
	for _, r := range routes {
		if !routeFires(r, job.Tags, text) {
			continue
		}
		return Decision{Capability: r.Capability, Model: r.Model, Class: r.Class, Priority: r.Priority}, true
	}
	return Decision{}, false
}

func routeFires(r config.Route, tags []string, text string) bool {
	for _, rt := range r.Tags {
		for _, jt := range tags {
			if strings.EqualFold(rt, jt) {
				return true
			}
		}
	}
	for _, k := range r.Keywords {
		if k != "" && strings.Contains(text, strings.ToLower(k)) {
			return true
		}
	}
	return false
}
