package worktreestore

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// pushFile commits one file on a branch cut from main and pushes it.
func pushFile(t *testing.T, origin, branch, name, body string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "clone")
	git(t, filepath.Dir(dir), "clone", "-q", origin, dir)
	if branch != "main" {
		git(t, dir, "checkout", "-q", "-b", branch)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", name)
	git(t, dir, "commit", "-q", "-m", branch+" "+name)
	git(t, dir, "push", "-q", "origin", "HEAD:refs/heads/"+branch)
}

func stackStore(t *testing.T) (*Store, string, *fakePRPublisher) {
	t.Helper()
	s, origin, pub := finishTestStore(t)
	git(t, origin, "config", "receive.denyCurrentBranch", "ignore")
	return s, origin, pub
}

func TestStackMergesOpenBranchesAndKeepsMain(t *testing.T) {
	s, origin, pub := stackStore(t)
	ctx := context.Background()
	pushFile(t, origin, "jarvis/a", "a.txt", "a\n")
	pushFile(t, origin, "jarvis/b", "b.txt", "b\n")
	pushFile(t, origin, "main", "main.txt", "newer\n")
	path, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Stack(ctx, "demo", "inst1", []string{"jarvis/a", "jarvis/b", "jarvis/gone"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Included, []string{"jarvis/a", "jarvis/b"}) || !reflect.DeepEqual(res.Skipped, []string{"jarvis/gone"}) {
		t.Fatalf("stack = %+v", res)
	}
	for _, f := range []string{"a.txt", "b.txt", "main.txt"} {
		if _, err := os.Stat(filepath.Join(path, f)); err != nil {
			t.Errorf("%s missing from the stacked tree: %v", f, err)
		}
	}
	if got := strings.TrimSpace(git(t, path, "rev-parse", "HEAD")); got != res.Head {
		t.Errorf("Head = %s, tree is at %s", res.Head, got)
	}

	// Nothing of its own: no PR, also after a release and a second get.
	for i := 0; i < 2; i++ {
		fin, err := s.Finish(ctx, "demo", "inst1", FinishOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if fin.PRURL != "" || pub.calls != 0 {
			t.Fatalf("a tree with only stacked commits opened a PR: %+v", fin)
		}
		if err := s.Release(ctx, "demo", "inst1"); err != nil {
			t.Fatal(err)
		}
		if path, err = s.Get(ctx, "demo", "inst1", "", ""); err != nil {
			t.Fatal(err)
		}
	}

	// Own work on top is published against main.
	if err := os.WriteFile(filepath.Join(path, "own.txt"), []byte("own\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fin, err := s.Finish(ctx, "demo", "inst1", FinishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if fin.PRURL == "" || pub.base != "main" {
		t.Fatalf("own work not published against main: %+v base=%s", fin, pub.base)
	}
}

func TestStackLeavesConflictOut(t *testing.T) {
	s, origin, _ := stackStore(t)
	ctx := context.Background()
	pushFile(t, origin, "jarvis/a", "same.txt", "a\n")
	pushFile(t, origin, "jarvis/b", "same.txt", "b\n")
	path, err := s.Get(ctx, "demo", "inst1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Stack(ctx, "demo", "inst1", []string{"jarvis/a", "jarvis/b"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Included, []string{"jarvis/a"}) || !reflect.DeepEqual(res.Conflicts, []string{"jarvis/b"}) {
		t.Fatalf("stack = %+v", res)
	}
	if st := strings.TrimSpace(git(t, path, "status", "--porcelain")); st != "" {
		t.Fatalf("conflict left the tree dirty: %s", st)
	}
}

// A resumed round's tree holds work: stacking must not touch it.
func TestStackDoesNotChangeTreeWithWork(t *testing.T) {
	for _, committed := range []bool{true, false} {
		s, origin, _ := stackStore(t)
		ctx := context.Background()
		pushFile(t, origin, "jarvis/a", "a.txt", "a\n")
		path, err := s.Get(ctx, "demo", "inst1", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if committed {
			commit(t, path, "own work")
		} else if err := os.WriteFile(filepath.Join(path, "own.txt"), []byte("own\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := git(t, path, "rev-parse", "HEAD")
		res, err := s.Stack(ctx, "demo", "inst1", []string{"jarvis/a"})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(res.Skipped, []string{"jarvis/a"}) || git(t, path, "rev-parse", "HEAD") != before {
			t.Fatalf("committed=%v: tree with work was changed: %+v", committed, res)
		}
	}
}
