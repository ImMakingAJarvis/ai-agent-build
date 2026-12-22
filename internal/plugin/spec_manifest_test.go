package plugin_test

// rvb-8: the spec is the plugin's contract, and the manifest is the
// contract's machine-readable half — so the two must not drift. This
// test (external package: it reads the registry, which imports
// internal/plugin) checks that every Listens pattern and every setting
// key of the review-bot manifest appears in specs/plugin-review-bot.md.
// A renamed setting or a new listen key that the spec does not mention
// fails here, not in production.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugins"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugins/reviewbot"
)

// repoRootFrom walks up from the test's directory to the module root.
func repoRootFrom(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no go.mod above %s", dir)
		}
		dir = parent
	}
}

// checkManifestInSpec asserts that every Listens pattern and every
// setting key of m appears verbatim in the spec file at specPath.
func checkManifestInSpec(t *testing.T, m plugin.Manifest, specPath string) {
	t.Helper()
	b, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read %s: %v", specPath, err)
	}
	spec := string(b)
	for _, pattern := range m.Listens {
		if !strings.Contains(spec, pattern) {
			t.Errorf("%s: manifest listens on %q but the spec never mentions it", specPath, pattern)
		}
	}
	for _, f := range m.Settings {
		if !strings.Contains(spec, f.Key) {
			t.Errorf("%s: manifest declares setting %q but the spec never mentions it", specPath, f.Key)
		}
	}
}

// TestReviewBotSpecCoversManifest is the rvb-8 check: the review-bot
// plugin's spec names every event it listens on and every setting it
// declares.
func TestReviewBotSpecCoversManifest(t *testing.T) {
	root := repoRootFrom(t)
	specPath := filepath.Join(root, "specs", "plugin-"+reviewbot.ID+".md")
	if _, err := os.Stat(specPath); err != nil {
		t.Fatalf("the review-bot plugin has no spec: %v", err)
	}
	var found plugin.Plugin
	for _, p := range plugins.All() {
		if p.Manifest().ID == reviewbot.ID {
			found = p
			break
		}
	}
	if found == nil {
		t.Fatalf("plugin %q is not in the registry", reviewbot.ID)
	}
	m := found.Manifest()
	if err := plugin.ValidateManifest(m); err != nil {
		t.Fatalf("manifest does not validate: %v", err)
	}
	checkManifestInSpec(t, m, specPath)
}

// TestEveryPluginSpecCoversItsManifest generalises the check: any
// registered plugin that has a specs/plugin-<id>.md must keep it in
// step with its manifest. A plugin without a spec is skipped here (the
// specs package does not require one); review-bot is covered above and
// must have its spec.
func TestEveryPluginSpecCoversItsManifest(t *testing.T) {
	root := repoRootFrom(t)
	checked := 0
	for _, p := range plugins.All() {
		m := p.Manifest()
		specPath := filepath.Join(root, "specs", "plugin-"+m.ID+".md")
		if _, err := os.Stat(specPath); err != nil {
			continue
		}
		checked++
		checkManifestInSpec(t, m, specPath)
	}
	if checked == 0 {
		t.Error("no plugin spec was found — the check ran against nothing")
	}
}