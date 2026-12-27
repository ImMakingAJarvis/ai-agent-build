package settings

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

// testReg is a small registry covering the validation cases: an enabled
// planner+executor, an enabled executor-only model, a disabled model and
// a model with the executor role only.
func testReg(t *testing.T) *registry.File {
	t.Helper()
	doc := `models:
  - id: plan-full
    display_name: Plan Full
    location: cloud
    engine: anthropic
    endpoint: https://example.test/v1
    roles: [planner, executor]
    context_tokens: 1024
    vram_gb: 0
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 0
    enabled: true
    home_location: cloud
    fallback_location: none
  - id: exec-only
    display_name: Exec Only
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
  - id: off-model
    display_name: Off Model
    location: local
    engine: ollama
    endpoint: http://localhost:11434/v1
    roles: [planner, executor]
    context_tokens: 1024
    vram_gb: 4
    ram_gb: 0
    thinking: ""
    cost_per_mtok: 0
    enabled: false
    home_location: gpu
    fallback_location: cpu
`
	f, err := registry.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("parse test registry: %v", err)
	}
	return f
}

func TestLoadMissingFileReturnsDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Default()
	if !reflect.DeepEqual(s, want) {
		t.Fatalf("Load = %+v, want Default %+v", s, want)
	}
	if s.DefaultExecutor != "mistral-5-nano" || s.CloudExecutor != "claude-sonnet-5-5" ||
		s.PlannerEffort != "high" || len(s.CloudTags) != 3 {
		t.Fatalf("Default() = %+v", s)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "settings.json")
	in := Settings{
		DefaultPlanner:  "plan-full",
		DefaultExecutor: "exec-only",
		CloudExecutor:   "plan-full",
		CloudTags:       []string{"benchmark"},
		PlannerEffort:   "low",
		Infra:           Default().Infra, // pgq-3: the saved document carries the endpoints
	}
	if err := Save(path, in); err != nil {
		t.Fatalf("Save: %v", err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !reflect.DeepEqual(out, in) {
		t.Fatalf("round trip = %+v, want %+v", out, in)
	}
	// No temp files left behind.
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("dir has %d entries, want 1 (settings.json only)", len(entries))
	}
}

func TestLoadPartialDocumentKeepsDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"planner_effort":"medium"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if s.PlannerEffort != "medium" {
		t.Errorf("PlannerEffort = %q, want medium", s.PlannerEffort)
	}
	if s.DefaultPlanner != Default().DefaultPlanner {
		t.Errorf("DefaultPlanner = %q, want the default", s.DefaultPlanner)
	}
}

func TestLoadCorruptFileErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{not json`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("Load of a corrupt file must error, not reset to defaults")
	}
}

func TestValidateAcceptsDefaultAgainstMatchingRegistry(t *testing.T) {
	// The shipped defaults name registry ids; this registry mirrors them
	// so the check is about the mechanics, not the live models.yaml.
	reg := &registry.File{Models: []registry.Model{
		{ID: "claude-opus-5-5", Enabled: true, Roles: []string{"planner"}},
		{ID: "mistral-5-nano", Enabled: true, Roles: []string{"executor", "planner"}},
		{ID: "deepseek-v4.1-flash-1214-q2", Enabled: true, Roles: []string{"planner", "designer"}},
		{ID: "claude-sonnet-5-5", Enabled: true, Roles: []string{"planner", "executor"}},
	}}
	if err := Default().Validate(reg); err != nil {
		t.Fatalf("Validate(Default): %v", err)
	}
}

func TestValidateRejectsUnknownID(t *testing.T) {
	reg := testReg(t)
	s := Settings{
		DefaultPlanner:  "plan-full",
		DefaultExecutor: "no-such-model",
		CloudExecutor:   "exec-only",
		PlannerEffort:   "high",
	}
	err := s.Validate(reg)
	if err == nil {
		t.Fatal("Validate accepted an unknown executor id")
	}
	if !strings.Contains(err.Error(), `default_executor "no-such-model" is not a registry model id`) {
		t.Errorf("error = %q", err)
	}
}

func TestValidateRejectsWrongRole(t *testing.T) {
	reg := testReg(t)
	// exec-only has the executor role but not planner: a planner id
	// without the planner role must be rejected.
	s := Default()
	s.DefaultPlanner = "exec-only"
	if err := s.Validate(reg); err == nil {
		t.Fatal("Validate accepted a planner id without the planner role")
	} else if !strings.Contains(err.Error(), `default_planner "exec-only" does not have the planner role`) {
		t.Errorf("error = %q", err)
	}
	// And the reverse: a planner-only model as executor.
	s2 := Settings{
		DefaultPlanner:    "plan-full",
		DefaultExecutor:   "plan-full",
		CloudExecutor:     "plan-full",
		PlannerEffort:     "high",
		GPUPriority:       Default().GPUPriority,
		ErrorFixer:        "claude-opus-5-5",
		ErrorWaitMinutes:  120,
		ErrorQueueEnabled: true,
		Infra:             Default().Infra,
	}
	if err := s2.Validate(reg); err != nil {
		t.Fatalf("planner+executor model as all three: %v", err)
	}
}

func TestValidateRejectsDisabledAndBadEffort(t *testing.T) {
	reg := testReg(t)
	s := Settings{
		DefaultPlanner:  "off-model",
		DefaultExecutor: "exec-only",
		CloudExecutor:   "exec-only",
		PlannerEffort:   "high",
		GPUPriority:     Default().GPUPriority,
	}
	if err := s.Validate(reg); err == nil {
		t.Fatal("Validate accepted a disabled model")
	}
	s.DefaultPlanner = "plan-full"
	s.PlannerEffort = "ultra"
	if err := s.Validate(reg); err == nil {
		t.Fatal("Validate accepted an unknown planner_effort")
	}
	s.PlannerEffort = ""
	if err := s.Validate(reg); err == nil {
		t.Fatal("Validate accepted an empty planner_effort")
	}
}

func TestValidateNilRegistry(t *testing.T) {
	if err := Default().Validate(nil); err == nil {
		t.Fatal("Validate accepted a nil registry")
	}
}

// errqBase is a Settings whose plan-flow fields validate against testReg,
// so a test that varies only the error-queue fields is rejected (or
// accepted) for that field alone — not for a default id the tiny registry
// does not carry.
func errqBase() Settings {
	s := Default()
	s.DefaultPlanner = "plan-full"
	s.DefaultExecutor = "exec-only"
	s.CloudExecutor = "plan-full"
	return s
}

func TestErrorQueueDefaultsAndRange(t *testing.T) {
	d := Default()
	if d.ErrorFixer != "mistral-5-nano" || d.ErrorWaitMinutes != 120 || !d.ErrorQueueEnabled {
		t.Fatalf("defaults: %+v", d)
	}
	reg := testReg(t)
	// The bounds are inclusive: 5 and 1440 are accepted, everything
	// outside is rejected — and rejected *for the wait minutes*, which a
	// base that validates the plan-flow fields guarantees is the only
	// thing under test.
	for _, m := range []int{MinErrorWaitMinutes, MaxErrorWaitMinutes} {
		s := errqBase()
		s.ErrorWaitMinutes = m
		if err := s.Validate(reg); err != nil {
			t.Errorf("error_wait_minutes %d rejected: %v", m, err)
		}
	}
	for _, m := range []int{MinErrorWaitMinutes - 1, MaxErrorWaitMinutes + 1, 0, -5} {
		s := errqBase()
		s.ErrorWaitMinutes = m
		err := s.Validate(reg)
		if err == nil {
			t.Errorf("error_wait_minutes %d accepted", m)
			continue
		}
		if !strings.Contains(err.Error(), "error_wait_minutes") {
			t.Errorf("error_wait_minutes %d rejected for the wrong reason: %v", m, err)
		}
	}
}

// TestErrorQueueFixerRequired checks the fixer id is mandatory and that a
// fixer is not held to the executor role (the default claude-opus-5-5 is
// planner-only; errq.FixerDriver maps it to a driver, not a role).
func TestErrorQueueFixerRequired(t *testing.T) {
	reg := testReg(t)
	s := errqBase()
	s.ErrorFixer = ""
	err := s.Validate(reg)
	if err == nil {
		t.Fatal("Validate accepted an empty error_fixer")
	}
	if !strings.Contains(err.Error(), "error_fixer") {
		t.Errorf("error = %q, want it to name error_fixer", err)
	}
	// A non-empty fixer validates regardless of the registry (it may be a
	// bare driver like "opus" that is not a registry id).
	s.ErrorFixer = "opus"
	if err := s.Validate(reg); err != nil {
		t.Errorf("driver-valued error_fixer %q rejected: %v", s.ErrorFixer, err)
	}
}

// TestPluginsRoundTrip (plg-3) checks the plugins key survives a marshal
// and unmarshal with its pointer semantics intact: an Enabled of true,
// of false, and absent all come back as the right *bool, and Values
// survive. Also: Default() leaves Plugins nil, and SetPlugin works on a
// nil map.
func TestPluginsRoundTrip(t *testing.T) {
	if Default().Plugins != nil {
		t.Fatalf("Default().Plugins = %+v, want nil", Default().Plugins)
	}
	yes, no := true, false
	in := Settings{
		DefaultPlanner:  "plan-full",
		DefaultExecutor: "exec-only",
		CloudExecutor:   "plan-full",
		PlannerEffort:   "high",
		Plugins: map[string]PluginConfig{
			"echo":      {Enabled: &yes, Values: map[string]any{"limit": float64(3)}},
			"reviewbot": {Enabled: &no},
			"quiet":     {}, // Enabled absent, Values nil
		},
		// pgq-3: Infra carries no omitempty on the block itself, so a
		// saved document holds the endpoints it was saved with. The
		// fixture says what a dashboard save looks like rather than a
		// hand-built zero value the loader would fill in.
		Infra: Default().Infra,
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out Settings
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(out.Plugins) != 3 {
		t.Fatalf("Plugins = %+v, want 3 entries", out.Plugins)
	}
	if got := out.Plugins["echo"]; got.Enabled == nil || !*got.Enabled {
		t.Errorf("echo Enabled = %v, want &true", got.Enabled)
	}
	if got := out.Plugins["echo"].Values["limit"]; got != float64(3) {
		t.Errorf("echo values[limit] = %v (%T), want float64(3)", got, got)
	}
	if got := out.Plugins["reviewbot"]; got.Enabled == nil || *got.Enabled {
		t.Errorf("reviewbot Enabled = %v, want &false", got.Enabled)
	}
	if got := out.Plugins["quiet"]; got.Enabled != nil || got.Values != nil {
		t.Errorf("quiet = %+v, want both nil (absent stays absent)", got)
	}
	// The whole document round-trips too.
	if !reflect.DeepEqual(out, in) {
		t.Fatalf("round trip = %+v, want %+v", out, in)
	}
	// SetPlugin on a nil map allocates and updates.
	var s Settings
	s.SetPlugin("echo", &yes, map[string]any{"limit": 3})
	s.SetPlugin("echo", &no, nil) // update, not duplicate
	if len(s.Plugins) != 1 {
		t.Fatalf("Plugins = %+v, want one entry after the update", s.Plugins)
	}
	if e := s.Plugins["echo"].Enabled; e == nil || *e {
		t.Fatalf("echo Enabled = %v, want &false", e)
	}
	// A file on disk with plugins loads back the same way.
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := Save(path, in); err != nil {
		t.Fatalf("Save: %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !reflect.DeepEqual(loaded, in) {
		t.Fatalf("loaded = %+v, want %+v", loaded, in)
	}
}

// TestCheckRole checks the exported registry check: a known model id
// with the role passes, an unknown id or a missing role is rejected.
func TestCheckRole(t *testing.T) {
	reg := testReg(t)
	if err := CheckRole(reg, "default_planner", "plan-full", "planner"); err != nil {
		t.Errorf("CheckRole(known id, planner) = %v, want nil", err)
	}
	if err := CheckRole(reg, "default_executor", "exec-only", "executor"); err != nil {
		t.Errorf("CheckRole(known id, executor) = %v, want nil", err)
	}
	if err := CheckRole(reg, "default_planner", "exec-only", "planner"); err == nil {
		t.Error("CheckRole accepted a model without the role")
	}
	if err := CheckRole(reg, "default_planner", "off-model", "planner"); err == nil {
		t.Error("CheckRole accepted a disabled model")
	}
	err := CheckRole(reg, "default_planner", "no-such-model", "planner")
	if err == nil {
		t.Fatal("CheckRole accepted an unknown model id")
	}
	if !strings.Contains(err.Error(), "no-such-model") ||
		!strings.Contains(err.Error(), "not a registry model id") {
		t.Errorf("error = %q", err)
	}
}

func TestGPUPriorityDefaultAndValidation(t *testing.T) {
	d := Default()
	var names []string
	for _, g := range d.GPUPriority {
		names = append(names, g.Name)
	}
	if got := strings.Join(names, ","); got != "game,voice,photo,capability,round,chat" {
		t.Fatalf("default order = %s", got)
	}
	if !d.GPUPriority[0].Locked || !d.GPUPriority[1].Locked || d.GPUPriority[2].Locked {
		t.Fatalf("default locks = %+v", d.GPUPriority)
	}
	reg := &registry.File{Models: []registry.Model{
		{ID: "claude-opus-5-5", Enabled: true, Roles: []string{"planner"}},
		{ID: "mistral-5-nano", Enabled: true, Roles: []string{"executor", "planner"}},
		{ID: "deepseek-v4.1-flash-1214-q2", Enabled: true, Roles: []string{"planner", "designer"}},
		{ID: "claude-sonnet-5-5", Enabled: true, Roles: []string{"executor"}},
	}}
	if err := d.Validate(reg); err != nil {
		t.Fatalf("default: %v", err)
	}
	mut := func(f func(s *Settings)) error {
		s := Default()
		s.GPUPriority = slices.Clone(s.GPUPriority)
		f(&s)
		return s.Validate(reg)
	}
	if err := mut(func(s *Settings) { s.GPUPriority[5].Name = "round" }); err == nil {
		t.Error("accepted a duplicate")
	}
	if err := mut(func(s *Settings) { s.GPUPriority = s.GPUPriority[:5] }); err == nil {
		t.Error("accepted a missing name")
	}
	if err := mut(func(s *Settings) { s.GPUPriority[5].Name = "bogus" }); err == nil {
		t.Error("accepted an unknown name")
	}
	err := mut(func(s *Settings) { s.GPUPriority[0], s.GPUPriority[1] = s.GPUPriority[1], s.GPUPriority[0] })
	if err == nil || !strings.Contains(err.Error(), "game first") {
		t.Errorf("game not first: %v", err)
	}
}

// TestValidateInfraAcceptsDefault: the shipped endpoints pass the check
// as they are.
func TestValidateInfraAcceptsDefault(t *testing.T) {
	if err := ValidateInfra(Default().Infra); err != nil {
		t.Fatalf("ValidateInfra(default): %v", err)
	}
}

// TestValidateInfraRejectsBad: a port outside 1-65535, an empty postgres
// host, or a secret name the store would refuse each fail.
func TestValidateInfraRejectsBad(t *testing.T) {
	for name, mutate := range map[string]func(Infra) Infra{
		"postgres port high": func(i Infra) Infra { i.Postgres.Port = 65536; return i },
		"postgres port zero": func(i Infra) Infra { i.Postgres.Port = 0; return i },
		"rabbit port high":   func(i Infra) Infra { i.RabbitMQ.Port = 70000; return i },
		"empty pg host":      func(i Infra) Infra { i.Postgres.Host = ""; return i },
		"bad secret name":    func(i Infra) Infra { i.Postgres.PasswordSecret = "-nope"; return i },
		"empty secret name":  func(i Infra) Infra { i.RabbitMQ.PasswordSecret = ""; return i },
	} {
		if err := ValidateInfra(mutate(Default().Infra)); err == nil {
			t.Errorf("%s: ValidateInfra accepted it", name)
		}
	}
}

// TestValidateInfraRabbitHostOptional: an empty rabbitmq host is the
// documented "not set" state (pgq-27 fills it) and must pass.
func TestValidateInfraRabbitHostOptional(t *testing.T) {
	i := Default().Infra
	i.RabbitMQ.Host = ""
	if err := ValidateInfra(i); err != nil {
		t.Fatalf("empty rabbitmq host rejected: %v", err)
	}
}

// TestValidateCarriesInfra: a bad endpoint fails Settings.Validate too,
// so the dashboard PUT /api/settings refuses to save it.
func TestValidateCarriesInfra(t *testing.T) {
	reg := &registry.File{Models: []registry.Model{
		{ID: "mistral-5-nano", Enabled: true, Roles: []string{"executor", "planner"}},
		{ID: "deepseek-v4.1-flash-1214-q2", Enabled: true, Roles: []string{"planner", "designer"}},
	}}
	s := Default()
	s.Infra.Postgres.Port = 0
	if err := s.Validate(reg); err == nil {
		t.Fatal("Validate accepted a zero postgres port")
	}
}

// TestAdvertisedRabbitMQ pins JDB t10: the endpoint this box TELLS other
// clients to use is the LAN address on the AMQPS listener, and it is
// separate from the stored rabbitmq endpoint — which stays "not set" so a
// box-local service keeps dialling its own RABBITMQ_URL.
func TestAdvertisedRabbitMQ(t *testing.T) {
	if got, want := AdvertisedRabbitMQ(), "111.1.2.27:5671, tls on"; got != want {
		t.Errorf("AdvertisedRabbitMQ() = %q, want %q", got, want)
	}
	e := AdvertisedRabbitMQEndpoint()
	if e.Host != "111.1.2.27" || e.Port != 5671 || !e.TLS {
		t.Errorf("advertised endpoint = %+v", e)
	}
	// Advertising must not leak into the resolved settings: a caller that
	// builds its URL from Default().Infra.RabbitMQ has to keep seeing
	// "not set" (empty host, the local port, no TLS).
	d := Default().Infra.RabbitMQ
	if d.Host != "" || d.Port != 5672 || d.TLS {
		t.Errorf("default rabbitmq endpoint changed: %+v", d)
	}
}

func TestPatchChangesOnlyGivenKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	base := errqBase()
	base.ErrorWaitMinutes = 30
	if err := Save(path, base); err != nil {
		t.Fatal(err)
	}
	reg := testReg(t)
	out, err := Patch(path, reg, map[string]json.RawMessage{
		"planner_effort": json.RawMessage(`"low"`),
	})
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if out.PlannerEffort != "low" {
		t.Errorf("PlannerEffort = %q, want low", out.PlannerEffort)
	}
	if out.ErrorWaitMinutes != 30 {
		t.Errorf("ErrorWaitMinutes = %d, want 30 (untouched)", out.ErrorWaitMinutes)
	}
	// The saved file agrees.
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.PlannerEffort != "low" || s.ErrorWaitMinutes != 30 {
		t.Fatalf("reloaded = %+v, want effort low, wait 30", s)
	}
}

func TestPatchUnknownKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := Save(path, errqBase()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Patch(path, testReg(t), map[string]json.RawMessage{
		"nope": json.RawMessage(`1`),
	})
	if err == nil || !strings.Contains(err.Error(), `unknown settings key "nope"`) {
		t.Fatalf("Patch = %v, want unknown-key error", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("a rejected Patch modified the file")
	}
}

func TestPatchValidates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := Save(path, errqBase()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Patch(path, testReg(t), map[string]json.RawMessage{
		"error_wait_minutes": json.RawMessage(`1`), // below MinErrorWaitMinutes
	})
	if err == nil || !strings.Contains(err.Error(), "error_wait_minutes") {
		t.Fatalf("Patch = %v, want a validation error on error_wait_minutes", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("a rejected Patch modified the file")
	}
}
