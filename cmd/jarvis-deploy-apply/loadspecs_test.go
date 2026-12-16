package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The 2026-12-15 dead-lock: the deploy tree's specs carried a front-matter
// field the installed jarvis-deploy-apply did not know, so the plan aborted
// before a single binary was built — and building the binaries is the only
// thing that updates the tool. loadSpecs must plan leniently instead.
func TestLoadSpecsFallsBackToLenient(t *testing.T) {
	tree := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tree, "specs"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "---\nid: demo\nname: Demo\nsummary: a demo\nbogus: 1\n---\n\n## Purpose\n\nx\n"
	if err := os.WriteFile(filepath.Join(tree, "specs", "demo.md"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	all, err := loadSpecs(tree)
	if err != nil {
		t.Fatalf("loadSpecs: %v", err)
	}
	if len(all) != 1 || all[0].ID != "demo" {
		t.Errorf("got %d specs: %+v", len(all), all)
	}

	// A spec that no reader can make sense of still fails the deploy.
	if err := os.WriteFile(filepath.Join(tree, "specs", "broken.md"), []byte("no front matter\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSpecs(tree); err == nil {
		t.Error("loadSpecs accepted a spec with no front matter")
	}
}
