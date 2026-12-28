package reviewlocal

import (
	"fmt"
	"path/filepath"
	"strings"
)

const (
	offlineReadLimit      = 64 << 10
	offlinePatchLimit     = 200 << 10
	offlineWriteLimit     = 256 << 10
	offlineSearchFileSize = 1 << 20
	offlineSearchMatches  = 100
	offlineListEntries    = 200
	offlineMaxFiles       = 20
)

// Offline is one reviewer round's bundle. Inbox contains the immutable
// tree/, change.patch and request.json; Outbox contains only the reviewer's
// proposed files and verdict. Writes go to the outbox copy only, never into
// tree/.
type Offline struct {
	Inbox   string
	Outbox  string
	Changed []string
}

// cleanOfflinePath applies the lexical path rule shared by tree and outFile.
// The cleaned path must remain relative and must not be ".." or start with a
// parent-directory component.
func cleanOfflinePath(path string) (string, bool) {
	if filepath.IsAbs(path) {
		return "", false
	}
	clean := filepath.Clean(path)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
		return "", false
	}
	return clean, true
}

// tree joins path under the inbox's tree directory. Absolute paths and
// paths that clean outside that directory are refused.
func (o Offline) tree(path string) (string, error) {
	clean, ok := cleanOfflinePath(path)
	if !ok {
		return "", fmt.Errorf("reviewlocal: path outside the tree: %q", path)
	}
	return filepath.Join(o.Inbox, "tree", clean), nil
}

// allowedChanged is the bundle's reviewround.Allowed rule. Keep the check
// local so this offline package remains buildable before reviewround's
// outbox-checks dependency lands.
func allowedChanged(path string, changed []string) bool {
	clean := filepath.Clean(path)
	for _, candidate := range changed {
		if filepath.Clean(candidate) == clean {
			return true
		}
	}
	return false
}

// outFile joins path under the outbox's files directory and permits only a
// file listed in Changed. It never returns a path in the inbox tree.
func (o Offline) outFile(path string) (string, error) {
	clean, ok := cleanOfflinePath(path)
	if !ok {
		return "", fmt.Errorf("reviewlocal: path outside the outbox files: %q", path)
	}
	if !allowedChanged(clean, o.Changed) {
		return "", fmt.Errorf("reviewlocal: path is not one of the PR's changed files: %q", path)
	}
	return filepath.Join(o.Outbox, "files", clean), nil
}
