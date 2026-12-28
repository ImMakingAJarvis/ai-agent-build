// Package worktreestore implements the shared mainline store: one bare
// mirror per repository under ReposRoot and one git worktree per worker
// instance under TreesRoot.
//
// Non-destructive contract: the store is never checked out, workers push
// their branches to origin (never to the store), and release deletes just
// that instance's tree — its branch keeps its commits in the store's refs.
//
// The mirror is a bare repository with the standard remote-tracking refspec
// (+refs/heads/*:refs/remotes/origin/*), NOT `git clone --mirror`: a mirror's
// fetch refspec is +refs/*:refs/*, and `git fetch --prune` on it deletes
// local-only branches (worker branches in refs/heads/*) even while they are
// checked out in a worktree — empirically verified, data loss. With the
// remote-tracking refspec, prune only touches refs/remotes/origin/* and
// `origin/main` resolves natively as a worktree base.
package worktreestore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/lock"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/workspace"
)

// Default roots (see docs/shared-mainline-workers.md).
const (
	DefaultReposRoot = "/var/lib/jarvis/repos"
	DefaultTreesRoot = "/var/lib/jarvis/trees"
	// DefaultBase is the ref a fresh instance tree is cut from.
	DefaultBase = "origin/main"
	// DefaultBranchPrefix namespaces worker branches in the store.
	DefaultBranchPrefix = "jarvis/"
	// ConfigName under ReposRoot maps slug -> origin URL, one per line:
	//
	//	slug https://example.com/repo.git   (# comments and blanks skipped)
	ConfigName = "config"
	// HooksPath is the core.hooksPath Ensure pins on every mirror, so the
	// repo's scripts/git-hooks/pre-commit runs in each worktree. The
	// relative path resolves inside each worktree; a branch without the
	// directory simply has no hook.
	HooksPath = "scripts/git-hooks"

	fetchRefspec = "+refs/heads/*:refs/remotes/origin/*"
	lockPoll     = 100 * time.Millisecond
)

// ErrHooksPathConflict means the mirror's core.hooksPath is already set to
// something other than HooksPath. Ensure stops instead of overwriting: the
// caller records the conflict on the Plane item (plan plg-17 — the card
// stops, it is never forced).
var ErrHooksPathConflict = errors.New("worktreestore: core.hooksPath conflict")

// ErrNotWorktree means the instance directory exists under TreesRoot but is
// not a registered worktree of the mirror — a leftover (a stray directory, a
// clone dropped there by another flow, a pruned registration whose directory
// was recreated). Release cannot `git worktree remove` it and does not
// delete it automatically: it may hold unreviewed content. The caller sees
// the sentinel (jarvis-worktree exits 3) and leaves it for a human.
var ErrNotWorktree = errors.New("worktreestore: not a registered git worktree")

// Store is a worktree store rooted at ReposRoot (mirrors) and TreesRoot
// (instance worktrees). Zero values are not usable; set both roots.
type Store struct {
	ReposRoot string
	TreesRoot string
	// Publisher optionally overrides PR creation for Finish. Nil uses GHPRPublisher.
	Publisher PRPublisher
}

func (s *Store) MirrorPath(slug string) string {
	return filepath.Join(s.ReposRoot, slug+".git")
}

func (s *Store) TreesDir(slug string) string {
	return filepath.Join(s.TreesRoot, slug)
}

