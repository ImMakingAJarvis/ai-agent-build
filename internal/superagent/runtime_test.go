package superagent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

type runtimeFakePlugin struct {
	manifest ToolManifest
}

func (p *runtimeFakePlugin) Manifest() ToolManifest { return p.manifest }

func (p *runtimeFakePlugin) Execute(context.Context, ToolEnv, map[string]any) (string, error) {
	return "", nil
}

func newRuntimeFakePlugin(id, tool string, defaultEnabled bool) *runtimeFakePlugin {
	return &runtimeFakePlugin{manifest: ToolManifest{
		ID:             id,
		Name:           id,
		Summary:        id,
		Tool:           tool,
		Args:           `{"x":1}`,
		DefaultEnabled: defaultEnabled,
	}}
}

func writeRuntimeSettings(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write settings: %v", err)
	}
	return path
}

func TestLoadRuntime(t *testing.T) {
	t.Run("missing settings file", func(t *testing.T) {
		t.Setenv("SUPERAGENT_TOOLS", "")
		path := filepath.Join(t.TempDir(), "missing.json")
		plugin := newRuntimeFakePlugin("fake-tool", "fake", false)
		r, err := LoadRuntime(path, []ToolPlugin{plugin})
		if err != nil {
			t.Fatalf("LoadRuntime returned an error: %v", err)
		}
		if len(r.Enabled) != 0 {
			t.Fatalf("enabled = %d, want 0", len(r.Enabled))
		}
		if len(r.Specs()) != 0 {
			t.Fatalf("specs = %d, want 0", len(r.Specs()))
		}
		if r.ValuesFor("fake-tool") != nil {
			t.Fatal("disabled plugin has values")
		}
	})

	t.Run("settings enable plugin", func(t *testing.T) {
		t.Setenv("SUPERAGENT_TOOLS", "")
		path := writeRuntimeSettings(t, `{"plugins":{"fake-tool":{"enabled":true}}}`)
		plugin := newRuntimeFakePlugin("fake-tool", "fake", false)
		r, err := LoadRuntime(path, []ToolPlugin{plugin})
		if err != nil {
			t.Fatalf("LoadRuntime returned an error: %v", err)
		}
		if len(r.Enabled) != 1 || r.Enabled[0] != plugin {
			t.Fatalf("enabled plugins = %v, want the fake plugin", r.Enabled)
		}
		specs := r.Specs()
		if len(specs) != 1 || specs[0].Name != "fake" || specs[0].Description != `{"x":1}` {
			t.Fatalf("specs = %+v, want one fake spec", specs)
		}
	})

	t.Run("kill switch off", func(t *testing.T) {
		t.Setenv("SUPERAGENT_TOOLS", "off")
		path := writeRuntimeSettings(t, `{"plugins":{"fake-tool":{"enabled":true}}}`)
		plugin := newRuntimeFakePlugin("fake-tool", "fake", false)
		r, err := LoadRuntime(path, []ToolPlugin{plugin})
		if err != nil {
			t.Fatalf("LoadRuntime returned an error: %v", err)
		}
		if len(r.Enabled) != 0 || len(r.Specs()) != 0 {
			t.Fatalf("kill switch left enabled=%d specs=%d", len(r.Enabled), len(r.Specs()))
		}
	})

	t.Run("kill switch selects id", func(t *testing.T) {
		t.Setenv("SUPERAGENT_TOOLS", "other,fake-tool")
		path := writeRuntimeSettings(t, `{"plugins":{"fake-tool":{"enabled":true}}}`)
		plugin := newRuntimeFakePlugin("fake-tool", "fake", false)
		r, err := LoadRuntime(path, []ToolPlugin{plugin})
		if err != nil {
			t.Fatalf("LoadRuntime returned an error: %v", err)
		}
		if len(r.Enabled) != 1 || r.Enabled[0] != plugin {
			t.Fatalf("enabled plugins = %v, want the fake plugin", r.Enabled)
		}
	})

	t.Run("corrupt settings fail open", func(t *testing.T) {
		t.Setenv("SUPERAGENT_TOOLS", "")
		path := writeRuntimeSettings(t, `{not json`)
		plugins := []ToolPlugin{
			newRuntimeFakePlugin("default-tool", "default_fake", true),
			newRuntimeFakePlugin("fake-tool", "fake", false),
		}
		r, err := LoadRuntime(path, plugins)
		if err != nil {
			t.Fatalf("LoadRuntime returned an error: %v", err)
		}
		if len(r.Enabled) != 1 || r.Enabled[0].Manifest().ID != "default-tool" {
			t.Fatalf("enabled plugins = %v, want only the default-enabled plugin", r.Enabled)
		}
	})

	t.Run("preserve plugin order", func(t *testing.T) {
		t.Setenv("SUPERAGENT_TOOLS", "")
		path := writeRuntimeSettings(t, `{"plugins":{"z-tool":{"enabled":true},"a-tool":{"enabled":true}}}`)
		plugins := []ToolPlugin{
			newRuntimeFakePlugin("z-tool", "z_fake", false),
			newRuntimeFakePlugin("a-tool", "a_fake", false),
		}
		r, err := LoadRuntime(path, plugins)
		if err != nil {
			t.Fatalf("LoadRuntime returned an error: %v", err)
		}
		if len(r.Enabled) != 2 || r.Enabled[0] != plugins[0] || r.Enabled[1] != plugins[1] {
			t.Fatalf("enabled plugins = %v, want slice order", r.Enabled)
		}
		specs := r.Specs()
		if len(specs) != 2 || specs[0].Name != "z_fake" || specs[1].Name != "a_fake" {
			t.Fatalf("specs = %+v, want slice order", specs)
		}
	})
}
