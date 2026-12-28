package worktreestore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakePRPublisher struct {
	url   string
	err   error
	head  string
	base  string
	calls int
}

func (f *fakePRPublisher) Ensure(_ context.Context, _, head, base, _, _ string) (string, error) {
	f.calls++
	f.head, f.base = head, base
	return f.url, f.err
}

func finishTestStore(t *testing.T) (*Store, string, *fakePRPublisher) {
	t.Helper()
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@t")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@t")
	origin := newOrigin(t)
	s, _ := newStore(t)
	pub := &fakePRPublisher{url: "https://github.com/example/repo/pull/1"}
	s.Publisher = pub
	if err := s.Ensure(context.Background(), "demo", origin); err != nil {
		t.Fatal(err)
	}
	return s, origin, pub
}

func TestFinishCommitsPushesAndEnsuresPR(t *testing.T) {
	s, origin, pub := finishTestStore(t)
	ctx := context.Background()
	path, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "worker.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := s.Finish(ctx, "demo", "inst1", FinishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Changed || result.PRURL != pub.url || pub.calls != 1 || pub.head != "jarvis/inst1" || pub.base != "main" {
		t.Fatalf("unexpected finish result: %+v, publisher calls=%d head=%s base=%s", result, pub.calls, pub.head, pub.base)
	}
	if status := strings.TrimSpace(git(t, path, "status", "--porcelain")); status != "" {
		t.Fatalf("tree still dirty after finish: %s", status)
	}
	if got := strings.TrimSpace(git(t, origin, "rev-parse", "refs/heads/jarvis/inst1")); got != result.Commit {
		t.Fatalf("pushed commit %s != result %s", got, result.Commit)
	}
	if msg := git(t, path, "log", "-1", "--format=%B"); !strings.Contains(msg, "Co-Authored-By: Claude Code") {
		t.Fatalf("automatic commit lacks attribution: %s", msg)
	}
}

