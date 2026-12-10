// submit.go adds the submit_task tool (ELR-1, M9.7, card m9-7c): the
// tool that turns a plan into tasks. The model calls it once per card;
// each call creates a real runtime task through the same path as
// POST /v1/tasks — cmd/loopd (card m9-7g) wires api.NewSubmit into
// SubmitTask, so a chat-created task gets the worktree, the
// branch-conflict check and the loop hand-off of an API task.
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/api"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
)

// toolNameSubmit is the tool's name on the wire; both the spec and the
// turn loop use it so they cannot drift apart.
const toolNameSubmit = "submit_task"

// SubmitFunc creates one runtime task and returns its id. cmd/loopd
// (card m9-7g) passes api.NewSubmit(store, ws, routes, loop.Submit),
// so chat-created tasks get the worktree, the branch-conflict check
// and the loop hand-off of an API task.
type SubmitFunc func(req api.TaskRequest) (string, error)

// submitTaskSchema is the JSON schema the tool's arguments follow:
// title and instructions are required; acceptance and depends_on are
// string lists. branch and workspace are deliberately absent — the
// model does not pick branches.
const submitTaskSchema = `{
  "type": "object",
  "properties": {
    "title": {"type": "string"},
    "instructions": {"type": "string"},
    "acceptance": {"type": "array", "items": {"type": "string"}},
    "depends_on": {"type": "array", "items": {"type": "string"}}
  },
  "required": ["title", "instructions"]
}`

// SubmitTask executes the submit_task tool calls the model makes.
type SubmitTask struct {
	submit SubmitFunc
}

// NewSubmitTask returns a SubmitTask over f.
func NewSubmitTask(f SubmitFunc) *SubmitTask {
	return &SubmitTask{submit: f}
}

// Spec is the tool declaration sent to the model.
func (t *SubmitTask) Spec() engine.ToolSpec {
	return engine.ToolSpec{
		Name:        toolNameSubmit,
		Description: "Create one runtime task from a plan card. Returns the new task id.",
		Schema:      json.RawMessage(submitTaskSchema),
	}
}

// Call parses the model's arguments, rejects an empty title or
// instructions, creates the task and returns its id. A branch conflict
// (api.ErrConflict from the submit path) comes back as an error the
// model can read: the branch is used by a live job, reword or drop it.
func (t *SubmitTask) Call(ctx context.Context, args json.RawMessage) (string, error) {
	var req api.TaskRequest
	if err := json.Unmarshal(args, &req); err != nil {
		return "", fmt.Errorf("submit_task: arguments: %w", err)
	}
	req.Title = strings.TrimSpace(req.Title)
	req.Instructions = strings.TrimSpace(req.Instructions)
	if req.Title == "" {
		return "", errors.New("submit_task: title is required")
	}
	if req.Instructions == "" {
		return "", errors.New("submit_task: instructions are required")
	}
	id, err := t.submit(req)
	if err != nil {
		if errors.Is(err, api.ErrConflict) {
			return "", fmt.Errorf("submit_task: %w - the branch is used by a live job, reword or drop the branch", err)
		}
		return "", fmt.Errorf("submit_task: %w", err)
	}
	return id, nil
}
