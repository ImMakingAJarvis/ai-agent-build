// errorside_test.go covers card m8-2b: the pure offload decision for one
// failed call (decideErrorSideTask) and the repeat counter
// (repeatCount). The decision returns the zero value — the existing
// inline spill path — unless on_error is side_task and either trigger
// fires: the error text is longer than error_inline_bytes ("big"), or
// the identical call has failed error_repeat times ("repeat").
package loop

import (
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
)

func TestDecideErrorSideTask(t *testing.T) {
	// Thresholds: an error over 100 bytes is big; a second failure of
	// the same call is a repeat.
	off := config.Config{OnError: "off", ErrorInlineBytes: 100, ErrorRepeat: 2}
	side := config.Config{OnError: "side_task", ErrorInlineBytes: 100, ErrorRepeat: 2}

	t.Run("off", func(t *testing.T) {
		// Both triggers fire, but on_error off keeps the inline path.
		got := decideErrorSideTask(off, true, 1000, 5)
		if got.Spawn || got.Reason != "" {
			t.Fatalf("decideErrorSideTask(off) = %+v, want zero value", got)
		}
	})
	t.Run("first-small-error-inline", func(t *testing.T) {
		// First failure, small error: neither trigger fires.
		got := decideErrorSideTask(side, true, 10, 1)
		if got.Spawn || got.Reason != "" {
			t.Fatalf("decideErrorSideTask(first small error) = %+v, want zero value", got)
		}
	})
	t.Run("big", func(t *testing.T) {
		got := decideErrorSideTask(side, true, 101, 1)
		if !got.Spawn || got.Reason != "big" {
			t.Fatalf("decideErrorSideTask(big) = %+v, want Spawn Reason=big", got)
		}
	})
	t.Run("repeat", func(t *testing.T) {
		got := decideErrorSideTask(side, true, 10, 2)
		if !got.Spawn || got.Reason != "repeat" {
			t.Fatalf("decideErrorSideTask(repeat) = %+v, want Spawn Reason=repeat", got)
		}
	})
	t.Run("big+repeat", func(t *testing.T) {
		got := decideErrorSideTask(side, true, 101, 2)
		if !got.Spawn || got.Reason != "big+repeat" {
			t.Fatalf("decideErrorSideTask(big+repeat) = %+v, want Spawn Reason=big+repeat", got)
		}
	})
}

func TestRepeatCount(t *testing.T) {
	args := []byte(`{"cmd":"ls"}`)
	other := []byte(`{"cmd":"ls -la"}`)
	ops := []agentjob.LoopOp{
		{ID: "op1", Tool: "run", Args: args, Status: agentjob.OpFailed},
		{ID: "op2", Tool: "run", Args: args, Status: agentjob.OpTimeout},
		{ID: "op3", Tool: "run", Args: args, Status: agentjob.OpDone},
		{ID: "op4", Tool: "run", Args: other, Status: agentjob.OpFailed},
		{ID: "op5", Tool: "read_file", Args: args, Status: agentjob.OpFailed},
	}
	sig := agentjob.ApprovalHash("run", args)

	got := repeatCount(ops, sig)
	want := 2 // the failed and the timeout op of the same call
	if got != want {
		t.Fatalf("repeatCount = %d, want %d", got, want)
	}
}
