// jarvis-impact is the pre-PR impact checklist: from the branch's diff it
// prints which specs claim the changed files, which shared facts changed and
// the specs that assume them, and repo-wide grep hits for any changed fact
// value or removed identifier / string literal. It always exits 0 — it is a
// checklist for the PR's "## Impact checked" section, not a gate (the drift
// test in ./specs is the gate).
//
//	jarvis-impact [--base origin/main] [--repo DIR]
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"sort"
	"strings"

	yaml "go.yaml.in/yaml/v3"
)

const (
	factsPath = "config/facts.yaml"
	minLen    = 6
	maxHits   = 50
	maxNeedle = 200
)

func main() {
	base := flag.String("base", "origin/main", "ref to diff against")
	repo := flag.String("repo", ".", "repository directory")
	flag.Parse()
	if err := run(os.Stdout, *repo, *base); err != nil {
		fmt.Fprintln(os.Stderr, "jarvis-impact:", err)
	}
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil && out.Len() == 0 {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

type specInfo struct {
	ID        string   `yaml:"id"`
	Binaries  []string `yaml:"binaries"`
	Units     []string `yaml:"units"`
	Docs      []string `yaml:"docs"`
	RestartOn []string `yaml:"restart_on"`
	Assumes   []string `yaml:"assumes"`
	file      string
}

func loadSpecs(dir string) []specInfo {
	files, _ := git(dir, "ls-files", "specs/*.md")
	var out []specInfo
	for _, f := range strings.Fields(files) {
		b, err := os.ReadFile(path.Join(dir, f))
		if err != nil || !bytes.HasPrefix(b, []byte("---\n")) {
			continue
		}
		rest := b[4:]
		end := bytes.Index(rest, []byte("\n---"))
		if end < 0 {
			continue
		}
		var s specInfo
		if yaml.Unmarshal(rest[:end], &s) != nil || s.ID == "" {
			continue
		}
		s.file = f
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// claims reports whether the spec owns changed file f.
func (s specInfo) claims(f string) bool {
	if f == s.file {
		return true
	}
	pats := append([]string{}, s.Binaries...)
	pats = append(pats, s.Docs...)
	pats = append(pats, s.RestartOn...)
	for _, u := range s.Units {
		pats = append(pats, "systemd/"+u)
	}
	for _, p := range pats {
		p = strings.TrimSuffix(p, "/")
		if f == p || strings.HasPrefix(f, p+"/") {
			return true
		}
		if ok, _ := path.Match(p, f); ok {
			return true
		}
	}
	return false
}

// factValues flattens a fact's value (scalar or list) to strings.
func factValues(v any) []string {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		var out []string
		for _, e := range x {
			out = append(out, factValues(e)...)
		}
		return out
	default:
		return []string{fmt.Sprint(x)}
	}
}

func parseFacts(b []byte) map[string][]string {
	var doc struct {
		Facts map[string]struct {
			Value any `yaml:"value"`
		} `yaml:"facts"`
	}
	out := map[string][]string{}
	if yaml.Unmarshal(b, &doc) != nil {
		return out
	}
	for k, f := range doc.Facts {
		out[k] = factValues(f.Value)
	}
	return out
}

var (
	litRe  = regexp.MustCompile(`"([^"\\\n]{6,})"`)
	declRe = regexp.MustCompile(`^\s*(?:func\s+(?:\([^)]*\)\s*)?|type\s+)([A-Za-z_]\w*)`)
)

func skipFile(f string) bool {
	return strings.HasPrefix(f, "notes/") || f == factsPath || strings.HasSuffix(f, ".sum")
}

// removed scans a unified diff and returns the string literals and Go
// declaration names that were removed and do not appear on an added line.
func removed(diff string) []string {
	added := map[string]bool{}
	var cands []string
	file := ""
	for _, l := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(l, "+++ "):
			file = strings.TrimPrefix(strings.TrimPrefix(l, "+++ "), "b/")
		case strings.HasPrefix(l, "--- "):
			if p := strings.TrimPrefix(strings.TrimPrefix(l, "--- "), "a/"); p != "/dev/null" {
				file = p
			}
		case strings.HasPrefix(l, "+"):
			if !skipFile(file) {
				added[l[1:]] = true
			}
		case strings.HasPrefix(l, "-"):
			if skipFile(file) {
				continue
			}
			body := l[1:]
			for _, m := range litRe.FindAllStringSubmatch(body, -1) {
				cands = append(cands, m[1])
			}
			if strings.HasSuffix(file, ".go") {
				if m := declRe.FindStringSubmatch(body); m != nil && len(m[1]) >= minLen {
					cands = append(cands, m[1])
				}
			}
		}
	}
	var addedAll strings.Builder
	for a := range added {
		addedAll.WriteString(a + "\n")
	}
	aa := addedAll.String()
	seen := map[string]bool{}
	var out []string
	for _, c := range cands {
		if seen[c] || strings.Contains(aa, c) {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

func run(w io.Writer, dir, base string) error {
	mb, err := git(dir, "merge-base", base, "HEAD")
	if err != nil {
		return err
	}
	mergeBase := strings.TrimSpace(mb)
	names, err := git(dir, "diff", "--name-only", mergeBase)
	if err != nil {
		return err
	}
	changed := strings.Fields(names)
	fmt.Fprintf(w, "jarvis-impact: %d changed file(s) vs %s\n", len(changed), base)

	specs := loadSpecs(dir)

	fmt.Fprintln(w, "\n== Specs claiming changed files ==")
	n := 0
	for _, s := range specs {
		var hit []string
		for _, f := range changed {
			if s.claims(f) {
				hit = append(hit, f)
			}
		}
		if len(hit) > 0 {
			n++
			fmt.Fprintf(w, "- %s (%s): %s\n", s.ID, s.file, strings.Join(hit, ", "))
		}
	}
	if n == 0 {
		fmt.Fprintln(w, "(none)")
	}

	// Facts whose value changed.
	oldFacts := map[string][]string{}
	if b, err := git(dir, "show", mergeBase+":"+factsPath); err == nil {
		oldFacts = parseFacts([]byte(b))
	}
	newFacts := map[string][]string{}
	if b, err := os.ReadFile(path.Join(dir, factsPath)); err == nil {
		newFacts = parseFacts(b)
	}
	var keys []string
	for k, ov := range oldFacts {
		if nv, ok := newFacts[k]; !ok || strings.Join(nv, "\x00") != strings.Join(ov, "\x00") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	fmt.Fprintln(w, "\n== Changed facts -> specs that assume them ==")
	needles := map[string]bool{}
	for _, k := range keys {
		fmt.Fprintf(w, "- %s: %v -> %v\n", k, oldFacts[k], newFacts[k])
		for _, v := range oldFacts[k] {
			if len(v) >= minLen {
				needles[v] = true
			}
		}
		var as []string
		for _, s := range specs {
			for _, a := range s.Assumes {
				if a == k {
					as = append(as, s.ID)
				}
			}
		}
		if len(as) == 0 {
			as = []string{"(no spec assumes it)"}
		}
		fmt.Fprintf(w, "    assumed by: %s\n", strings.Join(as, ", "))
	}
	if len(keys) == 0 {
		fmt.Fprintln(w, "(none)")
	}

	diff, _ := git(dir, "diff", "-U0", mergeBase)
	for _, r := range removed(diff) {
		needles[r] = true
	}
	var list []string
	for k := range needles {
		list = append(list, k)
	}
	sort.Strings(list)
	if len(list) > maxNeedle {
		list = list[:maxNeedle]
	}

	fmt.Fprintln(w, "\n== Grep hits: old fact values and removed identifiers / literals ==")
	if len(list) == 0 {
		fmt.Fprintln(w, "(nothing removed or changed)")
		return nil
	}
	args := []string{"grep", "-n", "-I", "-F"}
	for _, nd := range list {
		args = append(args, "-e", nd)
	}
	args = append(args, "--", ".", ":(exclude)notes", ":(exclude)go.sum")
	out, _ := git(dir, args...)
	hits := 0
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l == "" {
			continue
		}
		if hits == maxHits {
			fmt.Fprintf(w, "... truncated at %d hits\n", maxHits)
			break
		}
		which := ""
		for _, nd := range list {
			if strings.Contains(l, nd) {
				which = nd
				break
			}
		}
		parts := strings.SplitN(l, ":", 3)
		if len(parts) < 3 {
			continue
		}
		fmt.Fprintf(w, "%s:%s  [%s]\n", parts[0], parts[1], which)
		hits++
	}
	if hits == 0 {
		fmt.Fprintf(w, "(no hits for %d needle(s))\n", len(list))
	}
	return nil
}
