// Package settings holds the plan-flow defaults (pf-1 of the plan-flow
// upgrades plan, docs/work-board/plan-flow-upgrades.md): which model
// plans and tasks run on by default, which cloud executor the task
// policy falls back to when local is not allowed, which task tags force
// cloud, and the planner's reasoning effort, plus each plugin's stored
// switches and values (plg-3, docs/work-board/plugins-plan.md).
//
// The store is one JSON file, <dataDir>/settings.json (the dashboard's
// data dir). The job store is the truth; Plane is never consulted for
// these defaults.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/secrets"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// Settings is the plan-flow defaults document.
type Settings struct {
	DefaultPlanner  string   `json:"default_planner"`  // registry id, role planner
	DefaultDesigner string   `json:"default_designer"` // registry id, role designer: draws the web pages in a plan; "" = the planner does
	DefaultExecutor string   `json:"default_executor"` // registry id, role executor
	CloudExecutor   string   `json:"cloud_executor"`   // used when policy says not local
	CloudTags       []string `json:"cloud_tags"`       // e.g. ["benchmark","self-test","timing"]
	PlannerEffort   string   `json:"planner_effort"`   // off|low|medium|high

	// Error queue (eq-1, docs/plans errq): failed jobs go to a fixer
	// while the failed job waits, up to ErrorWaitMinutes.
	ErrorFixer        string `json:"error_fixer"`         // starting rung of the fixer ladder: registry id or driver (local, haiku, sonnet, opus)
	ErrorWaitMinutes  int    `json:"error_wait_minutes"`  // 5-1440
	ErrorQueueEnabled bool   `json:"error_queue_enabled"` // master switch

	// GPUPriority (pf-7) orders who gets the 4090; index 0 = highest.
	GPUPriority []GPUTenant `json:"gpu_priority"`

	// Users (mu-8, docs/multi-user.md §5): per-user priority and
	// GPU-preempt overrides, keyed by user id. An absent key keeps the
	// role default; the settings page (/settings) edits them. Override
	// ids need not exist in users.json — the two files are independent.
	Users map[string]users.UserOverride `json:"users,omitempty"`

	// Plugins (plg-3, docs/work-board/plugins-plan.md): per-plugin
	// switches and values, keyed by plugin id. Validate does NOT look at
	// it — manifests live in their own packages and correctness is
	// enforced by plugin.ValidateValues at the API boundary.
	Plugins map[string]PluginConfig `json:"plugins,omitempty"`

	// Infra (pgq-3): where the two shared infrastructure endpoints live.
	// The dashboard renders and edits them (/settings, GET /api/infra) and
	// internal/infra turns them into a DSN / AMQP URL; neither the
	// dashboard nor any other service holds the value itself — only the
	// NAME of the secret that carries it.
	Infra Infra `json:"infra"`
}

// Endpoint is one shared infrastructure endpoint: where it is, how to
// reach it, and the NAME of the secret that holds its password.
// PasswordSecret is a secrets-store name, never the value — the value is
// read locally by the caller that needs it (internal/infra).
type Endpoint struct {
	Host           string `json:"host"`
	Port           int    `json:"port"`
	TLS            bool   `json:"tls"`
	Database       string `json:"database,omitempty"` // postgres
	VHost          string `json:"vhost,omitempty"`    // rabbitmq
	User           string `json:"user"`
	PasswordSecret string `json:"password_secret"` // a secrets-store NAME
}

// Infra is the pair of shared endpoints the plan-flow jobs talk to.
type Infra struct {
	Postgres Endpoint `json:"postgres"`
	RabbitMQ Endpoint `json:"rabbitmq"`
}

// DefaultPostgres returns the postgres endpoint every fresh install
// starts from: the shared box, verified TLS, the app user and its
// secret name.
func DefaultPostgres() Endpoint {
	return Endpoint{
		Host:           "111.1.2.27",
		Port:           5432,
		TLS:            true,
		Database:       "jarvis",
		User:           "jarvis_app",
		PasswordSecret: "postgres-app",
	}
}

