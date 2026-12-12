package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
)

// capCall is one capability tool invocation for the tests.
var capCall = ops.Call{
	JobID: "job-1",
	OpID:  "op-1",
	Args:  []byte(`{"capability":"image.generate","input":{"prompt":"a cat"}}`),
}

// capTool builds a CapabilityTool with fake Publish and Wait: Publish
// records the envelope and the return flag reports whether it was
// called; Wait delivers res (buffered, so no goroutine) or nothing.
func capTool(res *queue.Result) (tool CapabilityTool, pub *queue.Message, pubCalled *bool) {
	tool = CapabilityTool{
		ArtifactsRoot: "/artifacts",
		Publish: func(ctx context.Context, cap string, m queue.Message) error {
			*pubCalled = true
			*pub = m
			return nil
		},
		Wait: func(jobID, opID string, deadline time.Time) (<-chan queue.Result, func()) {
			ch := make(chan queue.Result, 1)
			if res != nil {
				ch <- *res
			}
			return ch, func() {}
		},
	}
	return tool, &queue.Message{}, new(bool)
}

func TestCapabilityToolOK(t *testing.T) {
	tool, pub, pubCalled := capTool(&queue.Result{
		CorrelationID: "op-1",
		Status:        queue.ResultOK,
		Summary:       "rendered",
		Artifacts:     []string{"/a.png", "/b.png"},
		Worker:        "image.generate@gpu/jarvis-art",
		Model:         "flux",
	})
	res := tool.Run(context.Background(), capCall, func() {})
	if res.Status != agentjob.OpDone {
		t.Fatalf("status = %q, want done: %+v", res.Status, res)
	}
	for _, want := range []string{"rendered", "/a.png", "/b.png"} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("output lacks %q: %q", want, res.Output)
		}
	}
	// The published v2 envelope: the op id as correlation id, the
	// task's reply queue as ReplyTo, the deadline set.
	if !*pubCalled {
		t.Fatal("Publish was not called")
	}
	if pub.Capability != "image.generate" || pub.CorrelationID != "op-1" ||
		pub.ReplyTo != queue.TaskReplyQueue("job-1") || pub.SchemaVersion != 2 ||
		pub.WakeJob != "job-1" || pub.Deadline == nil {
		t.Errorf("envelope: %+v", pub)
	}
	if pub.OutDir != filepath.Join("/artifacts", "job-1") {
		t.Errorf("out_dir = %q, want %q", pub.OutDir, filepath.Join("/artifacts", "job-1"))
	}
}

func TestCapabilityToolError(t *testing.T) {
	tool, _, _ := capTool(&queue.Result{
		CorrelationID: "op-1",
		Status:        queue.ResultError,
		Error:         "boom: worker died",
	})
	res := tool.Run(context.Background(), capCall, func() {})
	if res.Status != agentjob.OpFailed {
		t.Fatalf("status = %q, want failed: %+v", res.Status, res)
	}
	if res.Error != "boom: worker died" {
		t.Errorf("error = %q, want the result's error text kept", res.Error)
	}
}

func TestCapabilityToolTimeout(t *testing.T) {
	tool, _, _ := capTool(&queue.Result{
		CorrelationID: "op-1",
		Status:        queue.ResultTimeout,
	})
	res := tool.Run(context.Background(), capCall, func() {})
	if res.Status != agentjob.OpTimeout {
		t.Fatalf("status = %q, want timeout: %+v", res.Status, res)
	}
}

func TestCapabilityToolMissingCapability(t *testing.T) {
	tool, _, pubCalled := capTool(&queue.Result{Status: queue.ResultOK})
	res := tool.Run(context.Background(), ops.Call{
		JobID: "job-1", OpID: "op-1",
		Args: []byte(`{"input":{"prompt":"a cat"}}`),
	}, func() {})
	if res.Status != agentjob.OpFailed {
		t.Fatalf("status = %q, want failed: %+v", res.Status, res)
	}
	if *pubCalled {
		t.Error("Publish was called for an empty capability")
	}
}

func TestCapabilityToolNoOutDir(t *testing.T) {
	tool, _, pubCalled := capTool(&queue.Result{Status: queue.ResultOK})
	tool.ArtifactsRoot = ""
	res := tool.Run(context.Background(), ops.Call{
		JobID: "job-1", OpID: "op-1",
		Args: []byte(`{"capability":"image.generate"}`),
	}, func() {})
	if res.Status != agentjob.OpFailed {
		t.Fatalf("status = %q, want failed: %+v", res.Status, res)
	}
	if *pubCalled {
		t.Error("Publish was called without an out_dir")
	}
}

func TestCapabilityToolCancel(t *testing.T) {
	tool, _, _ := capTool(nil) // nothing is ever delivered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	res := tool.Run(ctx, capCall, func() {})
	if time.Since(start) > 2*time.Second {
		t.Fatalf("Run took %s after cancel; want within 2 s", time.Since(start))
	}
	if res.Status != agentjob.OpCancelled {
		t.Fatalf("status = %q, want cancelled: %+v", res.Status, res)
	}
}
