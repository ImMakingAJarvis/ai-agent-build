package superagent

import (
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
)

func validToolManifest() ToolManifest {
	return ToolManifest{
		ID:       "echo-tool",
		Name:     "Echo tool",
		Summary:  "Echoes the supplied text",
		Tool:     "echo_tool",
		Args:     `{"text":"hello"}`,
		Settings: []plugin.Field{{Key: "text", Type: plugin.TypeString, Default: "hello"}},
	}
}

func TestValidateToolManifest(t *testing.T) {
	valid := validToolManifest()
	if err := ValidateToolManifest(valid); err != nil {
		t.Fatalf("valid manifest: %v", err)
	}

	tests := []struct {
		name   string
		mutate func(*ToolManifest)
		want   string
	}{
		{
			name: "bad id",
			mutate: func(m *ToolManifest) {
				m.ID = "Bad_ID"
			},
			want: `tool plugin "Bad_ID": id must be kebab-case`,
		},
		{
			name: "empty name",
			mutate: func(m *ToolManifest) {
				m.Name = ""
			},
			want: `tool plugin "echo-tool": name is empty`,
		},
		{
			name: "empty summary",
			mutate: func(m *ToolManifest) {
				m.Summary = ""
			},
			want: `tool plugin "echo-tool": summary is empty`,
		},
		{
			name: "empty args",
			mutate: func(m *ToolManifest) {
				m.Args = ""
			},
			want: `tool plugin "echo-tool": args is empty`,
		},
		{
			name: "bad tool name",
			mutate: func(m *ToolManifest) {
				m.Tool = "Echo-Tool"
			},
			want: `tool plugin "echo-tool": tool name "Echo-Tool" must match [a-z][a-z0-9_]*`,
		},
		{
			name: "bad settings field",
			mutate: func(m *ToolManifest) {
				m.Settings = []plugin.Field{{Key: "Bad-Key", Type: plugin.TypeString}}
			},
			want: `field key "Bad-Key" must match [a-z0-9_]+`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manifest := valid
			test.mutate(&manifest)
			err := ValidateToolManifest(manifest)
			if err == nil {
				t.Fatalf("ValidateToolManifest accepted an invalid manifest; want error containing %q", test.want)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error %q does not contain %q", err, test.want)
			}
		})
	}
}

func TestToolPluginEnabled(t *testing.T) {
	falseValue := false
	trueValue := true
	tests := []struct {
		name           string
		defaultEnabled bool
		cfg            map[string]plugin.PluginConfig
		want           bool
	}{
		{name: "no entry default true", defaultEnabled: true, cfg: map[string]plugin.PluginConfig{}, want: true},
		{name: "no entry default false", defaultEnabled: false, cfg: map[string]plugin.PluginConfig{}, want: false},
		{
			name:           "stored false wins",
			defaultEnabled: true,
			cfg: map[string]plugin.PluginConfig{
				"echo-tool": {Enabled: &falseValue},
			},
			want: false,
		},
		{
			name:           "stored true wins",
			defaultEnabled: false,
			cfg: map[string]plugin.PluginConfig{
				"echo-tool": {Enabled: &trueValue},
			},
			want: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manifest := validToolManifest()
			manifest.DefaultEnabled = test.defaultEnabled
			if got := ToolPluginEnabled(manifest, test.cfg); got != test.want {
				t.Fatalf("ToolPluginEnabled = %v, want %v", got, test.want)
			}
		})
	}
}

func TestToolPluginValues(t *testing.T) {
	manifest := validToolManifest()
	manifest.Settings = []plugin.Field{
		{Key: "text", Type: plugin.TypeString, Default: "default"},
		{Key: "count", Type: plugin.TypeInt, Default: 2},
		{Key: "optional", Type: plugin.TypeString},
	}
	cfg := map[string]plugin.PluginConfig{
		"echo-tool": {Values: map[string]any{"text": "stored"}},
	}
	values := ToolPluginValues(manifest, cfg)
	if values == nil {
		t.Fatal("ToolPluginValues returned a nil map")
	}
	if got := values["text"]; got != "stored" {
		t.Fatalf("stored value = %v, want stored", got)
	}
	if got := values["count"]; got != 2 {
		t.Fatalf("absent stored key did not keep default: %v", got)
	}
	if _, ok := values["optional"]; ok {
		t.Fatal("nil default was not omitted")
	}
	if got := ToolPluginValues(manifest, nil); got == nil {
		t.Fatal("ToolPluginValues with no config returned a nil map")
	}
}

func TestToolPluginArgs(t *testing.T) {
	args := map[string]any{
		"text":   "hello",
		"count":  float64(3),
		"labels": []any{"one", "two"},
	}
	if got := argStr(args, "text", "default"); got != "hello" {
		t.Fatalf("argStr = %q", got)
	}
	if got := argStr(args, "count", "default"); got != "default" {
		t.Fatalf("argStr accepted a non-string: %q", got)
	}
	if got := argInt(args, "count", 9); got != 3 {
		t.Fatalf("argInt = %d", got)
	}
	if got := argInt(args, "text", 9); got != 9 {
		t.Fatalf("argInt accepted a string: %d", got)
	}
	if got := argStrings(args, "labels"); len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Fatalf("argStrings = %v", got)
	}
	if got := argStrings(map[string]any{"labels": []any{"one", 2}}, "labels"); got != nil {
		t.Fatalf("argStrings accepted a non-string element: %v", got)
	}
}