// DefaultRabbitMQ returns the rabbitmq endpoint. Host is empty on
// purpose: "not set" means callers keep their RABBITMQ_URL or their own
// default until the move (pgq-27) fills it in.
func DefaultRabbitMQ() Endpoint {
	return Endpoint{
		Port:           5672,
		TLS:            false,
		VHost:          "/",
		User:           "jarvis",
		PasswordSecret: "rabbitmq-jarvis",
	}
}

// AdvertisedRabbitHost and AdvertisedRabbitPort are the broker endpoint
// this box TELLS OTHER CLIENTS to use (JDB t10): the LAN address, on the
// AMQPS listener rabbitmq/rabbitmq.conf opens. Everything on the box
// itself keeps dialing what queue.ResolveURL() returns ($RABBITMQ_URL,
// then the settings endpoint — 127.0.0.1:5672 for this box); advertising
// is read-only and changes no dial.
const (
	AdvertisedRabbitHost = "111.1.2.27"
	AdvertisedRabbitPort = 5671
)

// AdvertisedRabbitMQEndpoint is the advertised endpoint as data, for a
// caller that wants the fields rather than the rendered line. It is NOT
// Default().Infra.RabbitMQ: that one stays "not set" so a box-local
// service keeps its own RABBITMQ_URL, and the two must not be confused.
func AdvertisedRabbitMQEndpoint() Endpoint {
	return Endpoint{
		Host:  AdvertisedRabbitHost,
		Port:  AdvertisedRabbitPort,
		TLS:   true,
		VHost: "/",
		User:  "jarvis",
	}
}

// AdvertisedRabbitMQ renders the advertised endpoint the way the settings
// page, GET /api/infra and the jarvis-mq help print it — for example
// "111.1.2.27:5671, tls on". One renderer, so the page, the API and the
// CLI cannot drift into three different answers.
func AdvertisedRabbitMQ() string {
	e := AdvertisedRabbitMQEndpoint()
	tls := "tls off"
	if e.TLS {
		tls = "tls on"
	}
	return fmt.Sprintf("%s:%d, %s", e.Host, e.Port, tls)
}

// PluginConfig is one plugin's stored settings: the on/off switch (a
// pointer — nil means "not set, use the manifest default") and the
// field values declared by the plugin's manifest.
type PluginConfig struct {
	Enabled *bool          `json:"enabled,omitempty"`
	Values  map[string]any `json:"values,omitempty"`
}

// SetPlugin records the stored config for plugin id, creating the map
// when needed. It is safe on a Settings whose Plugins is nil.
func (s *Settings) SetPlugin(id string, enabled *bool, values map[string]any) {
	if s.Plugins == nil {
		s.Plugins = map[string]PluginConfig{}
	}
	s.Plugins[id] = PluginConfig{Enabled: enabled, Values: values}
}

// GPUTenant is one row of the GPU priority list.
type GPUTenant struct {
	Name   string `json:"name"`   // game, voice, photo, capability, round, chat
	Locked bool   `json:"locked"` // true: once running, nothing below OR equal may preempt it
}

// GPUTenants are the six tenants the priority list must hold, once each.
var GPUTenants = []string{"game", "voice", "photo", "capability", "round", "chat"}

// Error-queue wait bounds, in minutes.
const (
	MinErrorWaitMinutes = 5
	MaxErrorWaitMinutes = 1440
)

// Efforts are the accepted planner reasoning efforts.
var Efforts = []string{"off", "low", "medium", "high"}

// Default returns the defaults every fresh install starts from.
//
// The planner and the executor are both the local brain, mistral-5-nano on
// Strata (Nathan, 2026-12-13: the default planning worker is local — cloud
// models are opt-in). Planning ran on claude-opus-5-5 from PR #400
// (2026-12-12) until then; the brain's registry entry carries the planner
// role again so this default validates, and the plan worker runs it where
// it is — Strata serves a fixed model, so no swap and no unload
// (internal/planworker, residentEngine).
func Default() Settings {
	return Settings{
		DefaultPlanner:  "mistral-5-nano",
		DefaultExecutor: "mistral-5-nano",
		CloudExecutor:   "claude-sonnet-5-5",
		CloudTags:       []string{"benchmark", "self-test", "timing"},
		PlannerEffort:   "high",

		// The error fixer's STARTING rung (internal/errq Ladder: local →
		// haiku → sonnet → opus). Local first, for free (2026-12-13).
		ErrorFixer:        "mistral-5-nano",
		ErrorWaitMinutes:  120,
		ErrorQueueEnabled: true,

		GPUPriority: []GPUTenant{
			{Name: "game", Locked: true},
			{Name: "voice", Locked: true},
			{Name: "photo"},
			{Name: "capability"},
			{Name: "round"},
			{Name: "chat"},
		},

		Infra: Infra{
			Postgres: DefaultPostgres(),
			RabbitMQ: DefaultRabbitMQ(),
		},
	}
}