// Ensure makes the store for slug current: creates the bare mirror on first
// use (origin URL from the argument or the config file), pins
// core.hooksPath to HooksPath, then fetches with prune afterwards.
// Serialized per slug with a flock so concurrent refreshers and workers
// never fetch the same store at once. Only refs/remotes/origin/* are ever
// rewritten; worker branches and tags are untouched. A mirror whose
// core.hooksPath is already set to something else fails with
// errors.Is(err, ErrHooksPathConflict) and nothing is overwritten.
func (s *Store) Ensure(ctx context.Context, slug, origin string) error {
	if err := checkName(slug, "slug"); err != nil {
		return err
	}
	if err := os.MkdirAll(s.ReposRoot, 0o755); err != nil {
		return fmt.Errorf("worktreestore: mkdir %s: %w", s.ReposRoot, err)
	}
	unlock, err := s.waitLock(ctx, slug)
	if err != nil {
		return err
	}
	defer unlock()

	mirror := s.MirrorPath(slug)
	if _, err := os.Stat(filepath.Join(mirror, "HEAD")); err != nil {
		// Missing (or corrupt) mirror: (re)create it. A mirror without HEAD
		// holds no refs, so removing it loses nothing.
		if origin == "" {
			origin, err = s.configOrigin(slug)
			if err != nil {
				return err
			}
		}
		if err := initMirror(ctx, mirror, origin); err != nil {
			return err
		}
		return ensureHooksPath(ctx, mirror)
	}
	// Pin the hook path (idempotent; a conflicting value stops Ensure
	// before anything is rewritten), then keep the refspec pinned and fetch.
	if err := ensureHooksPath(ctx, mirror); err != nil {
		return err
	}
	// Existing mirror: keep the refspec pinned (idempotent), then fetch.
	if _, err := gitRun(ctx, mirror, "config", "remote.origin.fetch", fetchRefspec); err != nil {
		return err
	}
	if _, err := gitRun(ctx, mirror, "remote", "get-url", "origin"); err != nil {
		cfgOrigin, cfgErr := s.configOrigin(slug)
		if cfgErr != nil {
			return fmt.Errorf("worktreestore: store %s has no origin remote and config has no URL: %w", slug, cfgErr)
		}
		if _, err := gitRun(ctx, mirror, "remote", "add", "origin", cfgOrigin); err != nil {
			return err
		}
	}
	if _, err := gitRun(ctx, mirror, "fetch", "--prune", "origin"); err != nil {
		return fmt.Errorf("worktreestore: fetch %s: %w", slug, err)
	}
	return nil
}

// Get returns the worktree path for instanceID of slug, creating it if
// needed. The tree is cut from base (default origin/main) onto branch
// (default jarvis/<instanceID>). Calling Get twice for the same instance is
// idempotent; calling it after a Release re-attaches the existing branch, so
// the instance's commits survive. A branch checked out by another instance
// fails with errors.Is(err, workspace.ErrBranchInUse).
func (s *Store) Get(ctx context.Context, slug, instanceID, base, branch string) (string, error) {
	if err := checkName(slug, "slug"); err != nil {
		return "", err
	}
	if err := checkName(instanceID, "instance-id"); err != nil {
		return "", err
	}
	mirror := s.MirrorPath(slug)
	if _, err := os.Stat(filepath.Join(mirror, "HEAD")); err != nil {
		return "", fmt.Errorf("worktreestore: store %q is missing: run `jarvis-worktree ensure %s` first", slug, slug)
	}
	// Refresh remote-tracking refs before cutting or re-attaching a tree. The
	// refspec never prunes local worker branches, so this cannot discard work.
	if err := s.Ensure(ctx, slug, ""); err != nil {
		return "", err
	}
	if branch == "" {
		branch = DefaultBranchPrefix + instanceID
	}
	if strings.HasPrefix(branch, "-") || strings.Contains(branch, "..") {
		return "", fmt.Errorf("worktreestore: branch %q is not allowed", branch)
	}
	baseExplicit := base != ""
	if base == "" {
		base = DefaultBase
	}
	// A branch that already exists on origin is the previous worker's work:
	// start from its remote ref instead of silently cutting a new mainline
	// branch. An explicit non-default base remains authoritative.
	if !baseExplicit || base == DefaultBase {
		if _, err := gitRun(ctx, mirror, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch); err == nil {
			base = "origin/" + branch
		}
	}
	mgr := &workspace.Manager{Repo: mirror, Root: s.TreesDir(slug)}
	path := mgr.Path(instanceID)

	// Branch ownership: refuse when another tree already holds the branch.
	branches, err := s.worktreeBranches(ctx, mirror)
	if err != nil {
		return "", err
	}
	owner, held := branchOwner(branches, branch)
	if held && owner != path {
		return "", fmt.Errorf("worktreestore: branch %q is checked out at %s: %w", branch, owner, workspace.ErrBranchInUse)
	}
	if held && owner == path {
		// This instance already has the tree: idempotent unless the
		// directory vanished, in which case prune the dangling registration
		// and re-attach below.
		if _, err := os.Lstat(path); err == nil {
			return path, nil
		}
		if _, err := gitRun(ctx, mirror, "worktree", "prune"); err != nil {
			return "", err
		}
	}

	// Branch ref exists without a healthy tree (re-get after release):
	// reuse it so its commits are preserved; workspace.Create would fail
	// on `-b`.
	if _, err := gitRun(ctx, mirror, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		// A released local branch may fast-forward to its remote counterpart.
		// The ancestor check is essential: local-only or diverged commits are
		// re-attached, never reset or overwritten.
		if _, err := gitRun(ctx, mirror, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch); err == nil {
			if _, err := gitRun(ctx, mirror, "merge-base", "--is-ancestor", "refs/heads/"+branch, "refs/remotes/origin/"+branch); err == nil {
				if _, err := gitRun(ctx, mirror, "branch", "-f", branch, "refs/remotes/origin/"+branch); err != nil {
					return "", err
				}
			}
		}
		if _, err := gitRun(ctx, mirror, "worktree", "prune"); err != nil {
			return "", err
		}
		if err := os.MkdirAll(s.TreesDir(slug), 0o755); err != nil {
			return "", err
		}
		// A stale, unregistered directory at the path would block `add`.
		if _, err := os.Lstat(path); err == nil {
			if err := os.RemoveAll(path); err != nil {
				return "", err
			}
		}
		if _, err := gitRun(ctx, mirror, "worktree", "add", path, branch); err != nil {
			return "", fmt.Errorf("worktreestore: re-attach %s/%s: %w", slug, instanceID, err)
		}
		return path, nil
	}

	return mgr.Create(ctx, instanceID, branch, base)
}

