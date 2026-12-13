package specs

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/facts"
)

// Drift checks for config/facts.yaml (specs/facts.md). Check 1 (every
// `assumes` key exists) lives in Validate; checks 2-4 are here. Today's hits
// are listed in config/facts-drift-allow.txt so the test passes on landing;
// any NEW hit fails. fc-5 empties the list.

const driftAllowFile = "config/facts-drift-allow.txt"

const minLiteral = 6

// repoRootOverride lets the self-test point the scan at a temp dir.
var repoRootOverride string

func rootDir() string {
	if repoRootOverride != "" {
		return repoRootOverride
	}
	return repoRoot
}

var literalExts = map[string]bool{".go": true, ".yaml": true, ".yml": true, ".md": true, ".sh": true}

// trackedFiles returns `git ls-files` (repo-relative, slash paths), minus
// vendor/, .git and anything that is not a regular text file.
func trackedFiles(t *testing.T) []string {
	t.Helper()
	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("git ls-files unavailable: %v", err)
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f == "" || strings.HasPrefix(f, "vendor/") || strings.HasPrefix(f, ".git/") || strings.Contains(f, "/vendor/") {
			continue
		}
		if st, err := os.Lstat(filepath.Join(rootDir(), f)); err != nil || !st.Mode().IsRegular() {
			continue
		}
		files = append(files, f)
	}
	return files
}

// readText returns the file's content, or ok=false for a binary file.
func readText(path string) ([]byte, bool) {
	b, err := os.ReadFile(filepath.Join(rootDir(), path))
	if err != nil || bytes.IndexByte(b, 0) >= 0 {
		return nil, false
	}
	return b, true
}

// driftAllow reads the per-hit allowlist. The file is gone once fc-5 emptied
// it — every exemption now lives in config/facts.yaml (`allow:` globs and
// `literal: false`) — so an absent file means an empty allowlist, not an
// error. A file that comes back is a regression the test reports.
func driftAllow(t *testing.T) map[string]bool {
	t.Helper()
	f, err := os.Open(filepath.Join(repoRoot, driftAllowFile))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]bool{}
	}
	if err != nil {
		t.Fatalf("read %s: %v", driftAllowFile, err)
	}
	defer f.Close()
	allow := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		allow[l] = true
	}
	t.Errorf("%s is back: exemptions belong in config/facts.yaml (`allow:` globs, `literal: false`), not in a per-hit list", driftAllowFile)
	return allow
}

// factValues returns key -> literal values (≥ minLiteral chars) of each fact.
// Facts marked `literal: false` are skipped: their value is not grep-worthy.
func factValues(f *facts.File) map[string][]string {
	m := map[string][]string{}
	for k, fact := range f.Facts {
		if !fact.ChecksLiteral() {
			continue
		}
		for _, v := range f.List(k) {
			if len(v) >= minLiteral {
				m[k] = append(m[k], v)
			}
		}
	}
	return m
}

type driftHit struct{ file, fact, where string }

func (h driftHit) key() string { return h.file + ":" + h.fact }

// scanDrift finds checks 2 and 3 hits over the tracked files.
func scanDrift(t *testing.T, f *facts.File, files []string, specs []Spec) []driftHit {
	t.Helper()
	assumed := map[string]map[string]bool{} // spec path -> assumed keys
	for _, s := range specs {
		assumed["specs/"+s.Path] = map[string]bool{}
		for _, k := range s.Assumes {
			assumed["specs/"+s.Path][k] = true
		}
	}
	values := factValues(f)
	var hits []driftHit
	for _, file := range files {
		if file == driftAllowFile || f.Allowed(file) {
			continue
		}
		b, ok := readText(file)
		if !ok {
			continue
		}
		lines := strings.Split(string(b), "\n")
		find := func(val string) string {
			var at []string
			for i, l := range lines {
				if strings.Contains(l, val) {
					at = append(at, fmt.Sprint(i+1))
				}
			}
			if len(at) == 0 {
				return ""
			}
			return file + ":" + strings.Join(at, ",")
		}
		// 2: retired values anywhere.
		for _, r := range f.Retired() {
			if r.Value == "" {
				continue
			}
			if w := find(r.Value); w != "" {
				hits = append(hits, driftHit{file, "retired:" + r.Value, w})
			}
		}
		// 3: a fact value spelled literally in code, config, docs, prompts.
		ext := strings.ToLower(filepath.Ext(file))
		if !literalExts[ext] && !strings.HasPrefix(file, "prompts/") {
			continue
		}
		for key, vals := range values {
			if assumed[file][key] {
				continue
			}
			for _, v := range vals {
				if w := find(v); w != "" {
					hits = append(hits, driftHit{file, key, w})
					break
				}
			}
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].key() < hits[j].key() })
	return hits
}