// Load reads the settings file at path. A missing file is not an error:
// it yields Default(). A file that exists but does not parse is an
// error — silently resetting to the defaults would hide a corruption.
// Keys absent from an otherwise valid file keep their Default() value,
// so the document can grow without a migration.
func Load(path string) (Settings, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("read settings %s: %w", path, err)
	}
	s := Default()
	if err := json.Unmarshal(data, &s); err != nil {
		return Settings{}, fmt.Errorf("parse settings %s: %w", path, err)
	}
	return s, nil
}

// Patch loads the stored settings, replaces only the given top-level keys
// with the given JSON values, validates against the registry and saves
// atomically. Unknown keys are an error. It returns the saved settings.
// Keys the patch omits keep their stored value (defaults where the file
// has none), so a client may send a single field of the document.
func Patch(path string, reg *registry.File, keys map[string]json.RawMessage) (Settings, error) {
	st, err := Load(path)
	if err != nil {
		return Settings{}, err
	}
	doc, err := json.Marshal(st)
	if err != nil {
		return Settings{}, fmt.Errorf("encode settings: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(doc, &fields); err != nil {
		return Settings{}, fmt.Errorf("encode settings: %w", err)
	}
	// omitempty fields (users) vanish from the document when empty but
	// remain patchable keys, so the struct tags join the known set.
	for _, f := range reflect.VisibleFields(reflect.TypeOf(Settings{})) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name != "" && name != "-" {
			if _, ok := fields[name]; !ok {
				fields[name] = nil
			}
		}
	}
	for k, v := range keys {
		if _, ok := fields[k]; !ok {
			return Settings{}, fmt.Errorf("unknown settings key %q", k)
		}
		fields[k] = v
	}
	doc, err = json.Marshal(fields)
	if err != nil {
		return Settings{}, fmt.Errorf("encode settings: %w", err)
	}
	out := Default()
	if err := json.Unmarshal(doc, &out); err != nil {
		return Settings{}, fmt.Errorf("parse patched settings: %w", err)
	}
	if err := out.Validate(reg); err != nil {
		return Settings{}, err
	}
	if err := Save(path, out); err != nil {
		return Settings{}, err
	}
	return out, nil
}

// Save writes s to path atomically: a temp file in the same directory,
// then a rename. The parent directory is created if missing.
func Save(path string, s Settings) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create settings dir %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp settings file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write temp settings file: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("chmod temp settings file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close temp settings file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("rename settings file: %w", err)
	}
	return nil
}

// Validate checks the settings against the model registry: every id
// must exist, be enabled, and carry the role the field names. A nil or
// empty registry is an error — validating against nothing would accept
// anything.
func (s Settings) Validate(reg *registry.File) error {
	if reg == nil || len(reg.Models) == 0 {
		return fmt.Errorf("settings: no model registry to validate against")
	}
	for _, f := range []struct {
		field string
		id    string
		role  string
	}{
		{"default_planner", s.DefaultPlanner, "planner"},
		{"default_executor", s.DefaultExecutor, "executor"},
		{"cloud_executor", s.CloudExecutor, "executor"},
	} {
		if f.id == "" {
			return fmt.Errorf("settings: %s must be set", f.field)
		}
		if err := CheckRole(reg, f.field, f.id, f.role); err != nil {
			return err
		}
	}
	if s.DefaultDesigner != "" {
		if err := CheckRole(reg, "default_designer", s.DefaultDesigner, "designer"); err != nil {
			return err
		}
	}
	if !slices.Contains(Efforts, s.PlannerEffort) {
		return fmt.Errorf("settings: planner_effort %q (want one of %s)",
			s.PlannerEffort, strings.Join(Efforts, ", "))
	}
	if s.ErrorWaitMinutes < MinErrorWaitMinutes || s.ErrorWaitMinutes > MaxErrorWaitMinutes {
		return fmt.Errorf("settings: error_wait_minutes %d (want %d-%d)",
			s.ErrorWaitMinutes, MinErrorWaitMinutes, MaxErrorWaitMinutes)
	}
	if s.ErrorFixer == "" {
		return fmt.Errorf("settings: error_fixer must be set")
	}
	if err := s.validateGPUPriority(); err != nil {
		return err
	}
	if err := ValidateInfra(s.Infra); err != nil {
		return err
	}
	return s.validateUsers()
}

