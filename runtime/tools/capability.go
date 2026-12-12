// capability (ELR-1, M6.4c): the tool a loop task calls to run a
// capability (image.generate, audio.transcribe, ...) and block until its
// Result — or the deadline — arrives. It publishes the existing v2
// capability envelope (message.go) to cap.<capability> with the op id as
// correlation id and the task's reply queue (card m6-4a) as ReplyTo, then
// waits on the loop's per-op waiter (card m6-4b); the Result's artifact
// paths land in the tool message, so the task can read them next.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
)

// CapDeadline is the capability op's deadline: it covers the swap-window
// bracket and a long generation; a Long op has no runner deadline, so
// this is the only one.
const CapDeadline = 2 * time.Hour

// CapabilityTool is the capability tool (card m6-4c): it publishes the v2
// envelope to cap.<capability> and waits for the Result on the task's
// reply queue. loopd sets the closures; the tests supply fakes.
type CapabilityTool struct {
	// Publish is one publish to cap.<capability>; loopd sets the closure.
	Publish func(ctx context.Context, capability string, m queue.Message) error
	// Wait is the loop's AttachCapResult (card m6-4b): the per-op waiter
	// channel and its cancel function.
	Wait func(jobID, opID string, deadline time.Time) (<-chan queue.Result, func())
	// ArtifactsRoot is the default out_dir root, e.g.
	// ~/.local/share/jarvis/artifacts; the op's out_dir is <root>/<job-id>
	// unless the args give one.
	ArtifactsRoot string
}

// Spec is the tool's spec: class Long, because the op must outlive a swap
// window — a Long op has no runner deadline; the envelope's deadline
// (CapDeadline) and the M8.5 stall rule govern it instead.
func (t *CapabilityTool) Spec() ops.Spec {
	return ops.Spec{
		Name: "capability",
		Description: "Run a capability (e.g. image.generate, audio.transcribe) " +
			"and wait for its Result. May take minutes: a GPU capability " +
			"runs in the brain's swap window.",
		Schema: schema(map[string]any{
			"capability": map[string]any{
				"type":        "string",
				"description": "the capability to run, e.g. image.generate or audio.transcribe",
			},
			"input": map[string]any{
				"type":        "object",
				"description": "capability-specific arguments (a free-form JSON object)",
			},
			"input_refs": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "paths (files or directories) the worker reads",
			},
			"out_dir": map[string]any{
				"type":        "string",
				"description": "where the worker writes its artifacts (default: the artifacts root + job id)",
			},
			"location": map[string]any{
				"type":        "string",
				"description": "pin the work to a device: gpu, igpu, cpu or remote:<host>",
			},
		}, "capability"),
		Class: ops.Long,
	}
}

// Run publishes the v2 envelope for one capability op and blocks until
// its Result (or the deadline) arrives; the op is cancelled with the
// context. An empty capability or undecodable args fail without
// publishing.
func (t *CapabilityTool) Run(ctx context.Context, c ops.Call, progress func()) ops.Result {
	var a struct {
		Capability string         `json:"capability"`
		Input      map[string]any `json:"input"`
		InputRefs  []string       `json:"input_refs"`
		OutDir     string         `json:"out_dir"`
		Location   string         `json:"location"`
	}
	if err := json.Unmarshal(c.Args, &a); err != nil {
		return ops.Result{Status: agentjob.OpFailed, Error: "capability args: " + err.Error()}
	}
	if a.Capability == "" {
		return ops.Result{Status: agentjob.OpFailed, Error: "capability: no capability named"}
	}
	outDir := a.OutDir
	if outDir == "" && t.ArtifactsRoot != "" {
		outDir = filepath.Join(t.ArtifactsRoot, c.JobID)
	}
	if outDir == "" {
		return ops.Result{Status: agentjob.OpFailed, Error: "no out_dir for the capability artifacts"}
	}
	deadline := time.Now().Add(CapDeadline)
	msg := queue.Message{
		ID:            c.OpID,
		SchemaVersion: 2,
		Capability:    a.Capability,
		CorrelationID: c.OpID,
		ReplyTo:       queue.TaskReplyQueue(c.JobID),
		WakeJob:       c.JobID,
		Input:         a.Input,
		InputRefs:     a.InputRefs,
		OutDir:        outDir,
		Location:      a.Location,
		Deadline:      &deadline,
	}
	if err := t.Publish(ctx, a.Capability, msg); err != nil {
		return ops.Result{Status: agentjob.OpFailed, Error: "publish: " + err.Error()}
	}
	ch, cancel := t.Wait(c.JobID, c.OpID, deadline)
	defer cancel()
	select {
	case r := <-ch:
		return CapabilityResultToOps(r)
	case <-ctx.Done():
		return ops.Result{Status: agentjob.OpCancelled}
	}
}

// CapabilityResultToOps maps a capability Result to the op's result
// (exported: card m6-4e reuses it). An ok Result carries the summary,
// the worker (and the model, when set) and the artifact paths — the
// paths are what the task reads next.
func CapabilityResultToOps(r queue.Result) ops.Result {
	switch r.Status {
	case queue.ResultOK:
		var b strings.Builder
		b.WriteString(r.Summary)
		b.WriteString("\nworker: " + r.Worker)
		if r.Model != "" {
			b.WriteString("  model: " + r.Model)
		}
		b.WriteString("\nartifacts:")
		if len(r.Artifacts) == 0 {
			b.WriteString(" (none)")
		} else {
			for _, p := range r.Artifacts {
				b.WriteString("\n  " + p)
			}
		}
		return ops.Result{Status: agentjob.OpDone, Output: b.String()}
	case queue.ResultError:
		return ops.Result{Status: agentjob.OpFailed, Error: r.Error}
	case queue.ResultTimeout:
		err := r.Error
		if err == "" {
			err = "capability deadline passed"
		}
		return ops.Result{Status: agentjob.OpTimeout, Error: err}
	case queue.ResultCancelled:
		return ops.Result{Status: agentjob.OpCancelled}
	default:
		return ops.Result{Status: agentjob.OpFailed, Error: fmt.Sprintf("capability: unknown result status %q", r.Status)}
	}
}