// Release removes the instance's tree and prunes the store. It is lenient:
// releasing an instance that is not checked out and has no directory is a
// no-op. A dirty tree fails (git refuses) unless ReleaseForce is used. The
// branch is never deleted — its commits stay in the store.
func (s *Store) Release(ctx context.Context, slug, instanceID string) error {
	if err := checkName(slug, "slug"); err != nil {
		return err
	}
	if err := checkName(instanceID, "instance-id"); err != nil {
		return err
	}
	mirror := s.MirrorPath(slug)
	if _, err := os.Stat(mirror); err != nil {
		return nil // store gone: nothing to release
	}
	mgr := &workspace.Manager{Repo: mirror, Root: s.TreesDir(slug)}
	path := mgr.Path(instanceID)
	branches, err := s.worktreeBranches(ctx, mirror)
	if err != nil {
		return err
	}
	registered := false
	for p := range branches {
		if p == path {
			registered = true
			break
		}
	}
	_, statErr := os.Lstat(path)
	switch {
	case statErr != nil && !registered:
		return nil // already gone
	case statErr != nil && registered:
		_, err := gitRun(ctx, mirror, "worktree", "prune")
		return err // dangling registration
	case !registered:
		// Directory exists but git does not know it as a worktree:
		// `git worktree remove` would fail with exit 128 ("is not a
		// working tree"). Do not delete blindly — it may hold
		// unreviewed content — surface the sentinel instead.
		return fmt.Errorf("release %s/%s: %w", slug, instanceID, ErrNotWorktree)
	}
	if err := mgr.Remove(ctx, instanceID); err != nil {
		return fmt.Errorf("worktreestore: release %s/%s: %w", slug, instanceID, err)
	}
	_, _ = gitRun(ctx, mirror, "worktree", "prune")
	return nil
}

// ReleaseForce removes the instance's tree directory regardless of dirt and
// prunes the store. The branch (and any pushed commits) survive.
func (s *Store) ReleaseForce(ctx context.Context, slug, instanceID string) error {
	if err := checkName(slug, "slug"); err != nil {
		return err
	}
	if err := checkName(instanceID, "instance-id"); err != nil {
		return err
	}
	mirror := s.MirrorPath(slug)
	mgr := &workspace.Manager{Repo: mirror, Root: s.TreesDir(slug)}
	if err := os.RemoveAll(mgr.Path(instanceID)); err != nil {
		return err
	}
	if _, err := os.Stat(mirror); err != nil {
		return nil
	}
	_, err := gitRun(ctx, mirror, "worktree", "prune")
	return err
}

