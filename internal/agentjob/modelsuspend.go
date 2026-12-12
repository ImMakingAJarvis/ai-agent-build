// modelsuspend.go — the suspended-model marker (card M6.2b). Whether a
// model is suspended is a fact on disk, so a loopd restart in the middle of
// a brain swap does not forget it: the marker lives next to the jobs under
// <Dir>/suspended-models/<model>, one file per suspended model, and is
// written atomically (temp file + rename) the way every other marker in
// this package is.
package agentjob

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// validModelID is true when model can be used as a single file name under
// the suspended-models directory: non-empty, and every rune an ASCII
// letter, digit, '.', '-', '_' or ':'. Path traversal is the enemy here —
// '/', '..', and whitespace are all rejected.
func validModelID(model string) bool {
	if model == "" || model == "." || model == ".." {
		return false
	}
	for _, r := range model {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.' || r == '-' || r == '_' || r == ':':
		default:
			return false
		}
	}
	return true
}

// suspendedModelPath is the marker file for model:
// <Dir>/suspended-models/<model>.
func (s *Store) suspendedModelPath(model string) string {
	return filepath.Join(s.Dir(), "suspended-models", model)
}

// SetModelSuspended marks model suspended (on=true) or clears the marker
// (on=false). On, it creates the marker directory if needed and writes the
// marker atomically — the content is the RFC3339 UTC time it was set. Off,
// it removes the marker; removing a missing marker is not an error, so
// SetModelSuspended(model, false) is idempotent. A bad model id is an
// error (on) or a no-op false (see ModelSuspended).
func (s *Store) SetModelSuspended(model string, on bool) error {
	if !validModelID(model) {
		return fmt.Errorf("agentjob: bad model id %q", model)
	}
	p := s.suspendedModelPath(model)
	if !on {
		err := os.Remove(p)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, model+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // no-op once the rename has taken the name
	if _, err := tmp.WriteString(time.Now().UTC().Format(time.RFC3339)); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, p)
}

// ModelSuspended reports whether model carries its marker. A bad model id
// is never suspended: it returns false.
func (s *Store) ModelSuspended(model string) bool {
	if !validModelID(model) {
		return false
	}
	_, err := os.Stat(s.suspendedModelPath(model))
	return err == nil
}

// SuspendedModels returns the sorted names of every suspended model. It is
// never nil: an empty or missing suspended-models directory yields an empty
// (but non-nil) slice.
func (s *Store) SuspendedModels() []string {
	out := []string{}
	ents, err := os.ReadDir(filepath.Join(s.Dir(), "suspended-models"))
	if err != nil {
		return out
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}
