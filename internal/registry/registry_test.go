package registry

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewcfg"
)

// registryPath is config/models.yaml at the repo root, relative to this package.
func registryPath(t *testing.T) string {
	t.Helper()
	p := filepath.Join("..", "..", "config", "models.yaml")
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("registry file not found at %s: %v", p, err)
	}
	return p
}

func hasRole(m Model, role string) bool {
	for _, r := range m.Roles {
		if r == role {
			return true
		}
	}
	return false
}

func TestLoadRealRegistry(t *testing.T) {
	f, err := Load(registryPath(t))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(f.Models) != 16 {
		t.Fatalf("got %d models, want 16", len(f.Models))
	}
	byID := make(map[string]Model, len(f.Models))
	for _, m := range f.Models {
		byID[m.ID] = m
	}
	if len(byID) != len(f.Models) {
		t.Fatal("registry contains duplicate ids")
	}

	// The image.describe VLMs (EVB-21), the audio.transcribe ASR model
	// (EVB-22), the llm.small instruct model (EVB-23) and the bench.run
	// benchmark tool (EVB-24) are capability resources, hidden from the
	// model selector.
	for _, id := range []string{"qwen3-vl-2b", "qwen3-vl-8b", "whisper-small", "qwen2.5-7b-instruct", "llama-bench"} {
		m, ok := byID[id]
		if !ok {
			t.Fatalf("missing %s entry", id)
		}
		if m.Enabled {
			t.Errorf("%s should be disabled (capability resource)", id)
		}
	}

	t.Run("qwen3.8-27b", func(t *testing.T) {
		m, ok := byID["qwen3.8-27b"]
		if !ok {
			t.Fatal("missing qwen3.8-27b entry (kept as the rollback)")
		}
		if m.Enabled {
			t.Error("qwen3.8-27b should be disabled: it is an old brain")
		}
	})

	t.Run("mistral-5-nano", func(t *testing.T) {
		m, ok := byID["mistral-5-nano"]
		if !ok {
			t.Fatal("missing mistral-5-nano entry")
		}
		if !m.Enabled {
			t.Error("mistral-5-nano should be enabled (the live brain)")
		}
		if !hasRole(m, "executor") || !hasRole(m, "planner") {
			t.Errorf("roles = %v, want executor + planner (the default planning worker is local)", m.Roles)
		}
		if m.Engine != "openai-compatible" {
			t.Errorf("engine = %q, want openai-compatible: the plan worker only swaps models on a load-on-demand engine", m.Engine)
		}
		if m.Location != "local" || m.Endpoint != "http://localhost:11434/v1" {
			t.Errorf("location/endpoint = %s/%s, want local on the brain port", m.Location, m.Endpoint)
		}
		if m.CostPerMTok != 0 {
			t.Errorf("cost_per_mtok = %v, want 0 for a local model", m.CostPerMTok)
		}
		if m.ServedName != "nemochonk-compact" {
			t.Errorf("served_name = %q, want the name Strata reports", m.ServedName)
		}
		// Open board cards still carry the old id; it must reach the brain.
		q := byID["qwen4-35b-a3b"]
		if !q.Enabled || !hasRole(q, "executor") || q.Endpoint != m.Endpoint || q.ServedName != m.ServedName {
			t.Errorf("qwen4-35b-a3b = %+v, want an enabled alias of the brain", q)
		}
	})

	t.Run("qwen3.8-flash-next", func(t *testing.T) {
		m, ok := byID["qwen3.8-flash-next"]
		if !ok {
			t.Fatal("missing qwen3.8-flash-next entry")
		}
		if m.Enabled {
			t.Error("the MoE must stay disabled until it is pulled")
		}
		if len(m.Roles) != 1 || m.Roles[0] != "planner" {
			t.Errorf("roles = %v, want [planner]", m.Roles)
		}
		if m.HomeLocation != "gpu" || m.FallbackLocation != "cpu" {
			t.Errorf("home/fallback = %s/%s, want gpu/cpu", m.HomeLocation, m.FallbackLocation)
		}
	})

	t.Run("glm5.3-flash", func(t *testing.T) {
		m, ok := byID["glm5.3-flash"]
		if !ok {
			t.Fatal("missing glm5.3-flash entry")
		}
		if m.Enabled {
			t.Error("the GLM MoE must stay disabled until it is pulled")
		}
		if len(m.Roles) != 1 || m.Roles[0] != "planner" {
			t.Errorf("roles = %v, want [planner]", m.Roles)
		}
		if m.Location != "local" || m.Engine != "llama.cpp" {
			t.Errorf("location/engine = %s/%s, want local/llama.cpp", m.Location, m.Engine)
		}
		// FreeToken serve port; 11435 belongs to the iGPU helper.
		if m.Endpoint != "http://localhost:11436/v1" {
			t.Errorf("endpoint = %s, want the 11436 FreeToken port", m.Endpoint)
		}
		if m.HomeLocation != "gpu" || m.FallbackLocation != "cpu" {
			t.Errorf("home/fallback = %s/%s, want gpu/cpu", m.HomeLocation, m.FallbackLocation)
		}
	})

	t.Run("claude-sonnet-5-5", func(t *testing.T) {
		m, ok := byID["claude-sonnet-5-5"]
		if !ok {
			t.Fatal("missing claude-sonnet-5-5 entry")
		}
		if !hasRole(m, "planner") || !hasRole(m, "executor") || !hasRole(m, "reviewer") {
			t.Errorf("roles = %v, want planner, executor and reviewer", m.Roles)
		}
		if m.Location != "cloud" || m.HomeLocation != "cloud" {
			t.Errorf("location/home = %s/%s, want cloud/cloud", m.Location, m.HomeLocation)
		}
		if m.FallbackLocation != "none" {
			t.Errorf("fallback_location = %s, want none", m.FallbackLocation)
		}
		if m.CostPerMTok <= 0 {
			t.Error("a cloud model must carry a cost")
		}
	})

	t.Run("claude-fable-5-1", func(t *testing.T) {
		m, ok := byID["claude-fable-5-1"]
		if !ok {
			t.Fatal("missing claude-fable-5-1 entry")
		}
		if !m.Enabled {
			t.Error("claude-fable-5-1 should be enabled")
		}
		// Planner by design: offered in the plan: selector, and runs an
		// epic only when it is explicitly labelled plan:claude-fable-5-1
		// (chat-1794348211-f033). Also an executor: the registry's
		// default split executor — unlabeled run cards run on it until a
		// local model is deep enough (owner knob, default_split_executor).
		if len(m.Roles) != 2 || m.Roles[0] != "planner" || m.Roles[1] != "executor" {
			t.Errorf("roles = %v, want [planner executor]", m.Roles)
		}
		if m.Location != "cloud" || m.Engine != "anthropic" {
			t.Errorf("location/engine = %s/%s, want cloud/anthropic", m.Location, m.Engine)
		}
		if m.HomeLocation != "cloud" || m.FallbackLocation != "none" {
			t.Errorf("home/fallback = %s/%s, want cloud/none", m.HomeLocation, m.FallbackLocation)
		}
		// The Fable family rejects the budget_tokens thinking form (400);
		// the worker must omit the param, so the entry declares none.
		if m.Thinking != "" {
			t.Errorf("thinking = %q, want \"\" (budget_tokens 400s on Fable)", m.Thinking)
		}
		if m.ContextTokens != 1000000 {
			t.Errorf("context_tokens = %d, want 1000000", m.ContextTokens)
		}
		if m.CostPerMTok <= 0 {
			t.Error("a cloud model must carry a cost")
		}
	})
}