// DeleteBranch removes refs/heads/<branch> from the store. It is the
// cleanup half of a finished instance: after Release the tree is gone and
// the branch has usually been pushed to origin, so the store copy only
// gets in the way of the next run. The branch must not be checked out in
// a worktree (release it first — git refuses); a missing branch is a
// no-op, so cleanup paths can call it unconditionally.
func (s *Store) DeleteBranch(ctx context.Context, slug, branch string) error {
	if err := checkName(slug, "slug"); err != nil {
		return err
	}
	if branch == "" || strings.HasPrefix(branch, "-") || strings.Contains(branch, "..") {
		return fmt.Errorf("worktreestore: branch %q is not allowed", branch)
	}
	mirror := s.MirrorPath(slug)
	if _, err := os.Stat(mirror); err != nil {
		return nil // store gone: nothing to delete
	}
	if _, err := gitRun(ctx, mirror, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return nil // no such branch
	}
	_, err := gitRun(ctx, mirror, "branch", "-D", branch)
	return err
}

// Prune is the disk safety net for instances that were never released. It
// removes trees whose last activity (newest mtime over the tree directory and
// its git administration directory) is older than older, plus stale
// registrations and unregistered leftovers; fresh trees are never touched.
// Removal is forced: uncommitted work in an old tree is lost by design. It
// returns the removed paths.
func (s *Store) Prune(ctx context.Context, slug string, older time.Duration) ([]string, error) {
	if err := checkName(slug, "slug"); err != nil {
		return nil, err
	}
	if older <= 0 {
		return nil, errors.New("worktreestore: prune: older-than must be positive")
	}
	mirror := s.MirrorPath(slug)
	if _, err := os.Stat(mirror); err != nil {
		return nil, nil // no store, nothing to prune
	}
	if _, err := gitRun(ctx, mirror, "worktree", "prune"); err != nil {
		return nil, err
	}
	branches, err := s.worktreeBranches(ctx, mirror)
	if err != nil {
		return nil, err
	}
	root := s.TreesDir(slug)
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	gitDirs, err := s.worktreeGitDirs(ctx, mirror)
	if err != nil {
		return nil, err
	}
	cutoff := time.Now().Add(-older)
	var removed []string
	for _, e := range entries {
		path := filepath.Join(root, e.Name())
		// Activity = newest mtime in the tree, or in the worktree's git
		// administration dir when the tree is registered (git writes index
		// and HEAD there on every operation).
		paths := []string{path}
		if _, registered := branches[path]; registered {
			if gitdir, ok := gitDirs[path]; ok {
				paths = append(paths, gitdir)
			}
		}
		last, err := lastActivity(paths...)
		if err != nil {
			continue // unreadable: leave it alone
		}
		if last.After(cutoff) {
			continue
		}
		if _, registered := branches[path]; registered {
			if _, err := gitRun(ctx, mirror, "worktree", "remove", "--force", path); err != nil {
				return removed, fmt.Errorf("worktreestore: prune %s: %w", path, err)
			}
		} else if err := os.RemoveAll(path); err != nil {
			return removed, err
		}
		removed = append(removed, path)
	}
	if _, err := gitRun(ctx, mirror, "worktree", "prune"); err != nil {
		return removed, err
	}
	return removed, nil
}

