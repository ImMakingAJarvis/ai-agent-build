package plugin

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// PluginConfig is the stored on/off switch and values for one plugin.
// It aliases the settings store so plugin declarations and settings use
// the same configuration type.
type PluginConfig = settings.PluginConfig

// Values is one plugin's stored settings, as decoded from
// settings.json: numbers arrive as float64 and lists as []any. The
// getters below accept both the JSON shapes and the Go shapes a
// manifest's Default carries.
type Values map[string]any

// Bool returns the bool stored for key. An unknown key yields false and
// no error (the plan: getters return the zero value for unknown keys);
// a key holding another type is an error.
func (v Values) Bool(key string) (bool, error) {
	raw, ok := v[key]
	if !ok || raw == nil {
		return false, nil
	}
	b, ok := raw.(bool)
	if !ok {
		return false, fmt.Errorf("setting %q is %T, not a bool", key, raw)
	}
	return b, nil
}

// Int returns the int stored for key, accepting a Go int or a
// whole float64 (JSON numbers decode as float64). An unknown key
// yields 0 and no error; a missing or fractional number is an error.
func (v Values) Int(key string) (int, error) {
	raw, ok := v[key]
	if !ok || raw == nil {
		return 0, nil
	}
	switch n := raw.(type) {
	case int:
		return n, nil
	case int64:
		return int(n), nil
	case float64:
		if n != float64(int64(n)) {
			return 0, fmt.Errorf("setting %q is %v, not a whole number", key, n)
		}
		return int(n), nil
	default:
		return 0, fmt.Errorf("setting %q is %T, not an int", key, raw)
	}
}

// String returns the string stored for key. An unknown key yields ""
// and no error; another type is an error.
func (v Values) String(key string) (string, error) {
	raw, ok := v[key]
	if !ok || raw == nil {
		return "", nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("setting %q is %T, not a string", key, raw)
	}
	return s, nil
}

// Strings returns the []string stored for key, accepting the []any a
// JSON array decodes to. An unknown key yields nil and no error; a
// list with a non-string element, or another type, is an error.
func (v Values) Strings(key string) ([]string, error) {
	raw, ok := v[key]
	if !ok || raw == nil {
		return nil, nil
	}
	switch list := raw.(type) {
	case []string:
		return list, nil
	case []any:
		out := make([]string, 0, len(list))
		for i, el := range list {
			s, ok := el.(string)
			if !ok {
				return nil, fmt.Errorf("setting %q element %d is %T, not a string", key, i, el)
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("setting %q is %T, not a list of strings", key, raw)
	}
}

// Resolve overlays the stored values on the manifest's field defaults
// and returns the merged Values. Only declared fields are copied: a
// stored key no manifest declares is noise (ValidateValues rejects it)
// and must not leak into what the plugin reads. A nil Default leaves
// the key absent unless storage carries it.
func Resolve(m Manifest, stored map[string]any) Values {
	out := Values{}
	declared := map[string]bool{}
	for _, f := range m.Settings {
		declared[f.Key] = true
		if f.Default != nil {
			out[f.Key] = f.Default
		}
	}
	for k, v := range stored {
		if declared[k] {
			out[k] = v
		}
	}
	return out
}

// ValidateValues checks one plugin's stored values against its declared
// fields: every key must be declared, every value must carry its
// field's type (JSON shapes included), ints must sit inside Min/Max
// (0 = no bound), enums inside Options, and model fields must name an
// enabled registry id that carries the field's Role — checked by the
// exported settings.CheckRole, the one definition (plg-1; the plan
// forbids copying its body).
func ValidateValues(fields []Field, values map[string]any, reg *registry.File) error {
	declared := map[string]Field{}
	for _, f := range fields {
		declared[f.Key] = f
	}
	for k, raw := range values {
		f, ok := declared[k]
		if !ok {
			return fmt.Errorf("unknown setting key %q", k)
		}
		if err := validateValue(f, raw, reg); err != nil {
			return err
		}
	}
	return nil
}

// validateValue checks one stored value against its field.
func validateValue(f Field, raw any, reg *registry.File) error {
	if raw == nil {
		return fmt.Errorf("setting %q is null", f.Key)
	}
	switch f.Type {
	case TypeBool:
		if _, ok := raw.(bool); !ok {
			return fmt.Errorf("setting %q is %T, not a bool", f.Key, raw)
		}
	case TypeInt:
		n, err := Values{f.Key: raw}.Int(f.Key)
		if err != nil {
			return err
		}
		if f.Min != 0 && n < f.Min {
			return fmt.Errorf("setting %q is %d, below the minimum %d", f.Key, n, f.Min)
		}
		if f.Max != 0 && n > f.Max {
			return fmt.Errorf("setting %q is %d, above the maximum %d", f.Key, n, f.Max)
		}
	case TypeString:
		if _, ok := raw.(string); !ok {
			return fmt.Errorf("setting %q is %T, not a string", f.Key, raw)
		}
	case TypeStrings:
		if _, err := (Values{f.Key: raw}).Strings(f.Key); err != nil {
			return err
		}
	case TypeEnum:
		s, ok := raw.(string)
		if !ok {
			return fmt.Errorf("setting %q is %T, not a string", f.Key, raw)
		}
		if !slices.Contains(f.Options, s) {
			return fmt.Errorf("setting %q is %q, not one of its options %s",
				f.Key, s, strings.Join(f.Options, ", "))
		}
	case TypeModel:
		s, ok := raw.(string)
		if !ok {
			return fmt.Errorf("setting %q is %T, not a string", f.Key, raw)
		}
		if s == "" && f.Optional {
			return nil
		}
		if err := settings.CheckRole(reg, f.Key, s, f.Role); err != nil {
			return err
		}
	default:
		return fmt.Errorf("setting %q has unknown field type %q", f.Key, f.Type)
	}
	return nil
}

// Enabled returns the plugin's switch: the stored value when Nathan has
// set it, otherwise the manifest's DefaultEnabled.
func Enabled(m Manifest, stored *bool) bool {
	if stored != nil {
		return *stored
	}
	return m.DefaultEnabled
}
