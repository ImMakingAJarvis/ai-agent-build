package plugin

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
)

// testRegistry is a small registry for the model-field checks; it goes
// through settings.CheckRole, the one definition (plg-1).
func testRegistry() *registry.File {
	return &registry.File{Models: []registry.Model{
		{ID: "brain", Enabled: true, Roles: []string{"planner", "executor"}},
		{ID: "helper", Enabled: true, Roles: []string{"executor"}},
		{ID: "off", Enabled: false, Roles: []string{"executor"}},
		{ID: "planonly", Enabled: true, Roles: []string{"planner"}},
	}}
}

func baseManifest() Manifest {
	return Manifest{
		ID:       "review-auto",
		Name:     "Review automation",
		Summary:  "Wakes reviewers when a PR opens.",
		Listens:  []string{"github.pull_request", "agent.*.done"},
		Settings: []Field{{Key: "max_rounds", Type: TypeInt, Default: 3, Min: 1, Max: 10}},
	}
}

func TestValidateManifest(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Manifest)
		wantErr string // "" means the manifest must validate
	}{
		{name: "valid", mutate: nil},
		{name: "no settings fields", mutate: func(m *Manifest) { m.Settings = nil }},
		{name: "nil default allowed", mutate: func(m *Manifest) { m.Settings[0].Default = nil }},
		{name: "empty id", mutate: func(m *Manifest) { m.ID = "" }, wantErr: "id"},
		{name: "uppercase id", mutate: func(m *Manifest) { m.ID = "Review-Auto" }, wantErr: "id"},
		{name: "trailing dash id", mutate: func(m *Manifest) { m.ID = "review-auto-" }, wantErr: "id"},
		{name: "double dash id", mutate: func(m *Manifest) { m.ID = "review--auto" }, wantErr: "id"},
		{name: "underscore id", mutate: func(m *Manifest) { m.ID = "review_auto" }, wantErr: "id"},
		{name: "empty name", mutate: func(m *Manifest) { m.Name = "" }, wantErr: "name"},
		{name: "empty summary", mutate: func(m *Manifest) { m.Summary = "" }, wantErr: "summary"},
		{name: "no listens", mutate: func(m *Manifest) { m.Listens = nil }, wantErr: "listens"},
		{name: "empty pattern", mutate: func(m *Manifest) { m.Listens = []string{""} }, wantErr: "pattern"},
		{name: "empty segment", mutate: func(m *Manifest) { m.Listens = []string{"job..done"} }, wantErr: "segment"},
		{name: "uppercase segment", mutate: func(m *Manifest) { m.Listens = []string{"job.DONE"} }, wantErr: "segment"},
		{name: "bad segment char", mutate: func(m *Manifest) { m.Listens = []string{"job.done!"} }, wantErr: "segment"},
		{name: "wildcards allowed", mutate: func(m *Manifest) { m.Listens = []string{"board.#", "agent.*.done"} }, wantErr: ""},
		{name: "duplicate field key", mutate: func(m *Manifest) {
			m.Settings = append(m.Settings, Field{Key: "max_rounds", Type: TypeInt})
		}, wantErr: "duplicate"},
		{name: "uppercase field key", mutate: func(m *Manifest) { m.Settings[0].Key = "MaxRounds" }, wantErr: "key"},
		{name: "dashed field key", mutate: func(m *Manifest) { m.Settings[0].Key = "max-rounds" }, wantErr: "key"},
		{name: "unknown field type", mutate: func(m *Manifest) { m.Settings[0].Type = "float" }, wantErr: "type"},
		{name: "empty field type", mutate: func(m *Manifest) { m.Settings[0].Type = "" }, wantErr: "type"},
		{name: "bool default wrong type", mutate: func(m *Manifest) {
			m.Settings = []Field{{Key: "on", Type: TypeBool, Default: "yes"}}
		}, wantErr: "not a bool"},
		{name: "int default string", mutate: func(m *Manifest) { m.Settings[0].Default = "3" }, wantErr: "not an int"},
		{name: "int default fractional float", mutate: func(m *Manifest) { m.Settings[0].Default = 3.5 }, wantErr: "whole number"},
		{name: "int default whole float ok", mutate: func(m *Manifest) { m.Settings[0].Default = float64(3) }, wantErr: ""},
		{name: "string default wrong type", mutate: func(m *Manifest) {
			m.Settings = []Field{{Key: "who", Type: TypeString, Default: 7}}
		}, wantErr: "not a string"},
		{name: "strings default wrong type", mutate: func(m *Manifest) {
			m.Settings = []Field{{Key: "ks", Type: TypeStrings, Default: "question"}}
		}, wantErr: "not a []string"},
		{name: "enum default not in options", mutate: func(m *Manifest) {
			m.Settings = []Field{{Key: "effort", Type: TypeEnum, Options: []string{"low", "high"}, Default: "max"}}
		}, wantErr: "not one of its options"},
		{name: "enum empty options", mutate: func(m *Manifest) {
			m.Settings = []Field{{Key: "effort", Type: TypeEnum, Default: "low"}}
		}, wantErr: "no options"},
		{name: "model empty role", mutate: func(m *Manifest) {
			m.Settings = []Field{{Key: "model", Type: TypeModel, Default: "brain"}}
		}, wantErr: "no role"},
		{name: "model default wrong type", mutate: func(m *Manifest) {
			m.Settings = []Field{{Key: "model", Type: TypeModel, Role: "executor", Default: 7}}
		}, wantErr: "not a string"},
		{name: "int min above max", mutate: func(m *Manifest) { m.Settings[0].Min, m.Settings[0].Max = 10, 1 }, wantErr: "min"},
		{name: "int one bound only", mutate: func(m *Manifest) { m.Settings[0].Max = 0 }, wantErr: ""},
		{name: "concurrency above cap", mutate: func(m *Manifest) { m.Concurrency = MaxConcurrency + 1 }, wantErr: "concurrency"},
		{name: "concurrency negative", mutate: func(m *Manifest) { m.Concurrency = -1 }, wantErr: "concurrency"},
		{name: "timeout above cap", mutate: func(m *Manifest) { m.Timeout = MaxTimeout + time.Second }, wantErr: "timeout"},
		{name: "timeout negative", mutate: func(m *Manifest) { m.Timeout = -time.Second }, wantErr: "timeout"},
		{name: "zero concurrency and timeout ok", mutate: func(m *Manifest) { m.Concurrency, m.Timeout = 0, 0 }, wantErr: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := baseManifest()
			if tc.mutate != nil {
				tc.mutate(&m)
			}
			err := ValidateManifest(m)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateManifest(%+v) = %v, want nil", m.ID, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateManifest accepted a manifest it should reject (want error containing %q)", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not mention %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestValidateFields(t *testing.T) {
	tests := []struct {
		name    string
		fields  []Field
		wantErr string // "" means the fields must validate
	}{
		{name: "empty field list", fields: nil},
		{name: "bad key", fields: []Field{{Key: "Bad-Key", Type: TypeString}}, wantErr: "must match [a-z0-9_]+"},
		{name: "duplicate key", fields: []Field{
			{Key: "same", Type: TypeString},
			{Key: "same", Type: TypeString},
		}, wantErr: "duplicate field key"},
		{name: "enum without options", fields: []Field{{Key: "choice", Type: TypeEnum}}, wantErr: "has no options"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateFields("test-plugin", tc.fields)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateFields(%+v) = %v, want nil", tc.fields, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateFields accepted fields it should reject (want error containing %q)", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not mention %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestValidateValues(t *testing.T) {
	reg := testRegistry()
	modelField := Field{Key: "model", Type: TypeModel, Role: "executor"}
	tests := []struct {
		name    string
		fields  []Field
		values  map[string]any
		wantErr string // "" means it must validate
	}{
		{name: "empty", fields: baseManifest().Settings, values: map[string]any{}},
		{name: "unknown key", fields: baseManifest().Settings, values: map[string]any{"nope": 1}, wantErr: "unknown setting key"},
		{name: "null value", fields: baseManifest().Settings, values: map[string]any{"max_rounds": nil}, wantErr: "null"},
		{name: "int from go int", fields: baseManifest().Settings, values: map[string]any{"max_rounds": 5}},
		{name: "int from json float64 whole", fields: baseManifest().Settings, values: map[string]any{"max_rounds": float64(5)}},
		{name: "int fractional", fields: baseManifest().Settings, values: map[string]any{"max_rounds": 3.5}, wantErr: "whole number"},
		{name: "int wrong type", fields: baseManifest().Settings, values: map[string]any{"max_rounds": "5"}, wantErr: "not an int"},
		{name: "int below min", fields: baseManifest().Settings, values: map[string]any{"max_rounds": float64(0)}, wantErr: "below the minimum"},
		{name: "int above max", fields: baseManifest().Settings, values: map[string]any{"max_rounds": float64(11)}, wantErr: "above the maximum"},
		{name: "bool ok", fields: []Field{{Key: "on", Type: TypeBool}}, values: map[string]any{"on": true}},
		{name: "bool wrong type", fields: []Field{{Key: "on", Type: TypeBool}}, values: map[string]any{"on": "true"}, wantErr: "not a bool"},
		{name: "string ok", fields: []Field{{Key: "who", Type: TypeString}}, values: map[string]any{"who": "alice"}},
		{name: "string wrong type", fields: []Field{{Key: "who", Type: TypeString}}, values: map[string]any{"who": 7}, wantErr: "not a string"},
		{name: "strings from go slice", fields: []Field{{Key: "ks", Type: TypeStrings}}, values: map[string]any{"ks": []string{"a", "b"}}},
		{name: "strings from json array", fields: []Field{{Key: "ks", Type: TypeStrings}}, values: map[string]any{"ks": []any{"a", "b"}}},
		{name: "strings json array with number", fields: []Field{{Key: "ks", Type: TypeStrings}}, values: map[string]any{"ks": []any{"a", 2}}, wantErr: "not a string"},
		{name: "strings wrong type", fields: []Field{{Key: "ks", Type: TypeStrings}}, values: map[string]any{"ks": "a"}, wantErr: "not a list"},
		{name: "enum ok", fields: []Field{{Key: "effort", Type: TypeEnum, Options: []string{"low", "high"}}}, values: map[string]any{"effort": "high"}},
		{name: "enum bad value", fields: []Field{{Key: "effort", Type: TypeEnum, Options: []string{"low", "high"}}}, values: map[string]any{"effort": "max"}, wantErr: "not one of its options"},
		{name: "model unknown id", fields: []Field{modelField}, values: map[string]any{"model": "gpt-9"}, wantErr: "not a registry model id"},
		{name: "model disabled", fields: []Field{modelField}, values: map[string]any{"model": "off"}, wantErr: "disabled"},
		{name: "model wrong role", fields: []Field{modelField}, values: map[string]any{"model": "planonly"}, wantErr: "executor role"},
		{name: "model ok", fields: []Field{modelField}, values: map[string]any{"model": "brain"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateValues(tc.fields, tc.values, reg)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateValues = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateValues accepted values it should reject (want error containing %q)", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not mention %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestResolve(t *testing.T) {
	m := Manifest{
		ID: "p",
		Settings: []Field{
			{Key: "max_rounds", Type: TypeInt, Default: 3},
			{Key: "mirror", Type: TypeBool, Default: true},
			{Key: "who", Type: TypeString}, // no default
		},
	}
	got := Resolve(m, map[string]any{
		"max_rounds": float64(7), // stored overrides the default
		"ghost":      "x",        // undeclared: dropped
	})
	if v, _ := got.Int("max_rounds"); v != 7 {
		t.Errorf("max_rounds = %d, want 7", v)
	}
	if v, _ := got.Bool("mirror"); !v {
		t.Errorf("mirror = %v, want the default true", v)
	}
	if _, ok := got["who"]; ok {
		t.Errorf("who should be absent: no default, nothing stored")
	}
	if _, ok := got["ghost"]; ok {
		t.Errorf("undeclared stored key leaked into resolved values")
	}
}

func TestEnabled(t *testing.T) {
	m := Manifest{ID: "p"}
	if Enabled(m, nil) {
		t.Error("no stored switch, DefaultEnabled false: want false")
	}
	m.DefaultEnabled = true
	if !Enabled(m, nil) {
		t.Error("no stored switch, DefaultEnabled true: want true")
	}
	off := false
	if Enabled(m, &off) {
		t.Error("stored false beats DefaultEnabled true: want false")
	}
	on := true
	m.DefaultEnabled = false
	if !Enabled(m, &on) {
		t.Error("stored true beats DefaultEnabled false: want true")
	}
}

func TestValuesGetters(t *testing.T) {
	v := Values{
		"b":   true,
		"i":   float64(3), // JSON shape
		"j":   9,          // Go shape
		"s":   "x",
		"ss":  []any{"a", "b"},
		"f":   3.5,
		"bad": "not-an-int",
	}
	if b, err := v.Bool("b"); err != nil || !b {
		t.Errorf("Bool(b) = %v, %v; want true, nil", b, err)
	}
	if b, err := v.Bool("missing"); err != nil || b {
		t.Errorf("Bool(missing) = %v, %v; want false, nil (zero value for unknown keys)", b, err)
	}
	if _, err := v.Bool("s"); err == nil {
		t.Error("Bool(s) with a string value: want an error")
	}
	if n, err := v.Int("i"); err != nil || n != 3 {
		t.Errorf("Int(i) = %d, %v; want 3, nil", n, err)
	}
	if n, err := v.Int("j"); err != nil || n != 9 {
		t.Errorf("Int(j) = %d, %v; want 9, nil", n, err)
	}
	if n, err := v.Int("missing"); err != nil || n != 0 {
		t.Errorf("Int(missing) = %d, %v; want 0, nil", n, err)
	}
	if _, err := v.Int("f"); err == nil {
		t.Error("Int(f) with 3.5: want an error")
	}
	if _, err := v.Int("bad"); err == nil {
		t.Error("Int(bad) with a string: want an error")
	}
	if s, err := v.String("s"); err != nil || s != "x" {
		t.Errorf("String(s) = %q, %v; want x, nil", s, err)
	}
	if s, err := v.String("missing"); err != nil || s != "" {
		t.Errorf("String(missing) = %q, %v; want empty, nil", s, err)
	}
	if _, err := v.String("i"); err == nil {
		t.Error("String(i) with a number: want an error")
	}
	if ss, err := v.Strings("ss"); err != nil || len(ss) != 2 || ss[1] != "b" {
		t.Errorf("Strings(ss) = %v, %v; want [a b], nil", ss, err)
	}
	if ss, err := v.Strings("missing"); err != nil || ss != nil {
		t.Errorf("Strings(missing) = %v, %v; want nil, nil", ss, err)
	}
}

// TestJSONRoundTrip is the plan's check: {"max_rounds": 3} decoded with
// encoding/json must validate as an int, not be rejected as a float,
// and the Values must survive a marshal/unmarshal round trip.
func TestJSONRoundTrip(t *testing.T) {
	m := baseManifest()
	if err := ValidateManifest(m); err != nil {
		t.Fatalf("base manifest does not validate: %v", err)
	}
	var stored map[string]any
	if err := json.Unmarshal([]byte(`{"max_rounds": 3}`), &stored); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if err := ValidateValues(m.Settings, stored, testRegistry()); err != nil {
		t.Fatalf(`{"max_rounds": 3} must validate as an int, got %v`, err)
	}
	got := Resolve(m, stored)
	n, err := got.Int("max_rounds")
	if err != nil || n != 3 {
		t.Fatalf("Int(max_rounds) = %d, %v; want 3, nil", n, err)
	}
	// Round trip: the resolved values re-encode and re-decode unchanged.
	enc, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back map[string]any
	if err := json.Unmarshal(enc, &back); err != nil {
		t.Fatalf("unmarshal back: %v", err)
	}
	if err := ValidateValues(m.Settings, back, testRegistry()); err != nil {
		t.Fatalf("round-tripped values must still validate: %v", err)
	}
	// A fractional number is still rejected — the int check is real.
	if err := ValidateValues(m.Settings, map[string]any{"max_rounds": 2.5}, testRegistry()); err == nil {
		t.Fatal(`{"max_rounds": 2.5} must not validate as an int`)
	}
}

// TestPluginInterface compiles a minimal plugin against the interface,
// the way internal/plugins/<name>/ packages will.
type fakePlugin struct{}

func (fakePlugin) Manifest() Manifest { return baseManifest() }
func (fakePlugin) Handle(ctx context.Context, d Delivery, env Env) error {
	return nil
}

var _ Plugin = fakePlugin{}

func TestDeliveryAttempt(t *testing.T) {
	d := Delivery{RoutingKey: "agent.j1.done", Body: []byte(`{}`), MessageID: "m1", Attempt: 1}
	if d.Attempt != 1 || d.RoutingKey != "agent.j1.done" {
		t.Errorf("delivery = %+v", d)
	}
}
