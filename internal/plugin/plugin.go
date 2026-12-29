// Package plugin is the declaration layer of the plugin system
// (plg-1, docs/work-board/plugins-plan.md). A plugin is a Go package
// under internal/plugins/<name>/ that implements Plugin; its Manifest
// is the single declaration everything else reads: the host binds the
// plugin's queue from Listens, the dashboard renders the switch and
// the Settings fields, and the spec test checks the spec exists.
//
// This package holds types and validation only. The runtime (switch,
// retry, breaker, timeout, status) lands in internal/plugin/host
// (plg-4), which also carries the production Env implementation in
// its env.go.
package plugin

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/redis/go-redis/v9"
)

// Field types. Type is one of these six.
const (
	TypeBool    = "bool"
	TypeInt     = "int"
	TypeString  = "string"
	TypeStrings = "strings"
	TypeEnum    = "enum"
	TypeModel   = "model"
)

// FieldTypes lists the valid Field.Type values.
var FieldTypes = []string{
	TypeBool, TypeInt, TypeString, TypeStrings, TypeEnum, TypeModel,
}

// Bounds for the manifest's own knobs (docs/work-board/plugins-plan.md,
// "The declaration"): Concurrency 0 means 1 (in order), Timeout 0 means
// 30s; neither may exceed the cap below.
const (
	MaxConcurrency     = 8
	MaxTimeout         = 5 * time.Minute
	DefaultConcurrency = 1
	DefaultTimeout     = 30 * time.Second
)

// Manifest declares one plugin. It is the single source the host, the
// dashboard and the spec test read; ID names the queue plugin.<id>, the
// settings key and specs/plugin-<id>.md.
type Manifest struct {
	ID             string        // [a-z0-9]+(-[a-z0-9]+)*
	Name           string        // shown on /settings
	Summary        string        // one line
	Listens        []string      // routing-key patterns on the events exchange (* and #)
	Settings       []Field       // the plugin's own settings; the switch is not one of them
	DefaultEnabled bool          // the switch's value until Nathan sets it
	Concurrency    int           // deliveries in flight; 0 → 1 (in order), at most 8
	Timeout        time.Duration // per delivery; 0 → 30s, at most 5m
}

// Field is one declarative setting of a plugin.
type Field struct {
	Key     string // [a-z0-9_]+
	Label   string
	Help    string
	Type    string   // bool | int | string | strings | enum | model
	Default any      // nil means no default
	Min     int      // int only; 0 means no lower bound
	Max     int      // int only; 0 means no upper bound
	Options []string // enum only: the allowed values
	Role    string   // model only: the registry role the id must carry
	// Optional lets a model field be empty: the reader has its own fallback.
	Optional bool
}

// Plugin is what every package under internal/plugins/<name>/ implements.
type Plugin interface {
	Manifest() Manifest
	Handle(ctx context.Context, d Delivery, env Env) error
}

// Delivery is one message handed to Handle. Body keeps its family's
// format (queue.Event, raw GitHub JSON, planetask JSON); the SDK gives
// typed decoders instead of forcing everything into queue.Event.
type Delivery struct {
	RoutingKey string
	Body       []byte
	MessageID  string
	Attempt    int // 1 on the first delivery
}

// Env is everything a plugin may do. Nothing here runs a model. The
// interface is declared here; the production implementation lands in
// internal/plugin/host/env.go (plg-4).
type Env interface {
	Values() Values                                   // settings, defaults merged
	Publish(ctx context.Context, e queue.Event) error // onto events
	Enqueue(sp agentjob.Spec) (added bool, err error) // the one queue (Store.Ingest)
	Job(id string) (agentjob.Job, error)
	Wake(id, ref string) error                     // the way the switchboard wakes
	BoardComment(ref, text string) error           // Plane, through the board outbox
	Notify(ctx context.Context, text string) error // Discord DM to the owner
	Redis() *redis.Client
	Log() *slog.Logger
}

var (
	idRe       = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	keyRe      = regexp.MustCompile(`^[a-z0-9_]+$`)
	patternSeg = regexp.MustCompile(`^[a-z0-9_*#-]+$`)
)