func TestLocalReviewerRegistered(t *testing.T) {
	cfg, err := reviewcfg.Load(filepath.Join("..", "..", "config", "review.yaml"))
	if err != nil {
		t.Fatalf("load review config: %v", err)
	}

	var local []string
	for id, reviewer := range cfg.Reviewers {
		if reviewer.Queue == "review.local" {
			local = append(local, id)
		}
	}
	if len(local) != 1 {
		t.Fatalf("review.local reviewers = %v, want exactly one", local)
	}

	reg, err := Load(registryPath(t))
	if err != nil {
		t.Fatalf("load model registry: %v", err)
	}
	id := local[0]
	m, ok := reg.Get(id)
	if !ok {
		t.Fatalf("reviewer %q is not in the model registry", id)
	}
	if !m.Enabled {
		t.Errorf("reviewer %q is disabled", id)
	}
	if m.Window != WindowPlanning {
		t.Errorf("reviewer %q window = %q, want %q", id, m.Window, WindowPlanning)
	}
	if m.Engine != "openai-compatible" {
		t.Errorf("reviewer %q engine = %q, want openai-compatible", id, m.Engine)
	}
	if m.Location != "local" {
		t.Errorf("reviewer %q location = %q, want local", id, m.Location)
	}
	if !slices.Contains(m.Roles, "reviewer") {
		t.Errorf("reviewer %q roles = %v, want reviewer", id, m.Roles)
	}
}

