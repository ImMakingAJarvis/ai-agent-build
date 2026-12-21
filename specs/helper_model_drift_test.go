package specs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	yaml "go.yaml.in/yaml/v3"
)

// Drift checks for the iGPU helper's model (specs/engine-igpu.md).
//
// docker-compose.yml's `engine-igpu.command` is the single source of truth
// for which GGUF the helper serves. PR #722 repointed it at
// qwen3.5-4b.gguf and updated this spec, but left the operator-facing docs,
// the helper brief, install_helper.sh and `jarvis-helper --status` naming the
// old jarvis-igpu.gguf — a root-owned symlink to qwen2.5-3b.gguf that nothing
// loads. Following those did nothing at all (and --status printed the wrong
// model and a 0-byte size), so the divergence was invisible. These tests fail
// when the named model stops matching compose.

const helperModelAllowFile = "config/helper-model-drift-allow.txt"

// staleHelperModel is the GGUF name the helper outgrew; see above.
const staleHelperModel = "jarvis-igpu.gguf"

// igpuComposeModel returns the GGUF path named by `-m` in the engine-igpu
// service's command.
func igpuComposeModel(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, "docker-compose.yml"))
	if err != nil {
		t.Fatalf("read docker-compose.yml: %v", err)
	}
	var d struct {
		Services map[string]struct {
			Command any `yaml:"command"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(b, &d); err != nil {
		t.Fatalf("parse docker-compose.yml: %v", err)
	}
	svc, ok := d.Services["engine-igpu"]
	if !ok {
		t.Fatal("docker-compose.yml has no engine-igpu service")
	}
	var args []string
	switch c := svc.Command.(type) {
	case string:
		args = strings.Fields(c)
	case []any:
		for _, a := range c {
			args = append(args, toString(a))
		}
	}
	for i, a := range args {
		if a == "-m" && i+1 < len(args) {
			return args[i+1]
		}
	}
	t.Fatal("engine-igpu.command names no -m model")
	return ""
}

func toString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// TestHelperModelNamedInDocs: every operator-facing place that says which
// model the helper runs must name the file compose actually loads.
func TestHelperModelNamedInDocs(t *testing.T) {
	want := igpuComposeModel(t)
	if want == "" {
		t.Skip("no -m model resolved")
	}
	for _, f := range []string{
		"specs/engine-igpu.md",           // the declared source of truth
		"scripts/jarvis-helper-context.md", // the live helper brief
		"docs/agent-claude.md",           // installed as ~/.claude/CLAUDE.md
	} {
		b, err := os.ReadFile(filepath.Join(repoRoot, f))
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		if !strings.Contains(string(b), want) {
			t.Errorf("%s does not name the served model %s — the helper's "+
				"documented model has drifted from docker-compose.yml", f, want)
		}
	}
}

// TestHelperStatusAsksTheEngine: `jarvis-helper --status` used to stat a
// hardcoded model file, so it reported a model the engine was not serving.
// It must ask the engine instead.
func TestHelperStatusAsksTheEngine(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "jarvis-helper"))
	if err != nil {
		t.Fatalf("read scripts/jarvis-helper: %v", err)
	}
	s := string(b)
	if !strings.Contains(s, "/v1/models") {
		t.Error("scripts/jarvis-helper --status does not query /v1/models; " +
			"it cannot report the model the engine actually serves")
	}
	if strings.Contains(s, "local f=/opt/jarvis-igpu/models/") {
		t.Error("scripts/jarvis-helper --status stats a hardcoded model file " +
			"again; report what the engine loaded")
	}
}

// TestNoStaleHelperModelPathInExecutables: the stale GGUF name must not
// reappear in deploy/runtime code. Prose that warns about it is fine; code
// that acts on it is not. Accepted leftovers live in the allow file.
func TestNoStaleHelperModelPathInExecutables(t *testing.T) {
	allow := map[string]bool{}
	if b, err := os.ReadFile(filepath.Join(repoRoot, helperModelAllowFile)); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			allow[line] = true
		}
	}

	dirs := []string{"scripts", "systemd", "cmd"}
	var hits []string
	for _, dir := range dirs {
		filepath.WalkDir(filepath.Join(repoRoot, dir), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, rerr := filepath.Rel(repoRoot, p)
			if rerr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			// Executable code only: docs and briefs are covered by the
			// positive test above and legitimately warn about the name.
			// scripts/jarvis-helper and friends carry no extension.
			ext := filepath.Ext(rel)
			suffix := strings.HasSuffix(rel, ".sh") || strings.HasSuffix(rel, ".service") ||
				strings.HasSuffix(rel, ".go") ||
				(ext == "" && strings.HasPrefix(rel, "scripts/"))
			if !suffix {
				return nil
			}
			if strings.HasSuffix(rel, "_test.go") {
				return nil
			}
			b, rverr := os.ReadFile(p)
			if rverr != nil {
				return nil
			}
			if strings.Contains(string(b), staleHelperModel) {
				hits = append(hits, rel)
			}
			return nil
		})
	}

	var unlisted []string
	for _, h := range hits {
		if !allow[h] {
			unlisted = append(unlisted, h)
		}
	}
	if len(unlisted) > 0 {
		t.Errorf("files reference the stale helper model %s but are not in %s:\n  %s\n"+
			"Either repoint them at the model compose loads, or list them in %s "+
			"with a reason (and fix them if they are real drift).",
			staleHelperModel, helperModelAllowFile, strings.Join(unlisted, "\n  "),
			helperModelAllowFile)
	}
}