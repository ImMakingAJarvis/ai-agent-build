package worktreestore

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/lock"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/workspace"
)

// lockAcquireForTest holds the slug's flock like another process would.
func lockAcquireForTest(reposRoot, slug string) (func(), error) {
	lk, err := lock.Acquire(filepath.Join(reposRoot, slug+".lock"))
	if err != nil {
		return nil, err
	}
	return func() { _ = lk.Release() }, nil
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return string(out)
}

// gitStatus runs git and returns its exit error without failing the test.
func gitStatus(dir string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
	)
	return cmd.Run()
}

// newOrigin creates an origin repo with one commit on main and returns its path.
func newOrigin(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	repo := filepath.Join(dir, "origin.git")
	git(t, dir, "init", "-q", "-b", "main", repo)
	git(t, repo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "c1")
	return repo
}

func commit(t *testing.T, repo, msg string) string {
	t.Helper()
	git(t, repo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", msg)
	return strings.TrimSpace(git(t, repo, "rev-parse", "HEAD"))
}

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s := &Store{ReposRoot: filepath.Join(dir, "repos"), TreesRoot: filepath.Join(dir, "trees")}
	return s, dir
}

func TestEnsureCreatesBareStore(t *testing.T) {
	origin := newOrigin(t)
	s, _ := newStore(t)
	ctx := context.Background()

	if err := s.Ensure(ctx, "demo", origin); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	mirror := s.MirrorPath("demo")
	if out := strings.TrimSpace(git(t, mirror, "rev-parse", "--is-bare-repository")); out != "true" {
		t.Fatalf("mirror not bare: %q", out)
	}
	// Remote-tracking refs exist so origin/main resolves as a base.
	want := strings.TrimSpace(git(t, origin, "rev-parse", "main"))
	got := strings.TrimSpace(git(t, mirror, "rev-parse", "refs/remotes/origin/main"))
	if got != want {
		t.Fatalf("origin/main = %s, want %s", got, want)
	}
	// The store is never checked out: no worktree files at the root.
	if _, err := os.Stat(filepath.Join(mirror, "main")); !os.IsNotExist(err) {
		t.Fatalf("mirror should not be checked out")
	}
}

func TestEnsureFetchesAndKeepsWorkerBranches(t *testing.T) {
	origin := newOrigin(t)
	s, _ := newStore(t)
	ctx := context.Background()
	if err := s.Ensure(ctx, "demo", origin); err != nil {
		t.Fatal(err)
	}

	// A worker branch with an unpushed commit must survive later fetches.
	if _, err := s.Get(ctx, "demo", "inst1", "", ""); err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(s.TreesDir("demo"), "inst1")
	commit(t, tree, "worker work unpushed")

	commit(t, origin, "c2 upstream")
	if err := s.Ensure(ctx, "demo", ""); err != nil {
		t.Fatal(err)
	}
	mirror := s.MirrorPath("demo")
	upstream := strings.TrimSpace(git(t, origin, "rev-parse", "main"))
	if got := strings.TrimSpace(git(t, mirror, "rev-parse", "refs/remotes/origin/main")); got != upstream {
		t.Fatalf("fetch did not advance origin/main: %s != %s", got, upstream)
	}
	workerHead := strings.TrimSpace(git(t, tree, "rev-parse", "HEAD"))
	if got := strings.TrimSpace(git(t, mirror, "rev-parse", "refs/heads/jarvis/inst1")); got != workerHead {
		t.Fatalf("fetch --prune destroyed the worker branch: %s != %s", got, workerHead)
	}
	// A branch deleted upstream disappears from the store's remote refs.
	git(t, origin, "branch", "feature/x")
	if err := s.Ensure(ctx, "demo", ""); err != nil {
		t.Fatal(err)
	}
	git(t, origin, "branch", "-D", "feature/x")
	if err := s.Ensure(ctx, "demo", ""); err != nil {
		t.Fatal(err)
	}
	if err := gitStatus(mirror, "rev-parse", "--verify", "refs/remotes/origin/feature/x"); err == nil {
		t.Fatalf("prune did not delete refs/remotes/origin/feature/x")
	}
}