func TestFinishCleanTreeDoesNotCreateEmptyPR(t *testing.T) {
	s, _, pub := finishTestStore(t)
	ctx := context.Background()
	if _, err := s.Get(ctx, "demo", "inst1", "", ""); err != nil {
		t.Fatal(err)
	}
	result, err := s.Finish(ctx, "demo", "inst1", FinishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Changed || result.PRURL != "" || pub.calls != 0 {
		t.Fatalf("clean tree should not publish an empty PR: %+v calls=%d", result, pub.calls)
	}
}

func TestFinishRefusesOperationalNotes(t *testing.T) {
	s, _, pub := finishTestStore(t)
	ctx := context.Background()
	path, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(path, "notes", "conversations", "agent-2026-12-25.md")
	if err := os.MkdirAll(filepath.Dir(note), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(note, []byte("note\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Finish(ctx, "demo", "inst1", FinishOptions{}); err == nil || !strings.Contains(err.Error(), "refusing to commit") {
		t.Fatalf("notes refusal = %v", err)
	}
	if pub.calls != 0 {
		t.Fatal("publisher called for refused notes")
	}
	if _, err := os.Stat(note); err != nil {
		t.Fatalf("refused note was removed: %v", err)
	}
}

// The first status entry of an unstaged edit starts with a space; losing it
// used to turn notes/a.md into otes/a.md and publish the private note.
func TestFinishRefusesProtectedEdits(t *testing.T) {
	for _, name := range []string{"notes/a.md", "job-notes.md", "notes/caf\u00e9 plan.md", ".env.local"} {
		t.Run(name, func(t *testing.T) {
			s, _, pub := finishTestStore(t)
			ctx := context.Background()
			path, err := s.Get(ctx, "demo", "inst1", "", "")
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(path, name)
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("seed\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			git(t, path, "add", "-A")
			git(t, path, "commit", "-q", "-m", "seed")
			head := git(t, path, "rev-parse", "HEAD")
			if err := os.WriteFile(file, []byte("private\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Finish(ctx, "demo", "inst1", FinishOptions{}); err == nil || !strings.Contains(err.Error(), "refusing to commit") {
				t.Fatalf("edit refusal = %v", err)
			}
			// Moving it out of the protected path must not hide it either.
			git(t, path, "checkout", "-q", "--", ".")
			git(t, path, "mv", name, "public.md")
			if _, err := s.Finish(ctx, "demo", "inst1", FinishOptions{}); err == nil || !strings.Contains(err.Error(), "refusing to commit") {
				t.Fatalf("rename refusal = %v", err)
			}
			if pub.calls != 0 || git(t, path, "rev-parse", "HEAD") != head {
				t.Fatal("protected file was committed or published")
			}
		})
	}
}

func TestFinishIgnoresPythonCaches(t *testing.T) {
	s, _, pub := finishTestStore(t)
	ctx := context.Background()
	path, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(path, "__pycache__")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(path, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "__pycache__/\n.env\n")
	write("__pycache__/tracked.pyc", "old")
	git(t, path, "add", "-A")
	git(t, path, "add", "-f", "__pycache__/tracked.pyc")
	git(t, path, "commit", "-q", "-m", "seed")
	write("__pycache__/tracked.pyc", "rewritten by a test run")
	write("__pycache__/ignored.pyc", "new")
	result, err := s.Finish(ctx, "demo", "inst1", FinishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Changed || pub.calls != 1 {
		t.Fatalf("caches were committed: %+v, publisher calls=%d", result, pub.calls)
	}
	if local, err := LocalFiles(ctx, path); err != nil || len(local) != 0 {
		t.Fatalf("LocalFiles = %v, %v; want none", local, err)
	}
	// Any other ignored file publishes too, and is reported as local data.
	write(".env", "SECRET=local\n")
	write("work.txt", "work\n")
	if _, err := s.Finish(ctx, "demo", "inst1", FinishOptions{}); err != nil {
		t.Fatal(err)
	}
	if files := git(t, path, "ls-tree", "-r", "--name-only", "HEAD"); strings.Contains(files, ".env") || !strings.Contains(files, "work.txt") {
		t.Fatalf("published files: %s", files)
	}
	if local, err := LocalFiles(ctx, path); err != nil || len(local) != 1 || local[0] != ".env" {
		t.Fatalf("LocalFiles = %v, %v; want [.env]", local, err)
	}
}

func TestProtectedPath(t *testing.T) {
	for _, path := range []string{"notes/conversations/agent-2026-12-25.md", "job-notes.md", ".env", ".env.local", ".env.production", ".envrc", "config.env.local", "key.pem", "token.txt"} {
		if !protectedPath(path) {
			t.Errorf("protectedPath(%q) = false", path)
		}
	}
	for _, path := range []string{"cmd/worker/main.go", "internal/secrets/store.go"} {
		if protectedPath(path) {
			t.Errorf("protectedPath(%q) = true for ordinary code", path)
		}
	}
}

func TestFinishPublisherFailureReturnsError(t *testing.T) {
	s, _, pub := finishTestStore(t)
	pub.url = ""
	pub.err = errors.New("github unavailable")
	ctx := context.Background()
	path, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "worker.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Finish(ctx, "demo", "inst1", FinishOptions{}); err == nil || !strings.Contains(err.Error(), "github unavailable") {
		t.Fatalf("publisher failure = %v", err)
	}
	// The local commit and tree remain available for a later retry.
	if status := strings.TrimSpace(git(t, path, "status", "--porcelain")); status != "" {
		t.Fatalf("unexpected dirty state after failed publication: %s", status)
	}
}

func TestGetUsesRemotePreviousBranch(t *testing.T) {
	s, _, _ := finishTestStore(t)
	ctx := context.Background()
	path, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	branch := "jarvis/inst1"
	commit(t, path, "previous work")
	want := strings.TrimSpace(git(t, path, "rev-parse", "HEAD"))
	git(t, path, "push", "-q", "origin", branch)
	if err := s.Release(ctx, "demo", "inst1"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteBranch(ctx, "demo", branch); err != nil {
		t.Fatal(err)
	}
	path, err = s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(git(t, path, "rev-parse", "HEAD")); got != want {
		t.Fatalf("remote previous branch HEAD = %s, want %s", got, want)
	}
}

func TestGetPreservesLocalOnlyBranch(t *testing.T) {
	s, _, _ := finishTestStore(t)
	ctx := context.Background()
	path, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	branch := "jarvis/inst1"
	commit(t, path, "pushed")
	git(t, path, "push", "-q", "origin", branch)
	commit(t, path, "local only")
	want := strings.TrimSpace(git(t, path, "rev-parse", "HEAD"))
	if err := s.Release(ctx, "demo", "inst1"); err != nil {
		t.Fatal(err)
	}
	path, err = s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(git(t, path, "rev-parse", "HEAD")); got != want {
		t.Fatalf("local-only commit was overwritten: got %s, want %s", got, want)
	}
}

func TestGetFastForwardsRequestedPreviousBranch(t *testing.T) {
	s, _, _ := finishTestStore(t)
	ctx := context.Background()
	path, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	branch := "jarvis/inst1"
	commit(t, path, "first")
	first := strings.TrimSpace(git(t, path, "rev-parse", "HEAD"))
	git(t, path, "push", "-q", "origin", branch)
	commit(t, path, "second")
	second := strings.TrimSpace(git(t, path, "rev-parse", "HEAD"))
	git(t, path, "push", "-q", "origin", branch)
	if err := s.Release(ctx, "demo", "inst1"); err != nil {
		t.Fatal(err)
	}
	mirror := s.MirrorPath("demo")
	git(t, mirror, "branch", "-f", branch, first)
	path, err = s.Get(ctx, "demo", "inst1", "origin/"+branch, branch)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(git(t, path, "rev-parse", "HEAD")); got != second {
		t.Fatalf("re-attached previous branch at %s, want fast-forwarded %s", got, second)
	}
}
