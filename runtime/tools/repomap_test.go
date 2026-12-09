// Tests for the repo_map tool (ELR-1, M8.6d, card m8-6d): a temp
// workspace with two Go files and a Mapper with a temp cache dir and a
// fake git that reports one fixed HEAD commit.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ops"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/repomap"
)

// testWorkspace writes two Go files into a fresh temp workspace and
// returns its root.
func testWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"alpha.go": "package alpha\n\nfunc Alpha() int { return 1 }\n\ntype AlphaT struct{ x int }\n",
		"beta.go":  "package beta\n\nfunc Beta() string { return \"hi\" }\n",
	}
	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(root, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// testMapper builds a Mapper with a temp cache dir and a fake git that
// reports one fixed HEAD commit.
func testMapper(t *testing.T) *repomap.Mapper {
	t.Helper()
	return &repomap.Mapper{
		CacheDir: t.TempDir(),
		Git: func(ctx context.Context, dir string, args ...string) (string, error) {
			if len(args) == 3 && args[0] == "rev-parse" && args[1] == "HEAD" {
				return "abc123\n", nil
			}
			return "", errors.New("test git: unexpected args")
		},
	}
}

func runRepoMap(t *testing.T, m *repomap.Mapper, workspace string, args json.RawMessage) ops.Result {
	t.Helper()
	return RepoMap{Mapper: m}.Run(context.Background(), ops.Call{
		Name: "repo_map", Workspace: workspace, Args: args,
	}, func() {})
}

func TestRepoMapMapsWorkspace(t *testing.T) {
	root := testWorkspace(t)
	res := runRepoMap(t, testMapper(t), root, json.RawMessage(`{}`))
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q)", res.Status, res.Error)
	}
	for _, want := range []string{"alpha.go", "beta.go", "func Alpha"} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("map missing %q:\n%s", want, res.Output)
		}
	}
}

func TestRepoMapBudgetCut(t *testing.T) {
	root := testWorkspace(t)
	res := runRepoMap(t, testMapper(t), root, json.RawMessage(`{"budget_tokens":20}`))
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q)", res.Status, res.Error)
	}
	if !strings.Contains(res.Output, "[cut:") {
		t.Errorf("budget 20 should cut the map:\n%s", res.Output)
	}
}

func TestRepoMapPathsPrefix(t *testing.T) {
	root := testWorkspace(t)
	res := runRepoMap(t, testMapper(t), root, json.RawMessage(`{"paths":["alpha.go"]}`))
	if res.Status != agentjob.OpDone {
		t.Fatalf("status %q (err %q)", res.Status, res.Error)
	}
	if !strings.Contains(res.Output, "alpha.go") {
		t.Errorf("map missing alpha.go:\n%s", res.Output)
	}
	if strings.Contains(res.Output, "beta.go") {
		t.Errorf("beta.go should be filtered out:\n%s", res.Output)
	}
}

func TestRepoMapNoWorkspace(t *testing.T) {
	res := runRepoMap(t, testMapper(t), "", json.RawMessage(`{}`))
	if res.Status != agentjob.OpFailed {
		t.Fatalf("status %q", res.Status)
	}
	if !strings.Contains(res.Error, "no workspace") {
		t.Errorf("error %q", res.Error)
	}
}

func TestRepoMapBadArgs(t *testing.T) {
	root := testWorkspace(t)
	res := runRepoMap(t, testMapper(t), root, json.RawMessage(`{"budget_tokens":`))
	if res.Status != agentjob.OpFailed {
		t.Fatalf("status %q", res.Status)
	}
}
