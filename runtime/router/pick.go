package router

import (
	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
)

// Pick decides a work item in the router's order: the job's explicit fields win as-is (Capability or WantModel set -> the decision is final for that field; Class or Priority set -> they are kept), then the routes table fills what is empty, then the fast classifier fills what is still empty. ok is false only when the job ended with no capability, model, class or priority at all - then the first tick asks the brain.
//
// "Set" means the zero value for the field: an empty Capability, WantModel
// or Class, or Priority 0 (the store's convention: 0 = not pinned, n > 0 =
// the owner's order; Priority works the same way — 0 = the submitter left
// it alone).
func Pick(job agentjob.Job, routes []config.Route) (Decision, bool) {
	// Step 1 — the submitter's explicit fields are final for their field.
	d := Decision{
		Capability: job.Capability,
		Model:      job.WantModel,
		Class:      job.Class,
		Priority:   job.Priority,
	}

	// Step 2 — the routes table fills what is still empty; only the
	// winning rule's non-empty action fields are considered (Match's own
	// contract).
	if rd, ok := Match(routes, job); ok {
		fill(&d, rd)
	}

	// Step 3 — the fast classifier fills what is still empty; it answers
	// strong signals only, so an ambiguous job stays untouched here.
	if fd, ok := FastClassify(job.Title, job.Instructions); ok {
		fill(&d, fd)
	}

	// Step 4 is the caller's: a job that ended with nothing at all
	// (ok == false) goes to the brain at its first tick.
	return d, d.Capability != "" || d.Model != "" || d.Class != "" || d.Priority != 0
}

// fill copies every non-empty field of src into dst where dst is still
// empty; explicit (already-set) fields are never overwritten.
func fill(dst *Decision, src Decision) {
	if dst.Capability == "" {
		dst.Capability = src.Capability
	}
	if dst.Model == "" {
		dst.Model = src.Model
	}
	if dst.Class == "" {
		dst.Class = src.Class
	}
	if dst.Priority == 0 {
		dst.Priority = src.Priority
	}
}