// TestLocalEntriesDeclareCapabilities (M6.1f): every local entry declares
// the capabilities it serves, and each capability worker's model names its
// capability — the same pairing config/capabilities.yaml declares.
func TestLocalEntriesDeclareCapabilities(t *testing.T) {
	f, err := Load(registryPath(t))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	byID := make(map[string]Model, len(f.Models))
	for _, m := range f.Models {
		if m.Location == "local" && len(m.Capabilities) == 0 {
			t.Errorf("local entry %s declares no capabilities", m.ID)
		}
		byID[m.ID] = m
	}
	cases := []struct {
		id   string
		want []string
	}{
		{"qwen3.8-flash-next", []string{"chat"}},
		{"glm5.3-flash", []string{"chat"}},
		{"qwen3-vl-2b", []string{"image.describe"}},
		{"qwen3-vl-8b", []string{"image.describe"}},
		{"whisper-small", []string{"audio.transcribe"}},
		{"llama-bench", []string{"bench.run"}},
		{"qwen2.5-7b-instruct", []string{"llm.small"}},
	}
	for _, tc := range cases {
		m, ok := byID[tc.id]
		if !ok {
			t.Fatalf("missing %s entry", tc.id)
		}
		if !sameStrings(m.Capabilities, tc.want) {
			t.Errorf("%s capabilities = %v, want %v", tc.id, m.Capabilities, tc.want)
		}
	}
}

// validDoc declares every required field with known values.
const validDoc = `models:
  - id: a
    display_name: A
    location: local
    engine: ollama
    endpoint: http://localhost:11434/v1
    roles: [executor]
    context_tokens: 1024
    vram_gb: 4
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 0
    enabled: true
    home_location: gpu
    fallback_location: cpu
`