// waitLock takes the per-slug flock, waiting (and honoring ctx) while another
// process holds it. flock is released by the kernel if the holder dies, so a
// wait can only end on success or ctx cancellation.
func (s *Store) waitLock(ctx context.Context, slug string) (func(), error) {
	lockPath := filepath.Join(s.ReposRoot, slug+".lock")
	for {
		lk, err := lock.Acquire(lockPath)
		if err == nil {
			return func() { _ = lk.Release() }, nil
		}
		if !errors.Is(err, lock.ErrHeld) {
			return nil, fmt.Errorf("worktreestore: lock %s: %w", lockPath, err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("worktreestore: waiting for lock %s: %w", lockPath, ctx.Err())
		case <-time.After(lockPoll):
		}
	}
}

// configOrigin reads the slug -> URL mapping from ReposRoot/config.
func (s *Store) configOrigin(slug string) (string, error) {
	data, err := os.ReadFile(filepath.Join(s.ReposRoot, ConfigName))
	if err != nil {
		return "", fmt.Errorf("worktreestore: no --origin and cannot read %s: %w",
			filepath.Join(s.ReposRoot, ConfigName), err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == slug {
			return fields[1], nil
		}
	}
	return "", fmt.Errorf("worktreestore: no origin URL for %q in %s (pass --origin or add a %q line)",
		slug, filepath.Join(s.ReposRoot, ConfigName), slug)
}

func initMirror(ctx context.Context, mirror, origin string) error {
	if err := os.MkdirAll(filepath.Dir(mirror), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(mirror); err == nil {
		// Corrupt or half-created: no HEAD means no refs, nothing to lose.
		if err := os.RemoveAll(mirror); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if _, err := gitRun(ctx, "", "init", "--bare", "-q", mirror); err != nil {
		return err
	}
	if _, err := gitRun(ctx, mirror, "remote", "add", "origin", origin); err != nil {
		return err
	}
	if _, err := gitRun(ctx, mirror, "config", "remote.origin.fetch", fetchRefspec); err != nil {
		return err
	}
	if _, err := gitRun(ctx, mirror, "fetch", "--prune", "origin"); err != nil {
		return fmt.Errorf("worktreestore: initial fetch %s: %w", origin, err)
	}
	return nil
}

// ensureHooksPath pins core.hooksPath to HooksPath on the mirror,
// idempotently. A conflicting existing value stops with
// ErrHooksPathConflict — the caller records it on the Plane item instead of
// the store forcing its own way (plan plg-17).
func ensureHooksPath(ctx context.Context, mirror string) error {
	current, err := hooksPathCurrent(ctx, mirror)
	if err != nil {
		return err
	}
	switch current {
	case HooksPath:
		return nil // already pinned: no-op
	case "":
		_, err := gitRun(ctx, mirror, "config", "core.hooksPath", HooksPath)
		return err
	default:
		return fmt.Errorf("%w: %s has core.hooksPath = %q (want %q); "+
			"record the conflict on the Plane item — do not overwrite",
			ErrHooksPathConflict, mirror, current, HooksPath)
	}
}

// hooksPathCurrent reads core.hooksPath from the mirror; "" when unset.
// (`git config --get` exits 1 for an unset key — not an error here.)
func hooksPathCurrent(ctx context.Context, mirror string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "config", "--get", "core.hooksPath")
	cmd.Dir = mirror
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return "", nil // unset
		}
		return "", fmt.Errorf("git config --get core.hooksPath: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// worktreeBranches maps worktree path -> branch name (porcelain parse).
func (s *Store) worktreeBranches(ctx context.Context, mirror string) (map[string]string, error) {
	out, err := gitRun(ctx, mirror, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("worktreestore: worktree list %s: %w", mirror, err)
	}
	branches := map[string]string{}
	var cur string
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			cur = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "branch refs/heads/"):
			if cur != "" {
				branches[cur] = strings.TrimPrefix(line, "branch refs/heads/")
			}
		}
	}
	return branches, nil
}

// worktreeGitDirs maps worktree path -> its git administration directory.
func (s *Store) worktreeGitDirs(ctx context.Context, mirror string) (map[string]string, error) {
	out, err := gitRun(ctx, mirror, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	dirs := map[string]string{}
	var cur string
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			cur = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "gitdir "):
			if cur != "" {
				dirs[cur] = strings.TrimPrefix(line, "gitdir ")
			}
		}
	}
	return dirs, nil
}

func branchOwner(branches map[string]string, branch string) (string, bool) {
	for p, b := range branches {
		if b == branch {
			return p, true
		}
	}
	return "", false
}

// lastActivity is the newest mtime over the given paths (recursively).
func lastActivity(paths ...string) (time.Time, error) {
	var last time.Time
	var firstErr error
	for _, root := range paths {
		err := filepath.Walk(root, func(_ string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if m := info.ModTime(); m.After(last) {
				last = m
			}
			return nil
		})
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return last, firstErr
}

// checkName rejects names that would escape their directory: empty, or
// containing a slash or dot-dot (same rules as runtime/workspace).
func checkName(name, what string) error {
	if name == "" {
		return fmt.Errorf("worktreestore: %s must not be empty", what)
	}
	if strings.Contains(name, "/") || name == "." || name == ".." || strings.Contains(name, "..") {
		return fmt.Errorf("worktreestore: %s %q is not allowed (no slashes or dot-dot)", what, name)
	}
	return nil
}

func gitRun(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.WaitDelay = 10 * time.Second
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return string(out), nil
}
