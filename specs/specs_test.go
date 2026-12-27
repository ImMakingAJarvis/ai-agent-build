package specs

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	yaml "go.yaml.in/yaml/v3"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/facts"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugins"
)

// repoRoot is the module root (this package lives in <root>/specs).
const repoRoot = ".."

func mustAll(t *testing.T) []Spec {
	t.Helper()
	all, err := All()
	if err != nil {
		t.Fatalf("parse specs: %v", err)
	}
	if len(all) == 0 {
		t.Fatal("no specs found")
	}
	return all
}

// TestSpecsValid: every spec parses, has its fields and sections, and links
// only to specs that exist.
func TestSpecsValid(t *testing.T) {
	for _, err := range Validate(mustAll(t)) {
		t.Error(err)
	}
}

func composeServices(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, "docker-compose.yml"))
	if err != nil {
		t.Fatalf("read docker-compose.yml: %v", err)
	}
	var d struct {
		Services map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(b, &d); err != nil {
		t.Fatalf("parse docker-compose.yml: %v", err)
	}
	var out []string
	for n := range d.Services {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func listDir(t *testing.T, dir string, keep func(os.DirEntry) bool) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(repoRoot, dir))
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var out []string
	for _, e := range entries {
		if keep(e) {
			out = append(out, e.Name())
		}
	}
	return out
}

// coverage checks both directions: everything that exists is claimed by a
// spec, and everything a spec claims exists.
func coverage(t *testing.T, what string, exist []string, claimed map[string]string) {
	t.Helper()
	have := map[string]bool{}
	for _, x := range exist {
		have[x] = true
		if _, ok := claimed[x]; !ok {
			t.Errorf("%s %q has no spec — add specs/<id>.md (see specs/README.md) or list it in an existing spec", what, x)
		}
	}
	for x, by := range claimed {
		if !have[x] {
			t.Errorf("%s lists %s %q, which does not exist any more — update the spec", by, what, x)
		}
	}
}

// TestEveryComposeServiceHasSpec: a new compose service cannot land without
// a spec, and a removed one cannot leave a stale spec behind.
func TestEveryComposeServiceHasSpec(t *testing.T) {
	claimed := map[string]string{}
	for _, s := range mustAll(t) {
		for _, c := range s.Compose {
			claimed[c] = s.Path
		}
	}
	coverage(t, "compose service", composeServices(t), claimed)
}

// TestEverySystemdUnitHasSpec: same for the host units in systemd/.
func TestEverySystemdUnitHasSpec(t *testing.T) {
	claimed := map[string]string{}
	for _, s := range mustAll(t) {
		for _, u := range s.Units {
			claimed[u] = s.Path
		}
	}
	units := listDir(t, "systemd", func(e os.DirEntry) bool {
		n := e.Name()
		if e.IsDir() {
			return false
		}
		for _, suf := range []string{".service", ".timer", ".mount", ".automount"} {
			if strings.HasSuffix(n, suf) {
				return true
			}
		}
		return false
	})
	coverage(t, "systemd unit", units, claimed)
}

// TestEveryCmdHasSpec: every cmd/<name> package is owned by a spec (as
// "cmd/<name>" in binaries). Script binaries a spec lists must exist too.
func TestEveryCmdHasSpec(t *testing.T) {
	claimed := map[string]string{}
	for _, s := range mustAll(t) {
		for _, b := range s.Binaries {
			if strings.HasPrefix(b, "cmd/") {
				claimed[strings.TrimPrefix(b, "cmd/")] = s.Path
				continue
			}
			if _, err := os.Stat(filepath.Join(repoRoot, b)); err != nil {
				t.Errorf("%s lists binary %q, which does not exist", s.Path, b)
			}
		}
	}
	cmds := listDir(t, "cmd", func(e os.DirEntry) bool { return e.IsDir() })
	coverage(t, "cmd package", cmds, claimed)
}

// TestPluginRegistryCrossCheck is the plugin side of the coverage rule:
// every plugin the registry (internal/plugins.All()) returns is claimed by
// exactly one spec, and every `plugins:` front-matter entry names a
// registered plugin. Importing internal/plugins from the specs test is the
// legal direction — TestPluginsNeverImportSpecs below proves the reverse
// (plugins → specs) never happens; a cycle would fail the build anyway.
func TestPluginRegistryCrossCheck(t *testing.T) {
	claimed := map[string][]string{}
	for _, s := range mustAll(t) {
		for _, p := range s.Plugins {
			claimed[p] = append(claimed[p], s.Path)
		}
	}
	registered := map[string]bool{}
	for _, pl := range plugins.All() {
		id := pl.Manifest().ID
		registered[id] = true
		switch by := claimed[id]; len(by) {
		case 0:
			t.Errorf("plugin %q is registered (internal/plugins) but has no spec — add specs/plugin-%s.md (see specs/README.md)", id, id)
		case 1:
		default:
			t.Errorf("plugin %q is claimed by %d specs (%v) — exactly one", id, len(by), by)
		}
	}
	for p, by := range claimed {
		if !registered[p] {
			t.Errorf("%v claims plugin %q, which internal/plugins.All() does not register — update the spec or the registry", by, p)
		}
	}
}

