package superagent

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestDiscordToolPlugin(t *testing.T) {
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
	tool := discordTool{}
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

	t.Run("notify with item", func(t *testing.T) {
		calls = nil
		obs, err := execute(map[string]any{"op": "notify", "text": "hi", "item": "AAB-4"})
		if err != nil || obs != "ok" {
			t.Fatalf("Execute = %q, %v", obs, err)
		}
		checkCall(t, "jarvis-discord", "notify", "--item", "AAB-4", "hi")
	})

	t.Run("notify without item", func(t *testing.T) {
		calls = nil
		obs, err := execute(map[string]any{"op": "notify", "text": "hi"})
		if err != nil || obs != "ok" {
			t.Fatalf("Execute = %q, %v", obs, err)
		}
		checkCall(t, "jarvis-discord", "notify", "hi")
	})

	t.Run("ask uses queued jobs CLI", func(t *testing.T) {
		calls = nil
		customEnv := env
		customEnv.JobID = "j1"
		obs, err := tool.Execute(context.Background(), customEnv, map[string]any{"op": "ask", "text": "why"})
		if err != nil || obs != "ok" {
			t.Fatalf("Execute = %q, %v", obs, err)
		}
		checkCall(t, "jarvis-jobs", "ask", "j1", "why")
		for _, call := range calls {
			for _, arg := range call.args {
				if call.name == "jarvis-discord" && arg == "ask" {
					t.Fatalf("forbidden command: %q %v", call.name, call.args)
				}
			}
		}
	})

	t.Run("ask needs a job", func(t *testing.T) {
		calls = nil
		_, err := execute(map[string]any{"op": "ask", "text": "why"})
		want := "discord ask needs a job (no JARVIS_JOB_ID in env) — use op notify and end the round instead"
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		if len(calls) != 0 {
			t.Fatal("ask without a job reached the command runner")
		}
	})

	t.Run("unknown op", func(t *testing.T) {
		calls = nil
		_, err := execute(map[string]any{"op": "call", "text": "hi"})
		want := `discord op must be notify or ask (got "call")`
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v, want %q", err, want)
		}
		if len(calls) != 0 {
			t.Fatal("unknown op reached the command runner")
		}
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

	t.Run("missing text", func(t *testing.T) {
		calls = nil
		_, err := execute(map[string]any{"op": "notify"})
		if err == nil || err.Error() != "discord needs text" {
			t.Fatalf("error = %v", err)
		}
		if len(calls) != 0 {
			t.Fatal("missing text reached the command runner")
		}
	})

	t.Run("no runner", func(t *testing.T) {
		_, err := tool.Execute(context.Background(), ToolEnv{}, map[string]any{"op": "notify", "text": "hi"})
		if err == nil || err.Error() != "discord: no command runner" {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("custom binaries", func(t *testing.T) {
		calls = nil
		customEnv := env
		customEnv.JobID = "j1"
		customEnv.Values = map[string]any{"notify_bin": "/bin/notify", "jobs_bin": "/bin/jobs"}
		if _, err := tool.Execute(context.Background(), customEnv, map[string]any{"op": "notify", "text": "hi"}); err != nil {
			t.Fatalf("notify: %v", err)
		}
		checkCall(t, "/bin/notify", "notify", "hi")
		calls = nil
		if _, err := tool.Execute(context.Background(), customEnv, map[string]any{"op": "ask", "text": "why"}); err != nil {
			t.Fatalf("ask: %v", err)
		}
		checkCall(t, "/bin/jobs", "ask", "j1", "why")
	})

	t.Run("command error", func(t *testing.T) {
		errorEnv := env
		errorEnv.Run = func(_ context.Context, _ string, _ ...string) (string, error) {
			return "", context.Canceled
		}
		_, err := tool.Execute(context.Background(), errorEnv, map[string]any{"op": "notify", "text": "hi"})
		if err != context.Canceled {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	})

	t.Run("output limit", func(t *testing.T) {
		longEnv := env
		longEnv.Run = func(_ context.Context, _ string, _ ...string) (string, error) {
			return strings.Repeat("x", maxOutput+1), nil
		}
		obs, err := tool.Execute(context.Background(), longEnv, map[string]any{"op": "notify", "text": "hi"})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if len(obs) > maxOutput+32 || !strings.Contains(obs, "chars truncated") {
			t.Fatalf("output was not truncated: %q", obs)
		}
	})
}
