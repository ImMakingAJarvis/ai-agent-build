// Package api is loopd's HTTP layer (M4.1). This file (card ELR-104,
// M4.2d) adds NewSubmit: the POST /v1/tasks creation path with the
// submit checks — the task's worktree is created before the job is
// added to the store, and a branch another live task already uses is
// refused (the API answers 409).
package api

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/router"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/workspace"
)

// worktreeBase is the ref the task worktrees are cut from when the
// caller passes an empty base: the repo's current HEAD.
const worktreeBase = "HEAD"

// NewSubmit builds the Deps.Submit path with the submit checks (card
// ELR-104, M4.2d). base is the ref the worktrees are cut from (the
// runtime config's workspace.base; empty defaults to HEAD) — since the
// shared-mainline J3 the repo is the bare store at LOOPD_REPO, whose
// HEAD names no branch, so the deploy passes origin/main here exactly
// like the claim path does:
//
//   - it refuses the task when another job in the store that is not
//     done, failed or stopped (the store's parked status) has the same
//     Branch, and when ws.Create reports workspace.ErrBranchInUse (the
//     branch is checked out in a worktree the store does not know) —
//     both as an error wrapping ErrConflict, so the API answers 409;
//   - it generates the branch loop/<id> when the request names none;
//   - it Create()s the worktree — or, when the request names an existing
//     directory as Workspace (card m9-3a), uses that directory as the
//     task's workspace and creates no worktree — sets Spec.Workspace to
//     the workspace's path, adds the job to the store and calls
//     loopSubmit(id) — a nil loopSubmit (a server without a loop) leaves
//     the job ready in the store.
//
// It also runs the router's submit-time steps (card m9-4f): before
// store.Ingest, router.Pick decides the job being built from the routes
// table and the fast classifier (TaskRequest carries no routing fields,
// so nothing is explicit here), and the decision's non-zero fields —
// Capability, WantModel, Class, Priority — go into the Spec, so the
// stored spec already carries its routing. A job nothing matched keeps
// the default: class build, no capability, no model pin.
//
// Any error after a worktree this submit created exists removes it again
// before the error is returned; a workspace the request named belongs to
// the caller and is never removed.
func NewSubmit(store *agentjob.Store, ws *workspace.Manager, routes []config.Route, base string, loopSubmit func(jobID string) error) func(TaskRequest) (string, error) {
	if base == "" {
		base = worktreeBase
	}
	return func(req TaskRequest) (string, error) {
		id, err := newTaskID()
		if err != nil {
			return "", err
		}
		branch := req.Branch
		if branch == "" {
			branch = "loop/" + id
		}
		if other, err := liveBranchJob(store, branch); err != nil {
			return "", err
		} else if other != "" {
			return "", fmt.Errorf("%w: branch %s is used by live job %s", ErrConflict, branch, other)
		}
		ctx := context.Background()
		var path string
		if req.Workspace != "" {
			// Card m9-3a: the request names an existing directory (the
			// task runner's card worktree) — use it as-is.
			fi, err := os.Stat(req.Workspace)
			if err != nil {
				return "", fmt.Errorf("workspace %s: %w", req.Workspace, err)
			}
			if !fi.IsDir() {
				return "", fmt.Errorf("workspace %s: not a directory", req.Workspace)
			}
			path = req.Workspace
		} else {
			path, err = ws.Create(ctx, id, branch, base)
			if err != nil {
				if errors.Is(err, workspace.ErrBranchInUse) {
					return "", fmt.Errorf("%w: branch %s is checked out in another worktree", ErrConflict, branch)
				}
				return "", err
			}
		}
		// Rollback removes the worktree this submit created; a failed
		// remove is reported alongside the original error. A workspace
		// the request named (m9-3a) is not this submit's to remove.
		rollback := func(err error) error {
			if req.Workspace != "" {
				return err
			}
			if rerr := ws.Remove(ctx, id); rerr != nil {
				err = fmt.Errorf("%v (worktree rollback: %v)", err, rerr)
			}
			return err
		}
		spec := agentjob.Spec{
			ID:           id,
			Title:        req.Title,
			Instructions: req.Instructions,
			Branch:       branch,
			Workspace:    path,
			Acceptance:   req.Acceptance,
			DependsOn:    req.DependsOn,
			Driver:       "loop",
			Source:       "api",
			CreatedAt:    time.Now().UTC(),
		}
		// Card m9-4f: the router's steps 1-3 run at submit. Step 1 is a
		// no-op here — TaskRequest carries no routing fields — so the
		// routes table (step 2) and the fast classifier (step 3) fill
		// the decision, and its non-zero fields go into the Spec before
		// the job is stored. Step 4 (the brain) is the first tick's.
		if d, ok := router.Pick(agentjob.Job{Spec: agentjob.Spec{
			Title:        req.Title,
			Instructions: req.Instructions,
		}}, routes); ok {
			if d.Capability != "" {
				spec.Capability = d.Capability
			}
			if d.Model != "" {
				spec.WantModel = d.Model
			}
			if d.Class != "" {
				spec.Class = d.Class
			}
			if d.Priority != 0 {
				spec.Priority = d.Priority
			}
		}
		// Nothing matched: the job runs on the default local model,
		// class build (the pre-m9-4f behaviour).
		if spec.Class == "" {
			spec.Class = agentjob.ClassBuild
		}
		if _, err := store.Ingest(spec); err != nil {
			return "", rollback(err)
		}
		if loopSubmit != nil {
			if err := loopSubmit(id); err != nil {
				return "", rollback(err)
			}
		}
		return id, nil
	}
}

// liveBranchJob returns the id of a job that is not finished or stopped
// and already uses branch, or "" when no live job holds it: done,
// failed, skipped and parked (the plan's "stopped") free their branch,
// every other status (ready, claimed, running, paused, waiting) holds
// it. An empty branch never conflicts.
func liveBranchJob(store *agentjob.Store, branch string) (string, error) {
	if branch == "" {
		return "", nil
	}
	jobs, err := store.List()
	if err != nil {
		return "", fmt.Errorf("list jobs: %w", err)
	}
	for _, j := range jobs {
		if j.Branch != branch {
			continue
		}
		switch j.Status {
		case agentjob.Done, agentjob.Failed, agentjob.Skipped, agentjob.Parked:
		default:
			return j.ID, nil
		}
	}
	return "", nil
}