// ValidateInfra checks the shared endpoints: postgres must say where it
// is, both ports must be legal, and both secret names must be names the
// secrets store would accept. RabbitMQ's host may be empty — that means
// "not set yet" (pgq-27 fills it) and callers keep their own URL.
func ValidateInfra(i Infra) error {
	if i.Postgres.Host == "" {
		return fmt.Errorf("settings: infra.postgres.host must be set")
	}
	if err := validateEndpoint("infra.postgres", i.Postgres, true); err != nil {
		return err
	}
	return validateEndpoint("infra.rabbitmq", i.RabbitMQ, false)
}

// validateEndpoint checks one endpoint. requireHost is postgres' rule:
// it must have somewhere to connect. A rabbitmq endpoint with no host is
// the documented "not set" state and passes.
func validateEndpoint(field string, e Endpoint, requireHost bool) error {
	if requireHost && e.Host == "" {
		return fmt.Errorf("settings: %s.host must be set", field)
	}
	if e.Port < 1 || e.Port > 65535 {
		return fmt.Errorf("settings: %s.port %d (want 1-65535)", field, e.Port)
	}
	if err := secrets.ValidateName(e.PasswordSecret); err != nil {
		return fmt.Errorf("settings: %s.%w", field, err)
	}
	return nil
}

// validateUsers is the light mu-8 check on the per-user overrides: an
// override key must be a non-empty id. Whether the id exists in
// users.json is NOT checked — settings and users are independent files.
func (s Settings) validateUsers() error {
	for id := range s.Users {
		if id == "" {
			return fmt.Errorf("settings: users has an override with an empty id")
		}
	}
	return nil
}

// validateGPUPriority requires each tenant exactly once, game first.
func (s Settings) validateGPUPriority() error {
	seen := map[string]bool{}
	for _, t := range s.GPUPriority {
		if !slices.Contains(GPUTenants, t.Name) {
			return fmt.Errorf("settings: gpu_priority has unknown tenant %q (want %s)",
				t.Name, strings.Join(GPUTenants, ", "))
		}
		if seen[t.Name] {
			return fmt.Errorf("settings: gpu_priority lists %q twice", t.Name)
		}
		seen[t.Name] = true
	}
	for _, n := range GPUTenants {
		if !seen[n] {
			return fmt.Errorf("settings: gpu_priority is missing %q", n)
		}
	}
	if s.GPUPriority[0].Name != "game" {
		return fmt.Errorf("settings: gpu_priority must keep game first (a running game owns the GPU), got %q first",
			s.GPUPriority[0].Name)
	}
	return nil
}

// CheckRole verifies that id names an enabled registry model with role.
// It is the single definition of "this model id exists in the registry
// with this role"; plugin model fields use it too (plg-1,
// docs/work-board/plugins-plan.md). The registry and role come in as
// arguments — this package holds no registry of its own.
func CheckRole(reg *registry.File, field, id, role string) error {
	for _, m := range reg.Models {
		if m.ID != id {
			continue
		}
		if !m.Enabled {
			return fmt.Errorf("settings: %s %q is disabled in the registry", field, id)
		}
		if !slices.Contains(m.Roles, role) {
			return fmt.Errorf("settings: %s %q does not have the %s role (has %s)",
				field, id, role, strings.Join(m.Roles, ", "))
		}
		return nil
	}
	return fmt.Errorf("settings: %s %q is not a registry model id", field, id)
}
