package reviewlocal

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewround"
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
// paths that clean outside that directory are refused, and so are symlinks
// that lead out of it: the tree is a PR's content, so its links are untrusted.
func (o Offline) tree(path string) (string, error) {
	clean, ok := cleanOfflinePath(path)
	if !ok {
		return "", fmt.Errorf("reviewlocal: path outside the tree: %q", path)
	}
	root := filepath.Join(o.Inbox, "tree")
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	full := filepath.Join(root, clean)
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(realRoot, real); err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("reviewlocal: path outside the tree: %q", path)
	}
	return full, nil
}

// outFile joins path under the outbox's files directory and permits only a
// file listed in Changed or its _test.go sibling, the same rule the outbox
// reader applies. It never returns a path in the inbox tree.
func (o Offline) outFile(path string) (string, error) {
	clean, ok := cleanOfflinePath(path)
	if !ok {
		return "", fmt.Errorf("reviewlocal: path outside the outbox files: %q", path)
	}
	if !reviewround.Allowed(filepath.ToSlash(clean), o.Changed) {
		return "", fmt.Errorf("reviewlocal: path is not one of the PR's changed files: %q", path)
	}
	return filepath.Join(o.Outbox, "files", clean), nil
}