func TestEnsureOriginFromConfig(t *testing.T) {
	origin := newOrigin(t)
	s, _ := newStore(t)
	ctx := context.Background()

	if err := os.MkdirAll(s.ReposRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "# comment\n\ndemo " + origin + "\n"
	if err := os.WriteFile(filepath.Join(s.ReposRoot, ConfigName), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Ensure(ctx, "demo", ""); err != nil {
		t.Fatalf("ensure from config: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.MirrorPath("demo"), "HEAD")); err != nil {
		t.Fatal(err)
	}
	// Unknown slug without --origin and without a config line: clear error.
	err := s.Ensure(ctx, "other", "")
	if err == nil || !strings.Contains(err.Error(), "no origin URL") {
		t.Fatalf("want missing-origin error, got %v", err)
	}
}

func TestEnsureLockSerializes(t *testing.T) {
	origin := newOrigin(t)
	s, _ := newStore(t)
	if err := s.Ensure(context.Background(), "demo", origin); err != nil {
		t.Fatal(err)
	}
	// Hold the lock; Ensure must block until ctx expires.
	lk, err := lockAcquireForTest(s.ReposRoot, "demo")
	if err != nil {
		t.Fatal(err)
	}
	defer lk()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = s.Ensure(ctx, "demo", "")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want ctx deadline error, got %v", err)
	}
	if time.Since(start) < 200*time.Millisecond {
		t.Fatalf("ensure did not wait for the lock")
	}
}

func TestGetWorktree(t *testing.T) {
	origin := newOrigin(t)
	s, _ := newStore(t)
	ctx := context.Background()
	if err := s.Ensure(ctx, "demo", origin); err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(git(t, origin, "rev-parse", "main"))

	path, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if want2 := filepath.Join(s.TreesDir("demo"), "inst1"); path != want2 {
		t.Fatalf("path = %s, want %s", path, want2)
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		t.Fatalf("tree not a worktree: %v", err)
	}
	if got := strings.TrimSpace(git(t, path, "rev-parse", "HEAD")); got != want {
		t.Fatalf("tree HEAD = %s, want origin/main %s", got, want)
	}
	if br := strings.TrimSpace(git(t, path, "rev-parse", "--abbrev-ref", "HEAD")); br != "jarvis/inst1" {
		t.Fatalf("branch = %s, want jarvis/inst1", br)
	}

	// Idempotent: same instance again returns the same path.
	path2, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil || path2 != path {
		t.Fatalf("re-get: %v %s", err, path2)
	}
}

func TestGetBranchInUse(t *testing.T) {
	origin := newOrigin(t)
	s, _ := newStore(t)
	ctx := context.Background()
	if err := s.Ensure(ctx, "demo", origin); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "demo", "inst1", "", "shared"); err != nil {
		t.Fatal(err)
	}
	_, err := s.Get(ctx, "demo", "inst2", "", "shared")
	if !errors.Is(err, workspace.ErrBranchInUse) {
		t.Fatalf("want ErrBranchInUse, got %v", err)
	}
}

func TestGetMissingStoreAndBadNames(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	_, err := s.Get(ctx, "demo", "inst1", "", "")
	if err == nil || !strings.Contains(err.Error(), "ensure") {
		t.Fatalf("want missing-store error, got %v", err)
	}
	for _, bad := range []string{"", "a/b", "..", "."} {
		if err := s.Ensure(ctx, bad, "x"); err == nil {
			t.Fatalf("ensure accepted slug %q", bad)
		}
	}
	origin := newOrigin(t)
	if err := s.Ensure(ctx, "demo", origin); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "demo", "a/b", "", ""); err == nil {
		t.Fatal("get accepted instance-id a/b")
	}
}

func TestReleaseAndReGetKeepsCommits(t *testing.T) {
	origin := newOrigin(t)
	s, _ := newStore(t)
	ctx := context.Background()
	if err := s.Ensure(ctx, "demo", origin); err != nil {
		t.Fatal(err)
	}
	path, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	commit(t, path, "worker work")

	if err := s.Release(ctx, "demo", "inst1"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("tree still exists after release")
	}
	// Lenient: releasing again is a no-op.
	if err := s.Release(ctx, "demo", "inst1"); err != nil {
		t.Fatalf("re-release: %v", err)
	}
	// Refresh between release and re-get must not eat the branch.
	if err := s.Ensure(ctx, "demo", ""); err != nil {
		t.Fatal(err)
	}
	// Re-get re-attaches the branch with its commit.
	path2, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatalf("re-get: %v", err)
	}
	log := git(t, path2, "log", "--oneline")
	if !strings.Contains(log, "worker work") {
		t.Fatalf("re-get lost the worker commit:\n%s", log)
	}
	// A dangling registration (dir removed by hand) is pruned on release.
	if err := os.RemoveAll(path2); err != nil {
		t.Fatal(err)
	}
	if err := s.Release(ctx, "demo", "inst1"); err != nil {
		t.Fatalf("release dangling: %v", err)
	}
	out := git(t, s.MirrorPath("demo"), "worktree", "list", "--porcelain")
	if strings.Contains(out, path2) {
		t.Fatalf("dangling registration survived release:\n%s", out)
	}
}

