package repomap

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGit answers every call with commit (the trailing newline stands
// in for git's output, which Map trims).
func fakeGit(commit string) func(ctx context.Context, dir string, args ...string) (string, error) {
	return func(ctx context.Context, dir string, args ...string) (string, error) {
		return commit, nil
	}
}

func TestMapCachesPerCommit(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	write(t, root, "a.go", goSrc)
	write(t, root, "b.py", pySrc)
	m := &Mapper{CacheDir: cache, Git: fakeGit("abc123\n")}

	got1, err := m.Map(context.Background(), root, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got1, "a.go") || !strings.Contains(got1, "b.py") {
		t.Fatalf("first map missing the files:\n%s", got1)
	}
	entries, err := os.ReadDir(cache)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("want one cache file after the first map, got %d: %v", len(entries), entries)
	}

	// Delete a file from the root: the second call is served from the
	// cache and returns the same text.
	if err := os.Remove(filepath.Join(root, "a.go")); err != nil {
		t.Fatal(err)
	}
	got2, err := m.Map(context.Background(), root, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got2 != got1 {
		t.Fatalf("second map at the same commit differs (cache miss):\nfirst:\n%s\nsecond:\n%s", got1, got2)
	}
	if !strings.Contains(got2, "a.go") {
		t.Errorf("second map should still name the deleted a.go from the cache:\n%s", got2)
	}
}

func TestMapRewalksNewCommit(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	write(t, root, "a.go", goSrc)
	var commit = "c1"
	m := &Mapper{CacheDir: cache, Git: func(ctx context.Context, dir string, args ...string) (string, error) {
		return commit, nil
	}}

	first, err := m.Map(context.Background(), root, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first, "a.go") {
		t.Fatalf("first map missing a.go:\n%s", first)
	}

	// A new commit re-walks: the deletion shows up.
	commit = "c2"
	if err := os.Remove(filepath.Join(root, "a.go")); err != nil {
		t.Fatal(err)
	}
	second, err := m.Map(context.Background(), root, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(second, "a.go") {
		t.Errorf("new-commit map should not name the deleted a.go:\n%s", second)
	}
}

func TestMapNonGitRoot(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	write(t, root, "a.go", goSrc)
	m := &Mapper{CacheDir: cache, Git: func(ctx context.Context, dir string, args ...string) (string, error) {
		return "", os.ErrNotExist
	}}
	got, err := m.Map(context.Background(), root, nil, 0)
	if err != nil {
		t.Fatalf("a non-git root still maps: %v", err)
	}
	if !strings.Contains(got, "a.go") {
		t.Errorf("map missing a.go:\n%s", got)
	}
	entries, err := os.ReadDir(cache)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("a non-git root leaves no cache file, got %v", entries)
	}
}

func TestMapZeroBudgetUsesDefault(t *testing.T) {
	root := t.TempDir()
	src := "package demo\n"
	for i := 0; i < 5; i++ {
		name := "F" + string(rune('A'+i))
		src += "\nfunc " + name + "() {}\n"
	}
	write(t, root, "f.go", src)
	m := &Mapper{CacheDir: t.TempDir(), DefaultBudget: 30, Git: fakeGit("c1")}
	got, err := m.Map(context.Background(), root, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	files, err := Inventory(root)
	if err != nil {
		t.Fatal(err)
	}
	want := Render(files, nil, 30)
	if got != want {
		t.Fatalf("budget 0 should take the mapper's DefaultBudget:\ngot:\n%s\nwant:\n%s", got, want)
	}
	if !strings.Contains(got, "[cut:") {
		t.Errorf("a 30-token budget should cut the five symbols:\n%s", got)
	}
}
