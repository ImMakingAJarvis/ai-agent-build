// spawn_task (ELR-1, M8.1b, card m8-1b-spawn-tool): turns a packed brief
// into one new child job. The parent calls it with a brief the parent
// wrote for the child — a self-contained instruction, never the parent's
// history. The tool ingests one new job in the same store: driver loop,
// parent_id the parent's job id, root_id the parent's root, want_model
// and priority from the args (the parent's when absent), workspace
// inherited, and the packed brief as the child's instructions. The op
// finishes immediately; the tool never waits on the child.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
)

// spawnChildMax is how many child suffixes spawn_task tries before giving
// up on finding a free child id.
const spawnChildMax = 100

// SpawnTask is the spawn_task tool (card m8-1b-spawn-tool).
type SpawnTask struct {
	Store *agentjob.Store
	// Map renders the parent's workspace into a repo map that the
	// child's brief ends with (card m8-6e-brief); nil leaves the brief
	// as the packed brief alone.
	Map func(root string) (string, error)
}

// NewSpawnTask wires the tool to the store.
func NewSpawnTask(store *agentjob.Store) *SpawnTask {
	return &SpawnTask{Store: store}
}

func (SpawnTask) Spec() ops.Spec {
	return ops.Spec{
		Name: "spawn_task",
		Description: "Spawn one child job from a packed brief: a self-contained " +
			"instruction the child starts with, plus optional input references, " +
			"model and priority. Finishes at once; the child runs on its own.",
		Schema: schema(map[string]any{
			"brief": map[string]any{
				"type":        "string",
				"description": "the self-contained instruction for the child",
			},
			"inputs": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "optional input references the child should read",
			},
			"model": map[string]any{
				"type":        "string",
				"description": "optional model the child wants; the parent's when absent",
			},
			"priority": map[string]any{
				"type":        "integer",
				"description": "optional priority; the parent's when absent",
			},
		}, "brief"),
		Class:      ops.Normal,
		ExpectFast: true,
	}
}

// Run ingests the child and returns "spawned <child id>". It never waits
// on the child. When Map is set and the parent has a workspace, the map
// of that workspace ends the child's brief (best-effort: a failed map
// never blocks the spawn, card m8-6e-brief).
func (t *SpawnTask) Run(_ context.Context, c ops.Call, _ func()) ops.Result {
	var a struct {
		Brief    string   `json:"brief"`
		Inputs   []string `json:"inputs"`
		Model    string   `json:"model"`
		Priority int      `json:"priority"`
	}
	if err := json.Unmarshal(c.Args, &a); err != nil {
		return fail(fmt.Errorf("spawn_task args: %w", err))
	}
	if a.Brief == "" {
		return fail(fmt.Errorf("brief is required"))
	}
	parent, err := t.Store.Get(c.JobID)
	if err != nil {
		return fail(err)
	}
	root := parent.RootID
	if root == "" {
		root = parent.ID
	}
	// The child id is <parent id>-c1, -c2, ...: the first number whose
	// job is not already in the store.
	var childID string
	for n := 1; n <= spawnChildMax; n++ {
		id := fmt.Sprintf("%s-c%d", c.JobID, n)
		if _, err := t.Store.Get(id); err != nil {
			childID = id
			break
		}
	}
	if childID == "" {
		return fail(fmt.Errorf("spawn_task: too many children of %s", c.JobID))
	}
	wantModel := parent.WantModel
	if a.Model != "" {
		wantModel = a.Model
	}
	priority := parent.Priority
	if a.Priority != 0 {
		priority = a.Priority
	}
	// The repo map is best-effort (card m8-6e-brief): an error or empty
	// text is skipped and the child gets the packed brief alone.
	brief := packBrief(a.Brief, a.Inputs)
	if t.Map != nil && parent.Workspace != "" {
		if mapText, merr := t.Map(parent.Workspace); merr == nil && mapText != "" {
			brief += "\n\n" + mapText
		}
	}
	child := agentjob.Spec{
		ID:           childID,
		Instructions: brief,
		Driver:       agentjob.DriverLoop,
		Class:        parent.Class,
		ParentID:     parent.ID,
		RootID:       root,
		Workspace:    parent.Workspace,
		WantModel:    wantModel,
		Priority:     priority,
	}
	if _, err := t.Store.Ingest(child); err != nil {
		return fail(err)
	}
	return done("spawned " + childID)
}

// packBrief packs the brief and its input references into the child's
// instructions: the brief, and when inputs is non-empty a blank line,
// "Inputs (read these):" and one "- <input>" line per input.
func packBrief(brief string, inputs []string) string {
	if len(inputs) == 0 {
		return brief
	}
	var b strings.Builder
	b.WriteString(brief)
	b.WriteString("\n\nInputs (read these):")
	for _, in := range inputs {
		b.WriteString("\n- " + in)
	}
	return b.String()
}
