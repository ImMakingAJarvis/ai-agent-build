package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// The cutover (plan task cutover-review-sweep) moved the GitHub merge
// listener out of review-sweep and into the review-settle plugin
// (internal/plugins/reviewsettle), so the two never run as double
// listeners on the github.pull_request stream. These tests pin the new
// service shape: the merge-listener source is gone, review-sweep does not
// start or name it, and the compose service still builds cmd/review-sweep
// without a GPU.

// repoRootCompose walks up from the package dir to the docker-compose.yml
// at the repo root (the test runs from cmd/review-sweep).
func repoRootCompose(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		cand := filepath.Join(dir, "docker-compose.yml")
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("docker-compose.yml not found above the package dir")
		}
		dir = parent
	}
}

// TestMergeListenerGone fails if the merge listener came back: the file
// must not exist and no source in the package may start it or declare its
// queue (review-merge-github), which the review-settle plugin now owns.
func TestMergeListenerGone(t *testing.T) {
	if _, err := os.Stat("mergelistener.go"); err == nil {
		t.Error("cmd/review-sweep/mergelistener.go exists: the merge listener was cut over to the review-settle plugin and must not return here")
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat mergelistener.go: %v", err)
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		src, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		// The runner function and the queue name as a Go string literal —
		// comments may still narrate the cutover.
		for _, bad := range []string{"runMergeListener", `"review-merge-github"`} {
			if strings.Contains(string(src), bad) {
				t.Errorf("%s references %s: the merge listener belongs to the review-settle plugin now", e.Name(), bad)
			}
		}
	}
}

// TestComposeReviewSweepShape reads the real docker-compose.yml and checks
// the review-sweep service block after the cutover: it still exists, still
// builds cmd/review-sweep, and carries no GPU (a reviewer or sweep process
// must never load the 4090).
func TestComposeReviewSweepShape(t *testing.T) {
	content, err := os.ReadFile(repoRootCompose(t))
	if err != nil {
		t.Fatalf("read compose: %v", err)
	}
	var doc struct {
		Services map[string]struct {
			Build struct {
				Args map[string]string `yaml:"args"`
			} `yaml:"build"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(content, &doc); err != nil {
		t.Fatalf("parse compose: %v", err)
	}
	svc, ok := doc.Services["review-sweep"]
	if !ok {
		t.Fatal("review-sweep service missing from docker-compose.yml")
	}
	if got := svc.Build.Args["BIN"]; got != "cmd/review-sweep" {
		t.Errorf("review-sweep build args BIN = %q, want cmd/review-sweep", got)
	}
	var block struct {
		Services map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(content, &block); err != nil {
		t.Fatalf("parse compose: %v", err)
	}
	if gpuInService(block.Services["review-sweep"]) {
		t.Error("review-sweep service block carries a GPU reservation")
	}
}

// gpuInService reports whether a parsed compose service block carries a GPU:
// a "devices" key at any depth or "nvidia" in any key or string value (the
// same rule TestComposeReviewNoGPU in cmd/review-worker enforces).
func gpuInService(v any) bool {
	switch node := v.(type) {
	case map[string]any:
		for k, child := range node {
			if strings.EqualFold(k, "devices") || strings.Contains(strings.ToLower(k), "nvidia") {
				return true
			}
			if gpuInService(child) {
				return true
			}
		}
	case []any:
		for _, child := range node {
			if gpuInService(child) {
				return true
			}
		}
	case string:
		return strings.Contains(strings.ToLower(node), "nvidia")
	}
	return false
}
