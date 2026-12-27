package planner

import (
	"sort"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planworker"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

// HeldReason parks a planning job until a window opens. The job store is the
// planner's queue: a parked job survives any crash and no other runner takes
// it.
const HeldReason = "waiting for the planning window (night, or Run planning now)"

// IsNight reports whether a model runs only in a planning window.
func IsNight(reg *registry.File, id string) bool {
	m, ok := reg.Get(id)
	return ok && m.Window == registry.WindowPlanning
}

// HoldForWindow parks job until the next window. It keeps a job that has
// already run as it is, so a redelivered message cannot plan twice.
func HoldForWindow(store *agentjob.Store, sp agentjob.Spec) error {
	if _, err := store.Get(sp.ID); err != nil {
		if !sp.HasTag(agentjob.TagPlanWorker) {
			sp.Tags = append(sp.Tags, agentjob.TagPlanWorker)
		}
		if _, err := store.Ingest(sp); err != nil {
			return err
		}
	}
	j, err := store.Get(sp.ID)
	if err != nil || j.Status != agentjob.Ready {
		return err
	}
	return store.Hold(sp.ID, HeldReason)
}

// Waiting lists the planning jobs for model, oldest first within a priority.
// A job the owner released by hand is ready again with nobody to run it, so
// it counts too once the queue has had a minute to park it.
func Waiting(store *agentjob.Store, model string, now time.Time) ([]agentjob.Job, error) {
	jobs, err := store.List()
	if err != nil {
		return nil, err
	}
	var out []agentjob.Job
	for _, j := range jobs {
		held := j.Status == agentjob.Parked && j.Held && j.HeldReason == HeldReason
		loose := j.Status == agentjob.Ready && agentjob.PlanWorkerOwned(j) && now.Sub(j.CreatedAt) > time.Minute
		if !held && !loose {
			continue
		}
		if strings.TrimSpace(j.Instructions) == "" {
			if j, err = store.Get(j.ID); err != nil {
				continue
			}
		}
		if pj, err := planworker.Parse(j.Instructions); err == nil && pj.ModelID == model {
			out = append(out, j)
		}
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Priority != out[b].Priority {
			return out[a].Priority > out[b].Priority
		}
		return out[a].CreatedAt.Before(out[b].CreatedAt)
	})
	return out, nil
}