// ValidateManifest checks the declaration against every rule in the
// plan ("plg-1"): the id is kebab-case, Name and Summary are set, there
// is at least one well-formed Listens pattern, field keys are unique
// and well-formed, each field's Type is one of the six and its Default
// (when set) matches it, int bounds are ordered, enum Options are
// non-empty, model fields carry a Role, and Concurrency/Timeout are
// within their caps.
func ValidateManifest(m Manifest) error {
	if !idRe.MatchString(m.ID) {
		return fmt.Errorf("plugin %q: id must be kebab-case ([a-z0-9]+(-[a-z0-9]+)*)", m.ID)
	}
	if m.Name == "" {
		return fmt.Errorf("plugin %q: name is empty", m.ID)
	}
	if m.Summary == "" {
		return fmt.Errorf("plugin %q: summary is empty", m.ID)
	}
	if len(m.Listens) == 0 {
		return fmt.Errorf("plugin %q: listens to nothing", m.ID)
	}
	for _, p := range m.Listens {
		if p == "" {
			return fmt.Errorf("plugin %q: empty listen pattern", m.ID)
		}
		for _, seg := range strings.Split(p, ".") {
			if !patternSeg.MatchString(seg) {
				return fmt.Errorf("plugin %q: listen pattern %q has a bad segment %q", m.ID, p, seg)
			}
		}
	}
	if m.Concurrency < 0 || m.Concurrency > MaxConcurrency {
		return fmt.Errorf("plugin %q: concurrency %d out of range 0-%d", m.ID, m.Concurrency, MaxConcurrency)
	}
	if m.Timeout < 0 || m.Timeout > MaxTimeout {
		return fmt.Errorf("plugin %q: timeout %s out of range 0-%s", m.ID, m.Timeout, MaxTimeout)
	}
	return ValidateFields(m.ID, m.Settings)
}

// ValidateFields checks field keys, types, options, roles, bounds and
// defaults without requiring a manifest or a plugin queue.
func ValidateFields(id string, fields []Field) error {
	seen := map[string]bool{}
	for _, f := range fields {
		if !keyRe.MatchString(f.Key) {
			return fmt.Errorf("plugin %q: field key %q must match [a-z0-9_]+", id, f.Key)
		}
		if seen[f.Key] {
			return fmt.Errorf("plugin %q: duplicate field key %q", id, f.Key)
		}
		seen[f.Key] = true
		if !slices.Contains(FieldTypes, f.Type) {
			return fmt.Errorf("plugin %q: field %q has type %q, want one of %s",
				id, f.Key, f.Type, strings.Join(FieldTypes, "|"))
		}
		// Structural rules first, so a missing Options/Role is reported
		// as such rather than as a default mismatch against nothing.
		if f.Type == TypeEnum && len(f.Options) == 0 {
			return fmt.Errorf("plugin %q: enum field %q has no options", id, f.Key)
		}
		if f.Type == TypeModel && f.Role == "" {
			return fmt.Errorf("plugin %q: model field %q has no role", id, f.Key)
		}
		if f.Type == TypeInt {
			// 0 means "no bound" on either side; an explicit pair must be ordered.
			if f.Min != 0 && f.Max != 0 && f.Min > f.Max {
				return fmt.Errorf("plugin %q: field %q min %d > max %d", id, f.Key, f.Min, f.Max)
			}
		}
		if err := validateFieldDefault(id, f); err != nil {
			return err
		}
	}
	return nil
}

// validateFieldDefault checks one field's Default against its Type. A
// nil Default (no default) is allowed. Numbers arriving as float64 (a
// manifest built from JSON) are accepted when they carry no fraction.
func validateFieldDefault(id string, f Field) error {
	if f.Default == nil {
		return nil
	}
	switch f.Type {
	case TypeBool:
		if _, ok := f.Default.(bool); !ok {
			return fmt.Errorf("plugin %q: field %q default %v is not a bool", id, f.Key, f.Default)
		}
	case TypeInt:
		switch v := f.Default.(type) {
		case int:
			// ok
		case float64:
			if v != float64(int64(v)) {
				return fmt.Errorf("plugin %q: field %q default %v is not a whole number", id, f.Key, v)
			}
		default:
			return fmt.Errorf("plugin %q: field %q default %v is not an int", id, f.Key, f.Default)
		}
	case TypeString, TypeModel:
		if _, ok := f.Default.(string); !ok {
			return fmt.Errorf("plugin %q: field %q default %v is not a string", id, f.Key, f.Default)
		}
	case TypeStrings:
		if _, ok := f.Default.([]string); !ok {
			return fmt.Errorf("plugin %q: field %q default %v is not a []string", id, f.Key, f.Default)
		}
	case TypeEnum:
		s, ok := f.Default.(string)
		if !ok {
			return fmt.Errorf("plugin %q: field %q default %v is not a string", id, f.Key, f.Default)
		}
		if !slices.Contains(f.Options, s) {
			return fmt.Errorf("plugin %q: field %q default %q is not one of its options %s", id, f.Key, s, strings.Join(f.Options, ", "))
		}
	}
	return nil
}
