// Package registry loads and validates the model registry file
// (config/models.yaml). The planner only offers models tagged with the
// "planner" role; see docs/work-board/PLAN.md, "Model registry".
package registry

import (
	"fmt"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Known values from the PLAN.md field table.
var (
	Locations     = []string{"local", "cloud"}
	Engines       = []string{"ollama", "llama.cpp", "vllm", "anthropic", "openai-compatible", "whisper"}
	Roles         = []string{"planner", "designer", "executor", "reviewer"}
	Placements    = []string{"gpu", "cpu", "igpu", "cloud", "none"}
	Archs         = []string{"dense", "moe", "looped"}
	KVTypes       = []string{"f16", "q8_0", "q4_0"}
	ToolProtocols = []string{"openai", "anthropic", "none"}
)

// WindowPlanning marks a model that is served only while a planning window is
// open (specs/planner.md); the queue worker leaves its jobs to the planner.
const WindowPlanning = "planning"

// Required lists the fields every entry must declare.
var Required = []string{
	"id", "display_name", "location", "engine", "endpoint", "roles",
	"context_tokens", "vram_gb", "ram_gb", "thinking", "cost_per_mtok",
	"enabled", "home_location", "fallback_location",
}

// Model is one entry in the registry.
type Model struct {
	ID               string   `yaml:"id"`
	DisplayName      string   `yaml:"display_name"`
	Location         string   `yaml:"location"`
	Engine           string   `yaml:"engine"`
	Endpoint         string   `yaml:"endpoint"`
	Roles            []string `yaml:"roles"`
	ServedName       string   `yaml:"served_name,omitempty"` // the name the engine reports in /v1/models when it is not the id or the id plus a suffix
	AliasOf          string   `yaml:"alias_of,omitempty"`    // the id this entry is only an old name for: it still runs, but pickers offer the target instead
	ContextTokens    int      `yaml:"context_tokens"`
	VRAMGB           float64  `yaml:"vram_gb"`
	RAMGB            float64  `yaml:"ram_gb"`
	Thinking         string   `yaml:"thinking"`
	CostPerMTok      float64  `yaml:"cost_per_mtok"`
	Enabled          bool     `yaml:"enabled"`
	HomeLocation     string   `yaml:"home_location"`
	FallbackLocation string   `yaml:"fallback_location"`
	LoadSeconds      float64  `yaml:"load_seconds"`     // seconds from start until the engine is healthy, weights in page cache; 0 = unknown
	Capabilities     []string `yaml:"capabilities"`     // capability names (config/capabilities.yaml) the model serves, plus "chat"
	Arch             string   `yaml:"arch"`             // dense | moe | looped
	KVType           string   `yaml:"kv_type"`          // KV cache quantisation: f16 | q8_0 | q4_0
	ToolProtocol     string   `yaml:"tool_protocol"`    // openai | anthropic | none
	Start            string   `yaml:"start"`            // command that brings the engine up ("" = always on or not ours to start)
	Stop             string   `yaml:"stop"`             // command that stops it
	Window           string   `yaml:"window,omitempty"` // "planning": served only in a planning window (specs/planner.md); "" = whenever its engine is up
	Device           string   `yaml:"device,omitempty"` // a device id; empty for cloud models and for files that have no devices section
}

// Device is a registered device: one engine endpoint with its own slot set
// (milestone M6.5). A task's model runs on the device the model's registry
// entry names; models on different devices run at the same time, each on
// its own engine with its own slots.
type Device struct {
	ID       string `yaml:"id"`
	Engine   string `yaml:"engine"`   // the engine type, e.g. "llama.cpp"
	Endpoint string `yaml:"endpoint"` // e.g. "http://127.0.0.1:11435"
	Slots    int    `yaml:"slots"`    // the device's slot count
}

// File is the root of config/models.yaml.
type File struct {
	Models  []Model  `yaml:"models"`
	Devices []Device `yaml:"devices,omitempty"`
	// DefaultSplitExecutor is the model id that Plane split work
	// (run_task cards) without a model: label runs on. Owner-settable:
	// flip it to a local model id when one is deep enough for split
	// work. Must name a registry model (Validate); empty leaves
	// unlabeled cards blocked.
	DefaultSplitExecutor string `yaml:"default_split_executor"`
}

// Load reads and validates the registry file at path.
func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Parse validates a registry document. It first checks that every entry
// declares every required key (typed unmarshalling would silently fill
// zero values for missing fields), then the known values.
func Parse(data []byte) (*File, error) {
	var raw struct {
		Models []map[string]any `yaml:"models"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse registry: %w", err)
	}
	for i, m := range raw.Models {
		var missing []string
		for _, k := range Required {
			if _, ok := m[k]; !ok {
				missing = append(missing, k)
			}
		}
		if len(missing) > 0 {
			id, _ := m["id"].(string)
			if id == "" {
				id = fmt.Sprintf("entry %d", i+1)
			}
			return nil, fmt.Errorf("model %s: missing field(s): %s", id, strings.Join(missing, ", "))
		}
	}
	var f File
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse registry: %w", err)
	}
	if err := f.Validate(); err != nil {
		return nil, err
	}
	return &f, nil
}

// ByRole returns the enabled models tagged with role, in file order.
// role must be one of Roles (Validate already guarantees the file's own
// roles are known, so an unknown role here is a caller bug); a model with
// no enabled entry for the role yields an empty slice, not an error.
func (f *File) ByRole(role string) ([]Model, error) {
	if !contains(Roles, role) {
		return nil, fmt.Errorf("unknown role %q (want one of %s)", role, strings.Join(Roles, ", "))
	}
	out := []Model{}
	for _, m := range f.Models {
		if m.Enabled && contains(m.Roles, role) {
			out = append(out, m)
		}
	}
	return out, nil
}

// Canonical returns the id that id is an old name for (alias_of), or id
// itself, also when the registry does not have it.
func (f *File) Canonical(id string) string {
	if m, ok := f.Get(id); ok && m.AliasOf != "" {
		return m.AliasOf
	}
	return id
}

// Get returns the entry with the given id, enabled or not. The boolean is
// false when no entry has that id.
func (f *File) Get(id string) (Model, bool) {
	for _, m := range f.Models {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}

// DeviceByID returns the device with the given id.
func (f *File) DeviceByID(id string) (*Device, bool) {
	for i := range f.Devices {
		if f.Devices[i].ID == id {
			return &f.Devices[i], true
		}
	}
	return nil, false
}

// Serves reports whether the model declares capability among its
// Capabilities.
func (m Model) Serves(capability string) bool {
	return contains(m.Capabilities, capability)
}

// ByCapability returns the enabled models that serve capability, in file
// order. The catalog owns the list of capability names, so an unknown
// capability simply yields an empty slice, not an error.
func (f *File) ByCapability(capability string) []Model {
	out := []Model{}
	for _, m := range f.Models {
		if m.Enabled && m.Serves(capability) {
			out = append(out, m)
		}
	}
	return out
}

// Validate checks known values and entry semantics.
func (f *File) Validate() error {
	if len(f.Models) == 0 {
		return fmt.Errorf("registry has no models")
	}
	devSeen := make(map[string]int, len(f.Devices))
	for i, d := range f.Devices {
		var problems []string
		if d.Endpoint == "" {
			problems = append(problems, "endpoint is empty")
		}
		if d.Slots < 1 {
			problems = append(problems, "slots must be >= 1")
		}
		if len(problems) > 0 {
			return fmt.Errorf("device %s: %s", label(d.ID, i), strings.Join(problems, "; "))
		}
		if prev, dup := devSeen[d.ID]; dup {
			return fmt.Errorf("duplicate device id %q (entries %d and %d)", d.ID, prev+1, i+1)
		}
		devSeen[d.ID] = i
	}
	seen := make(map[string]int, len(f.Models))
	for i, m := range f.Models {
		var problems []string
		if m.ID == "" {
			problems = append(problems, "id is empty")
		}
		if m.DisplayName == "" {
			problems = append(problems, "display_name is empty")
		}
		if m.Endpoint == "" {
			problems = append(problems, "endpoint is empty")
		}
		if !contains(Locations, m.Location) {
			problems = append(problems, fmt.Sprintf("unknown location %q", m.Location))
		}
		if !contains(Engines, m.Engine) {
			problems = append(problems, fmt.Sprintf("unknown engine %q", m.Engine))
		}
		if len(m.Roles) == 0 {
			problems = append(problems, "roles is empty")
		}
		for _, r := range m.Roles {
			if !contains(Roles, r) {
				problems = append(problems, fmt.Sprintf("unknown role %q", r))
			}
		}
		if m.ContextTokens <= 0 {
			problems = append(problems, "context_tokens must be > 0")
		}
		if m.VRAMGB < 0 || m.RAMGB < 0 {
			problems = append(problems, "vram_gb and ram_gb must be >= 0")
		}
		if m.CostPerMTok < 0 {
			problems = append(problems, "cost_per_mtok must be >= 0")
		}
		if !contains(Placements, m.HomeLocation) {
			problems = append(problems, fmt.Sprintf("unknown home_location %q", m.HomeLocation))
		}
		if !contains(Placements, m.FallbackLocation) {
			problems = append(problems, fmt.Sprintf("unknown fallback_location %q", m.FallbackLocation))
		}
		if m.Arch != "" && !contains(Archs, m.Arch) {
			problems = append(problems, fmt.Sprintf("unknown arch %q", m.Arch))
		}
		if m.KVType != "" && !contains(KVTypes, m.KVType) {
			problems = append(problems, fmt.Sprintf("unknown kv_type %q", m.KVType))
		}
		if m.ToolProtocol != "" && !contains(ToolProtocols, m.ToolProtocol) {
			problems = append(problems, fmt.Sprintf("unknown tool_protocol %q", m.ToolProtocol))
		}
		if m.Window != "" && m.Window != WindowPlanning {
			problems = append(problems, fmt.Sprintf("unknown window %q", m.Window))
		}
		if m.LoadSeconds < 0 {
			problems = append(problems, "load_seconds must be >= 0")
		}
		// Capability names are not checked against config/capabilities.yaml
		// here (internal/catalog imports this package; card m6-1g checks the
		// pairing).
		for _, c := range m.Capabilities {
			if c == "" || strings.Contains(c, " ") {
				problems = append(problems, fmt.Sprintf("bad capability %q", c))
			}
		}
		if (m.Start == "") != (m.Stop == "") {
			problems = append(problems, "start and stop must be set together")
		}
		if m.Location == "cloud" && (m.Start != "" || m.Stop != "") {
			problems = append(problems, "cloud model cannot have start/stop")
		}
		// M6.5: a local model names the device it runs on.
		if m.Location == "cloud" {
			if m.Device != "" {
				problems = append(problems, "cloud model cannot name a device")
			}
		} else if m.Device == "" {
			if len(f.Devices) > 0 {
				problems = append(problems, "device is empty")
			}
		} else if _, ok := devSeen[m.Device]; !ok {
			if len(f.Devices) == 0 {
				problems = append(problems, fmt.Sprintf("device %q but the file has no devices section", m.Device))
			} else {
				problems = append(problems, fmt.Sprintf("device %q is not in the registry", m.Device))
			}
		}
		if len(problems) > 0 {
			return fmt.Errorf("model %s: %s", label(m.ID, i), strings.Join(problems, "; "))
		}
		if prev, dup := seen[m.ID]; dup {
			return fmt.Errorf("duplicate model id %q (entries %d and %d)", m.ID, prev+1, i+1)
		}
		seen[m.ID] = i
	}
	for i, m := range f.Models {
		if m.AliasOf == "" {
			continue
		}
		if t, ok := f.Get(m.AliasOf); !ok || t.AliasOf != "" {
			return fmt.Errorf("model %s: alias_of %q is not a model of its own in the registry", label(m.ID, i), m.AliasOf)
		}
	}
	if f.DefaultSplitExecutor != "" {
		if _, ok := seen[f.DefaultSplitExecutor]; !ok {
			return fmt.Errorf("default_split_executor %q is not in the registry", f.DefaultSplitExecutor)
		}
	}
	return nil
}

func label(id string, i int) string {
	if id == "" {
		return fmt.Sprintf("entry %d", i+1)
	}
	return id
}

func contains(vals []string, v string) bool {
	for _, x := range vals {
		if x == v {
			return true
		}
	}
	return false
}