func TestReleaseDirtyAndForce(t *testing.T) {
	origin := newOrigin(t)
	s, _ := newStore(t)
	ctx := context.Background()
	if err := s.Ensure(ctx, "demo", origin); err != nil {
		t.Fatal(err)
	}
	path, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "dirty.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Release(ctx, "demo", "inst1"); err == nil {
		t.Fatal("release accepted a dirty tree")
	}
	if err := s.ReleaseForce(ctx, "demo", "inst1"); err != nil {
		t.Fatalf("release force: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("tree still exists after force release")
	}
	// The branch survives a forced release.
	mirror := s.MirrorPath("demo")
	if err := gitStatus(mirror, "rev-parse", "--verify", "refs/heads/jarvis/inst1"); err != nil {
		t.Fatalf("forced release deleted the branch: %v", err)
	}
}

func TestPruneAgesOldTreesOnly(t *testing.T) {
	origin := newOrigin(t)
	s, _ := newStore(t)
	ctx := context.Background()
	if err := s.Ensure(ctx, "demo", origin); err != nil {
		t.Fatal(err)
	}
	oldPath, err := s.Get(ctx, "demo", "old-inst", "", "")
	if err != nil {
		t.Fatal(err)
	}
	freshPath, err := s.Get(ctx, "demo", "fresh-inst", "", "")
	if err != nil {
		t.Fatal(err)
	}
	// An unregistered leftover directory.
	orphan := filepath.Join(s.TreesDir("demo"), "orphan")
	if err := os.MkdirAll(filepath.Join(orphan, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "sub", "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Age the old tree, its gitdir and the orphan (recursively).
	old := time.Now().Add(-72 * time.Hour)
	ageAll(t, oldPath, old)
	ageAll(t, filepath.Join(s.MirrorPath("demo"), "worktrees", "old-inst"), old)
	ageAll(t, orphan, old)

	removed, err := s.Prune(ctx, "demo", 48*time.Hour)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	got := strings.Join(removed, ",")
	if !strings.Contains(got, oldPath) || !strings.Contains(got, orphan) {
		t.Fatalf("removed = %v, want old tree and orphan", removed)
	}
	if strings.Contains(got, freshPath) {
		t.Fatalf("prune removed the fresh tree: %v", removed)
	}
	if _, err := os.Stat(freshPath); err != nil {
		t.Fatalf("fresh tree gone: %v", err)
	}
	// Dangling registration for the pruned old tree is gone.
	out := git(t, s.MirrorPath("demo"), "worktree", "list", "--porcelain")
	if strings.Contains(out, oldPath) {
		t.Fatalf("old registration survived prune:\n%s", out)
	}
	// Non-positive older-than is rejected.
	if _, err := s.Prune(ctx, "demo", 0); err == nil {
		t.Fatal("prune accepted older-than 0")
	}
}

func ageAll(t *testing.T, root string, when time.Time) {
	t.Helper()
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, when, when)
	})
	if err != nil {
		t.Fatalf("age %s: %v", root, err)
	}
}

