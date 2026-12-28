package superagent

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestBoardToolPlugin(t *testing.T) {
	type recordedCall struct {
		name string
		args []string
	}
	var calls []recordedCall
	env := ToolEnv{
		Values: map[string]any{},
		Run: func(_ context.Context, name string, args ...string) (string, error) {
			calls = append(calls, recordedCall{name: name, args: append([]string(nil), args...)})
			return "ok", nil
		},
	}
	tool := boardTool{}
	execute := func(args map[string]any) (string, error) {
		return tool.Execute(context.Background(), env, args)
	}
	checkCall := func(t *testing.T, name string, args ...string) {
		t.Helper()
		if len(calls) != 1 {
			t.Fatalf("calls = %d, want 1", len(calls))
		}
		got := calls[0]
		if got.name != name || !reflect.DeepEqual(got.args, args) {
			t.Fatalf("call = %q %v, want %q %v", got.name, got.args, name, args)
		}
	}

	t.Run("item", func(t *testing.T) {
		calls = nil
		obs, err := execute(map[string]any{"op": "item", "item": "AAB-4"})
		if err != nil || obs != "ok" {
			t.Fatalf("Execute = %q, %v", obs, err)
		}
		checkCall(t, "jarvis-board", "item", "AAB-4")
	})

	t.Run("comment", func(t *testing.T) {
		calls = nil
		obs, err := execute(map[string]any{"op": "comment", "item": "AAB-4", "text": "hi"})
		if err != nil || obs != "ok" {
			t.Fatalf("Execute = %q, %v", obs, err)
		}
		checkCall(t, "jarvis-board", "comment", "AAB-4", "hi")
	})

	t.Run("invalid item", func(t *testing.T) {
		calls = nil
		_, err := execute(map[string]any{"op": "item", "item": "aab4"})
		want := `board: item must look like AAB-4 (got "aab4")`
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		if len(calls) != 0 {
			t.Fatal("invalid item reached the command runner")
		}
	})

	t.Run("unknown op", func(t *testing.T) {
		calls = nil
		_, err := execute(map[string]any{"op": "delete", "item": "AAB-4"})
		want := `board op must be item, link, comment, state, done or describe (got "delete")`
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		if len(calls) != 0 {
			t.Fatal("unknown op reached the command runner")
		}
	})

	t.Run("describe unavailable", func(t *testing.T) {
		calls = nil
		_, err := execute(map[string]any{"op": "describe", "item": "AAB-4"})
		want := "board describe is not available from a round: use write_file and jarvis-board describe from the shell"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		if len(calls) != 0 {
			t.Fatal("describe reached the command runner")
		}
	})

	t.Run("custom binary", func(t *testing.T) {
		calls = nil
		customEnv := env
		customEnv.Values = map[string]any{"board_bin": "C:/fake/board"}
		obs, err := tool.Execute(context.Background(), customEnv, map[string]any{"op": "item", "item": "AAB-4"})
		if err != nil || obs != "ok" {
			t.Fatalf("Execute = %q, %v", obs, err)
		}
		checkCall(t, "C:/fake/board", "item", "AAB-4")
	})

	t.Run("manifest", func(t *testing.T) {
		manifest := tool.Manifest()
		if err := ValidateToolManifest(manifest); err != nil {
			t.Fatalf("ValidateToolManifest: %v", err)
		}
		if !manifest.Write {
			t.Fatal("Manifest().Write = false")
		}
	})

	t.Run("link", func(t *testing.T) {
		calls = nil
		_, err := execute(map[string]any{"op": "link", "item": "AAB-4"})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		checkCall(t, "jarvis-board", "link", "AAB-4")
	})

	t.Run("state with optional text", func(t *testing.T) {
		calls = nil
		_, err := execute(map[string]any{"op": "state", "item": "AAB-4", "state": "In progress", "text": "working"})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		checkCall(t, "jarvis-board", "state", "AAB-4", "In progress", "working")
	})

	t.Run("state omits empty text", func(t *testing.T) {
		calls = nil
		_, err := execute(map[string]any{"op": "state", "item": "AAB-4", "state": "In progress"})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		checkCall(t, "jarvis-board", "state", "AAB-4", "In progress")
	})

	t.Run("done", func(t *testing.T) {
		calls = nil
		_, err := execute(map[string]any{"op": "done", "item": "AAB-4", "text": "finished"})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		checkCall(t, "jarvis-board", "done", "AAB-4", "finished")
	})

	t.Run("comment needs text", func(t *testing.T) {
		calls = nil
		_, err := execute(map[string]any{"op": "comment", "item": "AAB-4"})
		if err == nil || err.Error() != "board comment needs text" {
			t.Fatalf("error = %v", err)
		}
		if len(calls) != 0 {
			t.Fatal("missing comment text reached the command runner")
		}
	})

	t.Run("state needs a state", func(t *testing.T) {
		calls = nil
		_, err := execute(map[string]any{"op": "state", "item": "AAB-4"})
		if err == nil || err.Error() != "board state needs a state" {
			t.Fatalf("error = %v", err)
		}
		if len(calls) != 0 {
			t.Fatal("missing state reached the command runner")
		}
	})

	t.Run("command error", func(t *testing.T) {
		calls = nil
		errorEnv := env
		errorEnv.Run = func(_ context.Context, _ string, _ ...string) (string, error) {
			return "", context.Canceled
		}
		_, err := tool.Execute(context.Background(), errorEnv, map[string]any{"op": "item", "item": "AAB-4"})
		if err != context.Canceled {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	})

	t.Run("output limit", func(t *testing.T) {
		calls = nil
		longEnv := env
		longEnv.Run = func(_ context.Context, _ string, _ ...string) (string, error) {
			return strings.Repeat("x", maxOutput+1), nil
		}
		obs, err := tool.Execute(context.Background(), longEnv, map[string]any{"op": "item", "item": "AAB-4"})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if len(obs) > maxOutput+32 || !strings.Contains(obs, "chars truncated") {
			t.Fatalf("output was not truncated: %q", obs)
		}
	})

	t.Run("no runner", func(t *testing.T) {
		_, err := tool.Execute(context.Background(), ToolEnv{}, map[string]any{"op": "item", "item": "AAB-4"})
		if err == nil || err.Error() != "board: no command runner" {
			t.Fatalf("error = %v", err)
		}
	})
}
