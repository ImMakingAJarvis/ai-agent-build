// Mapper is the one call that serves the repo map (ELR-1, M8.6, card
// m8-6c): Map walks the workspace once per commit and serves later
// calls at the same commit from a JSON cache keyed by root plus the git
// HEAD commit. A new commit re-walks once; a non-git root is mapped but
// never cached.
package repomap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// gitTimeout bounds one git invocation when Mapper.Git is nil.
const gitTimeout = 10 * time.Second

// Mapper renders the repo map of a workspace, caching the inventory as
// JSON per commit. CacheDir empty disables the cache; DefaultBudget,
// when positive, is the budget a zero-budget Map takes; Git, when nil,
// execs the git binary, context-aware and bounded to gitTimeout.
type Mapper struct {
	CacheDir      string
	DefaultBudget int
	Git           func(ctx context.Context, dir string, args ...string) (string, error)
}

// Map renders the repo map of root: kept to paths (empty keeps every
// file) and cut to budget tokens. A budget of 0 takes the mapper's
// DefaultBudget when positive, else the package DefaultBudget. The
// inventory is cached as JSON under CacheDir keyed by root plus the
// HEAD commit: a hit skips the walk, a new commit re-walks once, and a
// git failure (a non-git root) is mapped but never cached. A failed
// cache write is ignored — the map still goes out.
func (m *Mapper) Map(ctx context.Context, root string, paths []string, budget int) (string, error) {
	if budget == 0 {
		budget = DefaultBudget
		if m.DefaultBudget > 0 {
			budget = m.DefaultBudget
		}
	}
	commit, gerr := m.git(ctx, root, "rev-parse", "HEAD")
	if gerr != nil {
		commit = ""
	}
	var files []File
	if m.CacheDir != "" && commit != "" {
		if data, err := os.ReadFile(cachePath(m.CacheDir, root, commit)); err == nil {
			var cached []File
			if json.Unmarshal(data, &cached) == nil {
				files = cached
			}
		}
	}
	if files == nil {
		inv, err := Inventory(root)
		if err != nil {
			return "", err
		}
		files = inv
		if m.CacheDir != "" && commit != "" {
			if data, err := json.Marshal(files); err == nil {
				_ = writeCacheFile(cachePath(m.CacheDir, root, commit), data)
			}
		}
	}
	return Render(files, paths, budget), nil
}

// git runs the configured Git, or execs the git binary in dir bounded
// to gitTimeout.
func (m *Mapper) git(ctx context.Context, dir string, args ...string) (string, error) {
	if m.Git != nil {
		return m.Git(ctx, dir, args...)
	}
	cctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// cachePath is the cache file under dir for root at commit: the sha256
// hex of root + "\x00" + commit.
func cachePath(dir, root, commit string) string {
	h := sha256.Sum256([]byte(root + "\x00" + commit))
	return filepath.Join(dir, hex.EncodeToString(h[:])+".json")
}

// writeCacheFile writes data to p as JSON through a temp file and
// rename, making p's directory as needed.
func writeCacheFile(p string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".repomap-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, p); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}