func TestDeleteBranch(t *testing.T) {
	origin := newOrigin(t)
	s, _ := newStore(t)
	ctx := context.Background()
	if err := s.Ensure(ctx, "demo", origin); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	mirror := s.MirrorPath("demo")

	if _, err := s.Get(ctx, "demo", "inst1", "", ""); err != nil {
		t.Fatalf("get: %v", err)
	}
	if err := gitStatus(mirror, "rev-parse", "--verify", "refs/heads/jarvis/inst1"); err != nil {
		t.Fatalf("branch missing before delete: %v", err)
	}
	if err := s.Release(ctx, "demo", "inst1"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := s.DeleteBranch(ctx, "demo", "jarvis/inst1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := gitStatus(mirror, "rev-parse", "--verify", "refs/heads/jarvis/inst1"); err == nil {
		t.Fatal("branch survived delete")
	}
	// Missing branch: no-op.
	if err := s.DeleteBranch(ctx, "demo", "jarvis/inst1"); err != nil {
		t.Fatalf("delete missing branch: %v", err)
	}
	// A branch checked out in a worktree is refused (git) — release first.
	if _, err := s.Get(ctx, "demo", "inst2", "", ""); err != nil {
		t.Fatalf("get inst2: %v", err)
	}
	if err := s.DeleteBranch(ctx, "demo", "jarvis/inst2"); err == nil {
		t.Fatal("delete accepted a checked-out branch")
	}
}

func TestEnsureSetsHooksPathIdempotently(t *testing.T) {
	origin := newOrigin(t)
	s, _ := newStore(t)
	ctx := context.Background()
	mirror := s.MirrorPath("demo")

	if err := s.Ensure(ctx, "demo", origin); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if got := strings.TrimSpace(git(t, mirror, "config", "--get", "core.hooksPath")); got != HooksPath {
		t.Fatalf("fresh mirror core.hooksPath = %q, want %q", got, HooksPath)
	}
	// Second run: no-op — Ensure stays green and the value is untouched.
	if err := s.Ensure(ctx, "demo", ""); err != nil {
		t.Fatalf("second ensure: %v", err)
	}
	if got := strings.TrimSpace(git(t, mirror, "config", "--get", "core.hooksPath")); got != HooksPath {
		t.Fatalf("hooksPath changed on re-ensure: %q, want %q", got, HooksPath)
	}
}

func TestEnsureHooksPathConflictStops(t *testing.T) {
	origin := newOrigin(t)
	s, _ := newStore(t)
	ctx := context.Background()
	mirror := s.MirrorPath("demo")

	if err := s.Ensure(ctx, "demo", origin); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	git(t, mirror, "config", "core.hooksPath", "some/other-hooks")

	err := s.Ensure(ctx, "demo", "")
	if !errors.Is(err, ErrHooksPathConflict) {
		t.Fatalf("want ErrHooksPathConflict, got %v", err)
	}
	// The conflicting value survives: the store stops, it does not overwrite.
	if got := strings.TrimSpace(git(t, mirror, "config", "--get", "core.hooksPath")); got != "some/other-hooks" {
		t.Fatalf("conflicting hooksPath was overwritten: %q", got)
	}
	// Nothing else was disturbed either.
	if _, err := os.Stat(filepath.Join(mirror, "HEAD")); err != nil {
		t.Fatalf("mirror damaged by the stopped ensure: %v", err)
	}
}

func TestHooksPathActiveInWorktree(t *testing.T) {
	origin := newOrigin(t)
	s, _ := newStore(t)
	ctx := context.Background()
	if err := s.Ensure(ctx, "demo", origin); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	path, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	// The mirror's core.hooksPath resolves inside the worktree: a failing
	// scripts/git-hooks/pre-commit blocks the commit, a passing one allows it.
	hookDir := filepath.Join(path, "scripts", "git-hooks")
	if err := os.MkdirAll(hookDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(hookDir, "pre-commit")
	commitArgs := []string{"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m"}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := gitStatus(path, append(commitArgs, "blocked")...); err == nil {
		t.Fatal("commit succeeded despite a failing pre-commit hook")
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := gitStatus(path, append(commitArgs, "allowed")...); err != nil {
		t.Fatalf("commit with a passing hook: %v", err)
	}
}

// TestReleaseUnregisteredDirectory covers the 2026-12-20 sweep failure:
// directories under TreesRoot that exist but were never registered as
// worktrees (stray leftovers) must surface ErrNotWorktree — not an opaque
// "git worktree remove exit 128" — and must not be deleted.
func TestReleaseUnregisteredDirectory(t *testing.T) {
	origin := newOrigin(t)
	s, _ := newStore(t)
	ctx := context.Background()
	if err := s.Ensure(ctx, "demo", origin); err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(s.TreesDir("demo"), "stray-dir")
	if err := os.MkdirAll(filepath.Join(stray, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stray, "inner", "notes.txt"), []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := s.Release(ctx, "demo", "stray-dir")
	if !errors.Is(err, ErrNotWorktree) {
		t.Fatalf("release of an unregistered dir: got %v, want ErrNotWorktree", err)
	}
	if _, err := os.Stat(filepath.Join(stray, "inner", "notes.txt")); err != nil {
		t.Fatalf("unregistered dir was deleted: %v", err)
	}
	// --force still removes it knowingly.
	if err := s.ReleaseForce(ctx, "demo", "stray-dir"); err != nil {
		t.Fatalf("release force: %v", err)
	}
	if _, err := os.Stat(stray); !os.IsNotExist(err) {
		t.Fatal("stray dir still exists after force release")
	}
}
