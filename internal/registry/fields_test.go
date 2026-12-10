package registry

import (
	"strings"
	"testing"
)

// newFieldsExtra are the seven optional M6.1a fields appended to validDoc
// (the one-entry valid document in registry_test.go), each set to a value
// distinct from its zero value.
const newFieldsExtra = `    load_seconds: 12.5
    capabilities: [chat, image.generate]
    arch: moe
    kv_type: q8_0
    tool_protocol: anthropic
    start: ./scripts/start-a
    stop: ./scripts/stop-a
`

func TestParseNewFields(t *testing.T) {
	f, err := Parse([]byte(validDoc + newFieldsExtra))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(f.Models) != 1 {
		t.Fatalf("parsed %d models, want 1", len(f.Models))
	}
	m := f.Models[0]
	if m.LoadSeconds != 12.5 {
		t.Errorf("LoadSeconds = %v, want 12.5", m.LoadSeconds)
	}
	if len(m.Capabilities) != 2 || m.Capabilities[0] != "chat" || m.Capabilities[1] != "image.generate" {
		t.Errorf("Capabilities = %v, want [chat image.generate]", m.Capabilities)
	}
	if m.Arch != "moe" {
		t.Errorf("Arch = %q, want moe", m.Arch)
	}
	if m.KVType != "q8_0" {
		t.Errorf("KVType = %q, want q8_0", m.KVType)
	}
	if m.ToolProtocol != "anthropic" {
		t.Errorf("ToolProtocol = %q, want anthropic", m.ToolProtocol)
	}
	if m.Start != "./scripts/start-a" {
		t.Errorf("Start = %q, want ./scripts/start-a", m.Start)
	}
	if m.Stop != "./scripts/stop-a" {
		t.Errorf("Stop = %q, want ./scripts/stop-a", m.Stop)
	}
}

func TestNewFieldsOptional(t *testing.T) {
	// validDoc has none of the seven new keys; it must still parse, with
	// every new field at its zero value.
	f, err := Parse([]byte(validDoc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(f.Models) != 1 {
		t.Fatalf("parsed %d models, want 1", len(f.Models))
	}
	m := f.Models[0]
	if m.LoadSeconds != 0 {
		t.Errorf("LoadSeconds = %v, want 0", m.LoadSeconds)
	}
	if m.Capabilities != nil {
		t.Errorf("Capabilities = %v, want nil", m.Capabilities)
	}
	if m.Arch != "" {
		t.Errorf("Arch = %q, want empty", m.Arch)
	}
	if m.KVType != "" {
		t.Errorf("KVType = %q, want empty", m.KVType)
	}
	if m.ToolProtocol != "" {
		t.Errorf("ToolProtocol = %q, want empty", m.ToolProtocol)
	}
	if m.Start != "" {
		t.Errorf("Start = %q, want empty", m.Start)
	}
	if m.Stop != "" {
		t.Errorf("Stop = %q, want empty", m.Stop)
	}
}

func TestValidateNewFields(t *testing.T) {
	// base is the valid one-entry document with every M6.1a field set to a
	// known value; each failing case mutates one of them.
	base := validDoc + newFieldsExtra
	mutate := func(line, replacement string) string {
		got := strings.Replace(base, line, replacement, 1)
		if got == base {
			t.Fatalf("mutation %q did not apply", line)
		}
		return got
	}
	cases := []struct {
		name string
		doc  string
		want string // substring of the error; empty means the doc must pass
	}{
		{"all new fields valid", base, ""},
		{"unknown arch", mutate("    arch: moe", "    arch: transformer"), `unknown arch "transformer"`},
		{"unknown kv_type", mutate("    kv_type: q8_0", "    kv_type: q3_0"), `unknown kv_type "q3_0"`},
		{"unknown tool_protocol", mutate("    tool_protocol: anthropic", "    tool_protocol: google"), `unknown tool_protocol "google"`},
		{"negative load_seconds", mutate("    load_seconds: 12.5", "    load_seconds: -1"), "load_seconds must be >= 0"},
		{"capability with a space", mutate("    capabilities: [chat, image.generate]", `    capabilities: [chat, "image gen"]`), `bad capability "image gen"`},
		{"start without stop", mutate("    stop: ./scripts/stop-a", `    stop: ""`), "start and stop must be set together"},
		{"cloud model with start", mutate("    location: local", "    location: cloud"), "cloud model cannot have start/stop"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.doc))
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Parse: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("Parse accepted an invalid document")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
			if !strings.Contains(err.Error(), "model a") {
				t.Fatalf("error %q does not name the model id", err)
			}
		})
	}
}