// TestPluginsNeverImportSpecs guards the import direction the cross-check
// relies on: the specs package (and its tests) may import internal/plugins,
// but nothing under internal/plugins may import the specs package — that
// would be an import cycle. Parsed here so the rule holds even for files
// the test build never links.
func TestPluginsNeverImportSpecs(t *testing.T) {
	const specsImport = "github.com/ImMakingAJarvis/ai-agent-build/specs"
	root := filepath.Join(repoRoot, "internal", "plugins")
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, im := range f.Imports {
			p, err := strconv.Unquote(im.Path.Value)
			if err != nil {
				continue
			}
			if p == specsImport || strings.HasPrefix(p, specsImport+"/") {
				t.Errorf("%s imports %s — internal/plugins must never depend on the specs package (import cycle)", path, specsImport)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal/plugins: %v", err)
	}
}

// TestSpecDocsExist: a spec only points at docs that are in the repo.
func TestSpecDocsExist(t *testing.T) {
	for _, s := range mustAll(t) {
		for _, d := range s.Docs {
			if _, err := os.Stat(filepath.Join(repoRoot, d)); err != nil {
				t.Errorf("%s lists doc %q, which does not exist", s.Path, d)
			}
		}
	}
}

// The checker itself.

const goodSpec = `---
id: demo
name: Demo
summary: a demo service
group: plumbing
kind: container
status: active
compose: [demo]
depends_on:
  - {to: other, why: it calls it}
---
## Purpose
p
## Interfaces
i
## Configuration
c
## Data
d
## Deploy
d
## Verify live
v
## Failure modes
f
`

func TestCheckAcceptsGoodSpec(t *testing.T) {
	s, err := Parse("demo.md", []byte(goodSpec))
	if err != nil {
		t.Fatal(err)
	}
	if errs := Check(s); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
}

func TestCheckRejects(t *testing.T) {
	cases := map[string]string{
		"missing section":  strings.Replace(goodSpec, "## Failure modes\nf\n", "", 1),
		"empty section":    strings.Replace(goodSpec, "## Data\nd\n", "## Data\n\n", 1),
		"unknown group":    strings.Replace(goodSpec, "group: plumbing", "group: nowhere", 1),
		"unknown kind":     strings.Replace(goodSpec, "kind: container", "kind: blob", 1),
		"container no svc": strings.Replace(goodSpec, "compose: [demo]\n", "", 1),
		"edge without why": strings.Replace(goodSpec, "why: it calls it", "why: \"\"", 1),
		"bad health":       strings.Replace(goodSpec, "status: active\n", "status: active\nhealth: ftp://x\n", 1),
		// The probe runs in the dashboard container: localhost there is
		// the dashboard, so a loopback target lies about the service.
		"localhost probe":   strings.Replace(goodSpec, "status: active\n", "status: active\nhealth: tcp://localhost:7443\n", 1),
		"loopback ip probe": strings.Replace(goodSpec, "status: active\n", "status: active\nhealth: http://127.0.0.1:8080/healthz\n", 1),
		"no summary":        strings.Replace(goodSpec, "summary: a demo service\n", "", 1),
		"bad restart":       strings.Replace(goodSpec, "status: active\n", "status: active\nrestart: sometimes\n", 1),
	}
	for name, src := range cases {
		s, err := Parse("demo.md", []byte(src))
		if err != nil {
			t.Fatalf("%s: parse: %v", name, err)
		}
		if len(Check(s)) == 0 {
			t.Errorf("%s: Check accepted a bad spec", name)
		}
	}
	if _, err := Parse("demo.md", []byte("no front matter")); err == nil {
		t.Error("Parse accepted a file without front matter")
	}
	if _, err := Parse("demo.md", []byte(strings.Replace(goodSpec, "name: Demo", "name: Demo\nbogus: 1", 1))); err == nil {
		t.Error("Parse accepted an unknown front matter field")
	}
}

// The lenient read: a spec written by a newer tree carries a front-matter
// field this build does not know. Parse/Load reject it (above); ParseLenient
// and LoadLenient read it anyway, which is what keeps a tool that rebuilds
// itself from the tree — jarvis-deploy-apply — from dead-locking on a spec
// format it has never seen.
func TestLenientReadIgnoresUnknownField(t *testing.T) {
	src := strings.Replace(goodSpec, "name: Demo", "name: Demo\nbogus: 1", 1)
	s, err := ParseLenient("demo.md", []byte(src))
	if err != nil {
		t.Fatalf("ParseLenient: %v", err)
	}
	if s.ID == "" || s.Body == "" {
		t.Errorf("ParseLenient lost the spec: %+v", s)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "demo.md"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	all, err := LoadLenient(os.DirFS(dir))
	if err != nil || len(all) != 1 {
		t.Fatalf("LoadLenient: %v (%d specs)", err, len(all))
	}
	if _, err := Load(os.DirFS(dir)); err == nil {
		t.Error("Load stopped being strict about unknown fields")
	}
}

// The plugin kind: exactly one plugins entry, the file is plugin-<id>.md,
// and depends_on names the host (plugind).
const goodPluginSpec = `---
id: plugin-demo
name: Demo plugin
summary: a demo plugin
group: plugins
kind: plugin
status: active
plugins: [demo]
depends_on:
  - {to: plugind, why: the host that runs it}
---
## Purpose
p
## Interfaces
i
## Configuration
c
## Data
d
## Deploy
d
## Verify live
v
## Failure modes
f
`

func TestCheckPluginKind(t *testing.T) {
	s, err := Parse("plugin-demo.md", []byte(goodPluginSpec))
	if err != nil {
		t.Fatal(err)
	}
	if errs := Check(s); len(errs) != 0 {
		t.Fatalf("a well-formed plugin spec must pass Check: %v", errs)
	}
	cases := map[string]string{
		"two plugin ids": strings.Replace(goodPluginSpec, "plugins: [demo]", "plugins: [demo, other]", 1),
		"no plugin id":   strings.Replace(goodPluginSpec, "plugins: [demo]\n", "", 1),
		"bad plugin id":  strings.Replace(goodPluginSpec, "plugins: [demo]", "plugins: [Demo]", 1),
		"no plugind dep": strings.Replace(goodPluginSpec, "  - {to: plugind, why: the host that runs it}\n", "", 1),
	}
	for name, src := range cases {
		s, err := Parse("plugin-demo.md", []byte(src))
		if err != nil {
			t.Fatalf("%s: parse: %v", name, err)
		}
		if len(Check(s)) == 0 {
			t.Errorf("%s: Check accepted a bad plugin spec", name)
		}
	}
	// The file name must be plugin-<that id>.md: id plugin-other.md
	// carrying plugins: [demo] fails the plugin rule (the generic id
	// rule alone would not catch this shape).
	s, err = Parse("plugin-other.md", []byte(strings.Replace(goodPluginSpec, "id: plugin-demo", "id: plugin-other", 1)))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range Check(s) {
		if strings.Contains(e.Error(), "kind plugin file name must be plugin-demo.md") {
			found = true
		}
	}
	if !found {
		t.Error("a plugin spec whose file is not plugin-<id>.md must fail Check")
	}
}

func TestPluginDoubleClaimFails(t *testing.T) {
	fsys := fstest.MapFS{
		"plugin-a.md": {Data: []byte(strings.Replace(goodPluginSpec, "id: plugin-demo", "id: plugin-a", 1))},
		"plugin-b.md": {Data: []byte(strings.Replace(goodPluginSpec, "id: plugin-demo", "id: plugin-b", 1))},
	}
	all, err := Load(fsys)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range Validate(all) {
		if strings.Contains(e.Error(), `plugin "demo" is claimed by both`) {
			found = true
		}
	}
	if !found {
		t.Error("two specs claiming the same plugin id must fail Validate")
	}
}

func TestDeployHintsParse(t *testing.T) {
	src := strings.Replace(goodSpec, "status: active\n", "status: active\nrestart: manual\nrestart_on: [config/x.yaml, scripts/]\ndeploy_on: [scripts/demo.py]\n", 1)
	s, err := Parse("demo.md", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if errs := Check(s); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if s.Restart != "manual" || len(s.RestartOn) != 2 || len(s.DeployOn) != 1 {
		t.Fatalf("hints not parsed: %+v", s)
	}
}

func TestValidateLinks(t *testing.T) {
	fsys := fstest.MapFS{"demo.md": {Data: []byte(goodSpec)}}
	all, err := Load(fsys)
	if err != nil {
		t.Fatal(err)
	}
	errs := Validate(all)
	found := false
	for _, e := range errs {
		if strings.Contains(e.Error(), `depends_on "other" is not a spec id`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("dangling depends_on not reported: %v", errs)
	}
}

func TestSourceRejectsPaths(t *testing.T) {
	if _, err := Source("../go.mod"); err == nil {
		t.Fatal("Source read outside the specs dir")
	}
}

func TestAssumesUnknownFactFails(t *testing.T) {
	f, err := facts.Parse([]byte("facts:\n  a.b:\n    value: x\n    why: y\n"))
	if err != nil {
		t.Fatal(err)
	}
	ok := Spec{ID: "one", Path: "one.md", Assumes: []string{"a.b"}}
	bad := Spec{ID: "two", Path: "two.md", Assumes: []string{"no.such"}}
	if errs := ValidateWith([]Spec{ok}, f); len(errs) != 0 {
		// Check() problems (missing fields) are expected; only assumes matters.
		for _, e := range errs {
			if strings.Contains(e.Error(), "assumes") {
				t.Errorf("known key rejected: %v", e)
			}
		}
	}
	found := false
	for _, e := range ValidateWith([]Spec{bad}, f) {
		if strings.Contains(e.Error(), `assumes "no.such"`) {
			found = true
		}
	}
	if !found {
		t.Error("an unknown assumes key must fail validation")
	}
	if _, err := Parse("x.md", []byte("---\nid: x\nassumes: [a.b]\n---\n")); err != nil {
		t.Errorf("assumes must parse: %v", err)
	}
}
