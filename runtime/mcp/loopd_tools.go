// loopd_tools.go is loopd's MCP server surface (card m9-5g, M9.5): the
// three tools the server role advertises at POST /mcp — submit, status
// and approve — each reusing the same calls the HTTP API makes. submit
// builds an api.TaskRequest and calls the deps' Submit (the same function
// POST /v1/tasks runs); status reads the store data GET /v1/overview and
// GET /v1/tasks/{id} use (job counts and the running jobs, or one job with
// its approvals); approve validates the hash through
// Store.DecideApproval and acts on the decision through OnApprovalDecided
// with decided_by "mcp".
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/api"
)

// LoopdDeps are the calls the three loopd tools reuse. Store is the
// agentjob store the HTTP API serves; Submit is the deps' Submit function
// (POST /v1/tasks builds an api.TaskRequest and calls it); OnApprovalDecided
// is the loop's HandleApprovalDecided, called after a new approval
// decision (nil leaves the decision recorded but unacted-on, as the API's
// nil callback does).
type LoopdDeps struct {
	Store             *agentjob.Store
	Submit            func(api.TaskRequest) (string, error)
	OnApprovalDecided func(jobID, approvalID string) error
}

// Tools returns the three tools loopd's MCP server advertises: submit,
// status and approve.
func (d *LoopdDeps) Tools() []ServerTool {
	return []ServerTool{d.submitTool(), d.statusTool(), d.approveTool()}
}

// submitTool creates a task through the deps' Submit and answers the new
// task id. title is required; instructions, branch and workspace are
// optional strings.
func (d *LoopdDeps) submitTool() ServerTool {
	return ServerTool{
		Name:        "submit",
		Description: "Create a loopd task and hand it to the loop. Answers the new task id.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"title": {"type": "string", "description": "what the task is"},
				"instructions": {"type": "string", "description": "full instructions for the task"},
				"branch": {"type": "string", "description": "git branch the task works on"},
				"workspace": {"type": "string", "description": "workspace the task runs in"}
			},
			"required": ["title"]
		}`),
		Call: func(_ context.Context, args json.RawMessage) (string, error) {
			var a struct {
				Title        string `json:"title"`
				Instructions string `json:"instructions"`
				Branch       string `json:"branch"`
				Workspace    string `json:"workspace"`
			}
			if err := decodeArgs(args, &a); err != nil {
				return "", err
			}
			if a.Title == "" {
				return "", errors.New("title is required")
			}
			if d.Submit == nil {
				return "", errors.New("submit is not wired")
			}
			id, err := d.Submit(api.TaskRequest{
				Title:        a.Title,
				Instructions: a.Instructions,
				Branch:       a.Branch,
				Workspace:    a.Workspace,
			})
			if err != nil {
				return "", fmt.Errorf("submit: %w", err)
			}
			return id, nil
		},
	}
}

// statusTool reports the store. With no id it answers the summary: the
// job counts by state and the running jobs (the data GET /v1/overview
// builds). With an id it answers that job's title, instructions and state
// plus its approvals — each with its id and hash, so a caller can feed
// them to the approve tool (the data GET /v1/tasks/{id} and
// GET /v1/tasks/{id}/approvals use).
func (d *LoopdDeps) statusTool() ServerTool {
	return ServerTool{
		Name:        "status",
		Description: "Report loopd state. With no id: the job counts by state and the running jobs. With an id: the job's title, instructions and state plus its approvals, each with its id and hash for the approve tool.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"id": {"type": "string", "description": "job id; omit or empty for the overall summary"}
			}
		}`),
		Call: func(_ context.Context, args json.RawMessage) (string, error) {
			var a struct {
				ID string `json:"id"`
			}
			if err := decodeArgs(args, &a); err != nil {
				return "", err
			}
			if a.ID == "" {
				return d.summary()
			}
			return d.jobStatus(a.ID)
		},
	}
}

// summary is the no-id status answer: counts of every stored job by
// status, plus the running jobs by id and title.
func (d *LoopdDeps) summary() (string, error) {
	jobs, err := d.Store.List()
	if err != nil {
		return "", fmt.Errorf("list jobs: %w", err)
	}
	counts := map[string]int{}
	running := []map[string]any{}
	for _, j := range jobs {
		counts[j.Status]++
		if j.Status == agentjob.Running {
			running = append(running, map[string]any{"id": j.ID, "title": j.Title})
		}
	}
	return encodeAnswer(map[string]any{"counts": counts, "running": running})
}