// TestFactsDriftLiterals: checks 2 and 3. A retired value in an active file,
// or a fact's value spelled out where the file's spec does not assume it, is
// a failure unless it is on the shrink-only allowlist.
func TestFactsDriftLiterals(t *testing.T) {
	f := facts.Default()
	hits := scanDrift(t, f, trackedFiles(t), mustAll(t))
	allow := driftAllow(t)
	seen := map[string]bool{}
	for _, h := range hits {
		seen[h.key()] = true
		if allow[h.key()] {
			continue
		}
		if strings.HasPrefix(h.fact, "retired:") {
			t.Errorf("%s spells the retired value %q — replace it with the current value, e.g. read facts.Get(\"brain.model\") (config/facts.yaml `retired:`), or delete the line", h.where, strings.TrimPrefix(h.fact, "retired:"))
			continue
		}
		t.Errorf("%s spells the value of fact %s — read facts.Get(%q) or add %s to the `assumes` of the spec that owns this file (specs/<id>.md)", h.where, h.fact, h.fact, h.fact)
	}
	// The allowlist only shrinks: an entry with no hit is stale.
	for k := range allow {
		if !seen[k] {
			t.Errorf("%s: %q no longer has a hit — delete that line (the list only shrinks)", driftAllowFile, k)
		}
	}
}

var factsCall = regexp.MustCompile(`facts\.(?:Get|Int|List)\("([^"]+)"\)|\.(?:Get|Int|List)\("([a-z_]+\.[a-z_]+)"\)`)

// owners returns the specs that own a Go file: cmd/<x>/ is owned by the spec
// listing cmd/<x> in binaries; any other package dir by a spec that names it
// (internal/<pkg>) in its binaries, docs, restart_on or body.
func owners(file string, specs []Spec) []Spec {
	dir := filepath.ToSlash(filepath.Dir(file))
	var out []Spec
	for _, s := range specs {
		hit := false
		for _, b := range append(append([]string{}, s.Binaries...), s.RestartOn...) {
			if strings.TrimSuffix(b, "/") == dir || strings.HasPrefix(dir, strings.TrimSuffix(b, "/")+"/") {
				hit = true
			}
		}
		if !hit && !strings.HasPrefix(dir, "cmd/") && strings.Contains(s.Body, dir) {
			hit = true
		}
		if hit {
			out = append(out, s)
		}
	}
	return out
}

// TestFactsGetNeedsAssumes: check 4. A package that reads facts must belong
// to a spec that lists the key in `assumes`.
func TestFactsGetNeedsAssumes(t *testing.T) {
	specs := mustAll(t)
	for _, file := range trackedFiles(t) {
		if !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") || strings.HasPrefix(file, "internal/facts/") {
			continue
		}
		b, ok := readText(file)
		if !ok || !bytes.Contains(b, []byte("internal/facts")) {
			continue
		}
		for _, m := range factsCall.FindAllSubmatch(b, -1) {
			key := string(m[1])
			if key == "" {
				key = string(m[2])
			}
			ok := false
			own := owners(file, specs)
			for _, s := range own {
				if contains(s.Assumes, key) {
					ok = true
				}
			}
			if !ok {
				t.Errorf("%s reads fact %q but no spec that owns %s lists it — add %s to `assumes:` in specs/<id>.md (cmd/<x> is owned by the spec naming it in `binaries`; a library package by a spec that names its path)", file, key, filepath.Dir(file), key)
			}
		}
	}
}

// TestDriftScanFlagsNewLiteral: the scan itself catches a retired value and
// a fact value in an unassuming file, and lets an assuming spec and the
// allow globs through.
func TestDriftScanFlagsNewLiteral(t *testing.T) {
	f, err := facts.Parse([]byte(`
facts:
  brain.model: {value: alpha-model-1}
retired:
  - {value: old-model-9, was: brain.model, since: 2026-01-01}
allow: [notes/**]
`))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(p, s string) {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, p), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.go", "x := \"alpha-model-1\"\n")
	write("b.md", "was old-model-9\n")
	write("notes/c.md", "alpha-model-1 old-model-9\n")
	write("specs/s.md", "alpha-model-1\n")
	old := repoRootOverride
	repoRootOverride = dir
	defer func() { repoRootOverride = old }()
	hits := scanDrift(t, f, []string{"a.go", "b.md", "notes/c.md", "specs/s.md"}, []Spec{{Path: "s.md", Assumes: []string{"brain.model"}}})
	var got []string
	for _, h := range hits {
		got = append(got, h.key())
	}
	want := "a.go:brain.model,b.md:retired:old-model-9"
	if strings.Join(got, ",") != want {
		t.Errorf("hits = %v, want %s", got, want)
	}
}