func TestParseAcceptsValidDocument(t *testing.T) {
	f, err := Parse([]byte(validDoc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(f.Models) != 1 || f.Models[0].ID != "a" {
		t.Fatalf("parsed %+v, want one model with id a", f.Models)
	}
}

func TestParseRejectsBadValues(t *testing.T) {
	mutate := func(line, replacement string) string {
		got := strings.Replace(validDoc, line, replacement, 1)
		if got == validDoc {
			t.Fatalf("mutation %q did not apply", line)
		}
		return got
	}
	cases := []struct {
		name string
		doc  string
		want string
	}{
		{"unknown role", mutate("    roles: [executor]", "    roles: [wizard]"), "unknown role"},
		{"empty roles", mutate("    roles: [executor]", "    roles: []"), "roles is empty"},
		{"unknown location", mutate("    location: local", "    location: mars"), "unknown location"},
		{"unknown engine", mutate("    engine: ollama", "    engine: telepathy"), "unknown engine"},
		{"unknown home location", mutate("    home_location: gpu", "    home_location: mars"), "unknown home_location"},
		{"unknown fallback location", mutate("    fallback_location: cpu", "    fallback_location: orbit"), "unknown fallback_location"},
		{"zero context tokens", mutate("    context_tokens: 1024", "    context_tokens: 0"), "context_tokens"},
		{"negative vram", mutate("    vram_gb: 4", "    vram_gb: -1"), "vram_gb"},
		{"negative cost", mutate("    cost_per_mtok: 0", "    cost_per_mtok: -2"), "cost_per_mtok"},
		{"empty id", mutate("  - id: a", "  - id: \"\""), "id is empty"},
		{"empty endpoint", mutate("    endpoint: http://localhost:11434/v1", "    endpoint: \"\""), "endpoint is empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.doc))
			if err == nil {
				t.Fatal("Parse accepted an invalid document")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func TestParseRejectsMissingRequiredFields(t *testing.T) {
	for _, field := range Required {
		t.Run(field, func(t *testing.T) {
			line := "    " + field
			replace := ""
			if field == "id" { // sequence item: "  - id: a"; keep the dash
				line = "  - id"
				replace = "  -\n"
			}
			re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(line) + `:.*\n`)
			doc := re.ReplaceAllString(validDoc, replace)
			if doc == validDoc {
				t.Fatalf("could not remove field %q", field)
			}
			_, err := Parse([]byte(doc))
			if err == nil {
				t.Fatal("Parse accepted a document missing a required field")
			}
			if !strings.Contains(err.Error(), "missing field") || !strings.Contains(err.Error(), field) {
				t.Fatalf("error %q does not name missing field %q", err, field)
			}
		})
	}
}

func TestParseRejectsDuplicateIDs(t *testing.T) {
	entry := strings.TrimPrefix(validDoc, "models:\n")
	doc := "models:\n" + entry + entry
	_, err := Parse([]byte(doc))
	if err == nil || !strings.Contains(err.Error(), "duplicate model id") {
		t.Fatalf("err = %v, want duplicate model id", err)
	}
}

func TestParseRejectsUnparseableYAML(t *testing.T) {
	if _, err := Parse([]byte("models: [unclosed")); err == nil {
		t.Fatal("Parse accepted malformed YAML")
	}
}

func TestValidateRejectsEmptyRegistry(t *testing.T) {
	if _, err := Parse([]byte("models: []")); err == nil {
		t.Fatal("Parse accepted an empty registry")
	}
}

// modelEntry is a complete valid registry entry with the given roles and
// enabled flag, for ByRole tests.
func modelEntry(id, roles string, enabled bool) string {
	on := "false"
	if enabled {
		on = "true"
	}
	return fmt.Sprintf(`  - id: %s
    display_name: %s
    location: local
    engine: ollama
    endpoint: http://localhost:11434/v1
    roles: [%s]
    context_tokens: 1024
    vram_gb: 4
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 0
    enabled: %s
    home_location: gpu
    fallback_location: cpu
`, id, id, roles, on)
}

func idsOf(models []Model) []string {
	ids := make([]string, 0, len(models))
	for _, m := range models {
		ids = append(ids, m.ID)
	}
	return ids
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestByRoleRealRegistry(t *testing.T) {
	f, err := Load(registryPath(t))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cases := []struct {
		role string
		want []string
	}{
		// qwen3.8-flash-next and glm5.3-flash are planners but disabled,
		// so they must not appear. qwen4-35b-a3b is an alias of the brain.
		// mistral-5-nano is the local planner (the brain since 2026-12-22) and comes first in file order.
		// claude-fable-5-1 is an enabled planner (opt-in cloud planner,
		// chat-1794348211-f033) and the default split executor.
		{"planner", []string{"mistral-5-nano", "deepseek-v4.1-flash-1214-q2", "qwen4-35b-a3b", "claude-sonnet-5-5", "claude-fable-5-1", "claude-haiku-5-5", "claude-opus-5-5"}},
		{"executor", []string{"mistral-5-nano", "qwen4-35b-a3b", "voicechat-11b", "claude-sonnet-5-5", "claude-fable-5-1", "claude-haiku-5-5"}},
		{"designer", []string{"deepseek-v4.1-flash-1214-q2"}},
		{"reviewer", []string{"deepseek-v4.1-flash-1214-q2", "claude-sonnet-5-5"}},
	}
	for _, tc := range cases {
		t.Run(tc.role, func(t *testing.T) {
			got, err := f.ByRole(tc.role)
			if err != nil {
				t.Fatalf("ByRole(%q): %v", tc.role, err)
			}
			if !sameStrings(idsOf(got), tc.want) {
				t.Fatalf("ByRole(%q) = %v, want %v (file order)", tc.role, idsOf(got), tc.want)
			}
		})
	}
}

func TestByRoleSkipsDisabledModels(t *testing.T) {
	doc := "models:\n" +
		modelEntry("on", "planner,executor", true) +
		modelEntry("off", "planner", false) +
		modelEntry("on2", "executor,planner", true)
	f, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	for _, role := range []string{"planner", "executor"} {
		got, err := f.ByRole(role)
		if err != nil {
			t.Fatalf("ByRole(%q): %v", role, err)
		}
		want := []string{"on", "on2"}
		if !sameStrings(idsOf(got), want) {
			t.Errorf("ByRole(%q) = %v, want %v (disabled entry skipped, file order kept)", role, idsOf(got), want)
		}
	}
}

func TestByRoleEmptyWhenNothingEnabledForRole(t *testing.T) {
	doc := "models:\n" + modelEntry("only-planner", "planner", false)
	f, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	got, err := f.ByRole("planner")
	if err != nil {
		t.Fatalf("ByRole(planner): %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ByRole(planner) = %v, want empty (only entry is disabled)", idsOf(got))
	}
}

func TestByRoleUnknownRole(t *testing.T) {
	f, err := Parse([]byte(validDoc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	_, err = f.ByRole("wizard")
	if err == nil {
		t.Fatal("ByRole accepted an unknown role")
	}
	if !strings.Contains(err.Error(), "unknown role") {
		t.Fatalf("error %q does not mention unknown role", err)
	}
}

// TestFileDefaultSplitExecutor: the owner knob (default_split_executor)
// is parsed and must name a registry model.
func TestFileDefaultSplitExecutor(t *testing.T) {
	base := `models:
  - id: local-x
    display_name: Local X
    location: local
    engine: ollama
    endpoint: http://localhost:1/v1
    roles: [executor]
    context_tokens: 1000
    vram_gb: 4
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 0
    enabled: true
    home_location: gpu
    fallback_location: cpu
`
	f, err := Parse([]byte(base + "default_split_executor: local-x\n"))
	if err != nil {
		t.Fatalf("Parse with a known knob: %v", err)
	}
	if f.DefaultSplitExecutor != "local-x" {
		t.Fatalf("DefaultSplitExecutor = %q, want local-x", f.DefaultSplitExecutor)
	}
	if _, err := Parse([]byte(base + "default_split_executor: no-such-model\n")); err == nil ||
		!strings.Contains(err.Error(), "default_split_executor") {
		t.Fatalf("Parse with an unknown knob = %v, want a default_split_executor error", err)
	}
}

// deviceDoc (M6.5a) is a registry with two devices: one local model on each
// device and one cloud model that names none.
const deviceDoc = `devices:
  - id: d0
    engine: llama.cpp
    endpoint: http://127.0.0.1:11434
    slots: 2
  - id: d1
    engine: llama.cpp
    endpoint: http://127.0.0.1:11435
    slots: 1
models:
  - id: a
    display_name: A
    location: local
    engine: llama.cpp
    endpoint: http://127.0.0.1:11434
    roles: [executor]
    context_tokens: 1024
    vram_gb: 4
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 0
    enabled: true
    home_location: gpu
    fallback_location: cpu
    device: d0
  - id: b
    display_name: B
    location: local
    engine: llama.cpp
    endpoint: http://127.0.0.1:11435
    roles: [executor]
    context_tokens: 1024
    vram_gb: 2
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 0
    enabled: true
    home_location: igpu
    fallback_location: cpu
    device: d1
  - id: cloud-a
    display_name: Cloud A
    location: cloud
    engine: anthropic
    endpoint: https://api.anthropic.com
    roles: [planner]
    context_tokens: 1024
    vram_gb: 0
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 3
    enabled: true
    home_location: cloud
    fallback_location: none
`

// loadDoc writes doc as a registry file and loads it through Load (the
// on-disk path Parse serves).
func loadDoc(t *testing.T, doc string) *File {
	t.Helper()
	p := filepath.Join(t.TempDir(), "models.yaml")
	if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
		t.Fatalf("write registry file: %v", err)
	}
	f, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return f
}

// TestLoadDevices (M6.5a): a two-device file loads, DeviceByID finds each
// device, and the local models name their devices.
func TestLoadDevices(t *testing.T) {
	f := loadDoc(t, deviceDoc)
	if len(f.Devices) != 2 {
		t.Fatalf("got %d devices, want 2", len(f.Devices))
	}
	d0, ok := f.DeviceByID("d0")
	if !ok || d0.Engine != "llama.cpp" || d0.Endpoint != "http://127.0.0.1:11434" || d0.Slots != 2 {
		t.Fatalf("DeviceByID(d0) = %+v, %v; want the d0 device", d0, ok)
	}
	d1, ok := f.DeviceByID("d1")
	if !ok || d1.Endpoint != "http://127.0.0.1:11435" || d1.Slots != 1 {
		t.Fatalf("DeviceByID(d1) = %+v, %v; want the d1 device", d1, ok)
	}
	if _, ok := f.DeviceByID("d9"); ok {
		t.Fatal("DeviceByID found a device that is not in the file")
	}
	if f.Models[0].Device != "d0" || f.Models[1].Device != "d1" {
		t.Errorf("local models name devices %q, %q; want d0, d1", f.Models[0].Device, f.Models[1].Device)
	}
	if f.Models[2].Device != "" {
		t.Errorf("cloud model names device %q; want none", f.Models[2].Device)
	}
}

// TestLoadDevicesErrors (M6.5a): each device violation is its own error.
func TestLoadDevicesErrors(t *testing.T) {
	mutate := func(line, replacement string) string {
		got := strings.Replace(deviceDoc, line, replacement, 1)
		if got == deviceDoc {
			t.Fatalf("mutation %q did not apply", line)
		}
		return got
	}
	cases := []struct {
		name string
		doc  string
		want string
	}{
		{"duplicate device id", mutate("  - id: d1\n", "  - id: d0\n"), "duplicate device id"},
		{"device with slots 0", mutate("    slots: 1", "    slots: 0"), "slots must be >= 1"},
		{"local model names unknown device", mutate("    device: d0", "    device: d9"), "is not in the registry"},
		{"cloud model with a device", mutate("    fallback_location: none\n", "    fallback_location: none\n    device: d0\n"), "cloud model cannot name a device"},
		{"model names a device in a file with no devices section",
			strings.Replace(validDoc, "    fallback_location: cpu\n", "    fallback_location: cpu\n    device: d0\n", 1), "no devices section"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "models.yaml")
			if err := os.WriteFile(p, []byte(tc.doc), 0o644); err != nil {
				t.Fatalf("write registry file: %v", err)
			}
			_, err := Load(p)
			if err == nil {
				t.Fatal("Load accepted an invalid document")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

// TestLoadNoDevicesUnchanged (M6.5a): a file without the devices section
// loads exactly as before and DeviceByID reports not found.
func TestLoadNoDevicesUnchanged(t *testing.T) {
	f := loadDoc(t, validDoc)
	if len(f.Devices) != 0 {
		t.Fatalf("Devices = %v, want none", f.Devices)
	}
	if f.Models[0].Device != "" {
		t.Fatalf("model a names device %q, want none", f.Models[0].Device)
	}
	if _, ok := f.DeviceByID("d0"); ok {
		t.Fatal("DeviceByID found a device in a file with no devices section")
	}
}

func TestAliasOf(t *testing.T) {
	f, err := Load("../../config/models.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"qwen4-35b-a3b": "mistral-5-nano", "mistral-5-nano": "mistral-5-nano", "nope": "nope"} {
		if got := f.Canonical(id); got != want {
			t.Errorf("Canonical(%q) = %q, want %q", id, got, want)
		}
	}
	for i := range f.Models {
		if f.Models[i].AliasOf != "" {
			f.Models[i].AliasOf = "nope"
		}
	}
	if f.Validate() == nil {
		t.Error("an alias of an unknown model passed validation")
	}
}