// jobStatus is the one-job status answer: the stored job's title,
// instructions and state, plus its approvals with the id and hash a
// decision needs.
func (d *LoopdDeps) jobStatus(id string) (string, error) {
	job, err := d.Store.Get(id)
	if err != nil {
		return "", fmt.Errorf("job %s: %w", id, err)
	}
	aps, err := d.Store.Approvals(id)
	if err != nil {
		return "", fmt.Errorf("approvals %s: %w", id, err)
	}
	approvals := []map[string]any{}
	for _, a := range aps {
		approvals = append(approvals, map[string]any{
			"id":     a.ID,
			"op_id":  a.OpID,
			"status": a.Status,
			"hash":   a.Hash,
		})
	}
	return encodeAnswer(map[string]any{
		"id":           job.ID,
		"title":        job.Title,
		"instructions": job.Instructions,
		"state":        job.Status,
		"approvals":    approvals,
	})
}

// approveTool decides one parked approval: it validates the decision the
// same way POST /v1/tasks/{id}/approvals does — decision approve or deny,
// the hash equal to the approval's stored hash — records it with
// Store.DecideApproval as decided_by "mcp", and acts on it through
// OnApprovalDecided when the decision is new. A wrong hash or an unknown
// id is an error that changes nothing.
func (d *LoopdDeps) approveTool() ServerTool {
	return ServerTool{
		Name:        "approve",
		Description: "Decide a parked approval of a job. Approve or deny with the approval's hash (from the status tool) so the decision binds to the exact call it covers; records the decision as 'mcp' and acts on it through the loop.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"id": {"type": "string", "description": "job id"},
				"approval_id": {"type": "string", "description": "the approval's id"},
				"decision": {"type": "string", "enum": ["approve", "deny"], "description": "the decision"},
				"hash": {"type": "string", "description": "the approval's stored hash"},
				"note": {"type": "string", "description": "optional note kept with the decision"}
			},
			"required": ["id", "approval_id", "decision", "hash"]
		}`),
		Call: func(_ context.Context, args json.RawMessage) (string, error) {
			var a struct {
				ID         string `json:"id"`
				ApprovalID string `json:"approval_id"`
				Decision   string `json:"decision"`
				Hash       string `json:"hash"`
				Note       string `json:"note"`
			}
			if err := decodeArgs(args, &a); err != nil {
				return "", err
			}
			if a.ID == "" {
				return "", errors.New("id is required")
			}
			if a.ApprovalID == "" {
				return "", errors.New("approval_id is required")
			}
			if a.Decision != "approve" && a.Decision != "deny" {
				return "", errors.New("decision must be approve or deny")
			}
			changed, err := d.Store.DecideApproval(a.ID, a.ApprovalID, a.Hash, "mcp", a.Note, a.Decision == "approve")
			if err != nil {
				return "", fmt.Errorf("decide approval: %w", err)
			}
			if !changed {
				// The approval already carried a decision: the store keeps
				// the first one, nothing is acted on again (as the API
				// answers changed:false).
				return encodeAnswer(map[string]any{"changed": false})
			}
			if d.OnApprovalDecided != nil {
				if err := d.OnApprovalDecided(a.ID, a.ApprovalID); err != nil {
					return "", fmt.Errorf("act on decision: %w", err)
				}
			}
			return encodeAnswer(map[string]any{"changed": true})
		},
	}
}

// decodeArgs unmarshals a tools/call arguments object; empty or null
// arguments decode to the zero value (an argument-less call is valid for
// every tool here).
func decodeArgs(args json.RawMessage, v any) error {
	if len(args) == 0 || string(args) == "null" {
		return nil
	}
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("bad arguments: %w", err)
	}
	return nil
}

// encodeAnswer marshals a tool's answer as indented JSON — readable by
// the MCP client, parseable by any caller.
func encodeAnswer(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode answer: %w", err)
	}
	return string(b), nil
}