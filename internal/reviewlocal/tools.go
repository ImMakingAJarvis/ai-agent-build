// The reviewer's tools. Every command is built here from fixed argv, never from a model-written shell string: there is no shell, no HTTP client, no web tool and no credential in this package.
package reviewlocal

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	maxReadLines   = 250
	maxToolBytes   = 14_000
	maxSearchHits  = 60
	maxSearchFile  = 1 << 20
	maxListEntries = 200
)

// GateResult is the result of the worker's Go gate. Step is "test" or "vet"
// when Pass is false.
type GateResult struct {
	Pass bool
	Step string
	Out  string
}

// Runner confines reviewer commands to one pull request worktree. Worktree is
// the only root the model may touch; Base is the diff base (default
// "origin/main"). ReadOnly is bot mode: the write tools are not offered and
// are refused. Gate and Git are the worker's own Go gate and git seams.
type Runner struct {
	Worktree string
	Base     string
	ReadOnly bool
	Gate     func(dir string) GateResult
	Git      func(dir string, args ...string) (string, error)
}

func tool(name, desc string, props map[string]any, required ...string) any {
	return map[string]any{"type": "function", "function": map[string]any{
		"name": name, "description": desc,
		"parameters": map[string]any{"type": "object", "properties": props, "required": required}}}
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func integer(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}
func strs(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

// secretFile matches files that may hold credentials, whatever the checkout.
var secretFile = regexp.MustCompile(`(?i)(^|/)(\.env[^/]*|[^/]*\.(pem|key|p12|pgpass)|id_(rsa|ed25519)[^/]*|\.git)(/|$)`)

func clip(s string) string {
	if len(s) > maxToolBytes {
		return strings.ToValidUTF8(s[:maxToolBytes], "") + "\n... (cut; ask for less)"
	}
	return s
}

// Tools describes the fixed tool set to the model.
func Tools(readOnly bool) []any {
	tools := []any{
		tool("list_dir", "List a directory of the pull request worktree.",
			map[string]any{"path": str("relative to the worktree; \".\" is the root")}, "path"),
		tool("read_file", fmt.Sprintf("Read up to %d lines of a file in the worktree.", maxReadLines),
			map[string]any{"path": str("relative path"), "start": integer("first line, default 1")}, "path"),
		tool("search", "Search file contents with a regular expression. Returns path:line: text.",
			map[string]any{"pattern": str("Go regular expression"), "path": str("directory or file to search, default the whole worktree")}, "pattern"),
		tool("pr_diff", "The pull request's diff against the base branch. path limits it to one file.",
			map[string]any{"path": str("optional file in the worktree")}),
		tool("run_gate", "Run the Go gate in the worktree: go test ./... then go vet ./....", map[string]any{}),
	}
	if !readOnly {
		tools = append(tools,
			tool("write_file", "Write a file in the worktree, replacing it.",
				map[string]any{"path": str("relative path"), "content": str("file contents")}, "path", "content"),
			tool("git_commit", "Commit the worktree's changes on the pull request branch.",
				map[string]any{"message": str("commit message")}, "message"),
		)
	}
	return tools
}

// Call runs a tool; ok is false when name is not one.
func (r *Runner) Call(ctx context.Context, name, args string) (out string, ok bool) {
	var a struct {
		Path, Pattern, Content, Message string
		Start                           int
	}
	if err := json.Unmarshal([]byte(args), &a); err != nil && strings.TrimSpace(args) != "" {
		return "error: the arguments are not valid JSON: " + err.Error(), true
	}
	var err error
	switch name {
	case "list_dir":
		out, err = r.list(a.Path)
	case "read_file":
		out, err = r.read(a.Path, a.Start)
	case "search":
		out, err = r.search(ctx, a.Pattern, a.Path)
	case "pr_diff":
		out, err = r.diff(a.Path)
	case "run_gate":
		out, err = r.gate()
	case "write_file":
		out, err = r.write(a.Path, a.Content)
	case "git_commit":
		out, err = r.commit(a.Message)
	default:
		return "", false
	}
	if err != nil {
		return "error: " + strings.ReplaceAll(err.Error(), r.Worktree+"/", ""), true
	}
	return clip(out), true
}

// cleanToolPath applies the same lexical checks to every tool path. Absolute
// paths are refused rather than reinterpreted as paths in the worktree.
func cleanToolPath(path string) (string, error) {
	raw := strings.TrimSpace(path)
	if filepath.IsAbs(raw) {
		return "", fmt.Errorf("%s is outside the worktree", raw)
	}
	path = filepath.Clean(strings.TrimPrefix(raw, "/"))
	if path == "" {
		path = "."
	}
	if !filepath.IsLocal(path) || secretFile.MatchString(path) {
		return "", fmt.Errorf("%s is outside the worktree", path)
	}
	return path, nil
}

// resolve maps a tool path to a real path inside the worktree.
func (r *Runner) resolve(path string) (string, error) {
	path, err := cleanToolPath(path)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(r.Worktree)
	if err != nil {
		return "", err
	}
	full, err := filepath.EvalSymlinks(filepath.Join(root, path))
	if err != nil {
		return "", fmt.Errorf("%s does not exist", path)
	}
	if rel, err := filepath.Rel(root, full); err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s is outside the worktree", path)
	}
	return full, nil
}

func (r *Runner) list(path string) (string, error) {
	dir, err := r.resolve(path)
	if err != nil {
		return "", err
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for i, e := range ents {
		if i == maxListEntries {
			fmt.Fprintf(&b, "... %d more\n", len(ents)-i)
			break
		}
		name := e.Name()
		if e.IsDir() {
			name += "/"
		}
		b.WriteString(name + "\n")
	}
	return b.String(), nil
}

func (r *Runner) read(path string, start int) (string, error) {
	full, err := r.resolve(path)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(data), "\n")
	start = max(start, 1)
	if start > len(lines) {
		return "", fmt.Errorf("%s has %d lines", path, len(lines))
	}
	end := min(start-1+maxReadLines, len(lines))
	var b strings.Builder
	fmt.Fprintf(&b, "%s, lines %d-%d of %d\n", path, start, end, len(lines))
	for i := start - 1; i < end; i++ {
		fmt.Fprintf(&b, "%d\t%s\n", i+1, lines[i])
	}
	return b.String(), nil
}

func (r *Runner) search(ctx context.Context, pattern, path string) (string, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", err
	}
	if pattern == "" {
		return "", fmt.Errorf("pattern is empty")
	}
	root, err := r.resolve(path)
	if err != nil {
		return "", err
	}
	base, _ := filepath.EvalSymlinks(r.Worktree)
	var b strings.Builder
	hits := 0
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, _ := filepath.Rel(base, p)
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor", "__pycache__", "notes":
				if p != root {
					return fs.SkipDir
				}
			}
			return nil
		}
		if !d.Type().IsRegular() || secretFile.MatchString(rel) {
			return nil
		}
		if fi, err := d.Info(); err != nil || fi.Size() > maxSearchFile {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(nil, maxSearchFile)
		for n := 1; sc.Scan(); n++ {
			line := sc.Text()
			if strings.ContainsRune(line, 0) {
				return nil // binary
			}
			if !re.MatchString(line) {
				continue
			}
			if len(line) > 200 {
				line = strings.ToValidUTF8(line[:200], "") + "..."
			}
			fmt.Fprintf(&b, "%s:%d: %s\n", rel, n, strings.TrimSpace(line))
			if hits++; hits >= maxSearchHits {
				b.WriteString("... more hits; narrow the pattern or the path\n")
				return fs.SkipAll
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if hits == 0 {
		return "no matches", nil
	}
	return b.String(), nil
}

// git runs one fixed git argv in the worktree, using the worker's seam when
// one is supplied.
func (r *Runner) git(args ...string) (string, error) {
	if r.Git != nil {
		return r.Git(r.Worktree, args...)
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Worktree
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, out)
	}
	return string(out), nil
}

func (r *Runner) diff(path string) (string, error) {
	base := r.Base
	if base == "" {
		base = "origin/main"
	}
	args := []string{"diff", base + "...HEAD"}
	if strings.TrimSpace(path) != "" {
		path, err := cleanToolPath(path)
		if err != nil {
			return "", err
		}
		args = append(args, "--", path)
	}
	out, err := r.git(args...)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(out) == "" {
		return "no changes against " + base, nil
	}
	return out, nil
}

func (r *Runner) gate() (string, error) {
	if r.Gate == nil {
		return "", fmt.Errorf("gate is not available")
	}
	g := r.Gate(r.Worktree)
	if g.Pass {
		return "gate passed\n" + g.Out, nil
	}
	return fmt.Sprintf("gate failed at step %s\n%s", g.Step, g.Out), nil
}

func (r *Runner) write(path, content string) (string, error) {
	if r.ReadOnly {
		return "", errors.New("this review is read-only; you cannot change files")
	}
	path, err := cleanToolPath(path)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(r.Worktree)
	if err != nil {
		return "", err
	}
	full := filepath.Join(root, path)
	dir := filepath.Dir(full)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(root, realDir); err != nil || !filepath.IsLocal(rel) || realDir != filepath.Dir(full) {
		return "", fmt.Errorf("%s is outside the worktree", path)
	}
	// Do not follow a final-component symlink outside the worktree.
	if info, err := os.Lstat(full); err == nil && info.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(full)
		if err != nil {
			return "", fmt.Errorf("%s is outside the worktree", path)
		}
		if rel, err := filepath.Rel(root, resolved); err != nil || !filepath.IsLocal(rel) || filepath.Dir(resolved) != realDir {
			return "", fmt.Errorf("%s is outside the worktree", path)
		}
		full = resolved
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("wrote %s (%d bytes)", path, len(content)), nil
}

func (r *Runner) commit(message string) (string, error) {
	if r.ReadOnly {
		return "", errors.New("this review is read-only; you cannot change files")
	}
	if strings.TrimSpace(message) == "" {
		return "", errors.New("a commit message is required")
	}
	branch, err := r.git("rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	b := strings.TrimSpace(branch)
	if b == "main" || b == "HEAD" {
		return "", fmt.Errorf("refused: the reviewer may only commit on the pull request branch, not on %s", b)
	}
	if _, err := r.git("add", "-A"); err != nil {
		return "", err
	}
	out, err := r.git("commit", "-m", message)
	if err != nil {
		return "", err
	}
	return out, nil
}
