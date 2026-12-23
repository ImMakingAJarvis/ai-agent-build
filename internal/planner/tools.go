package planner

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/kanban"
)

// The planner's read tools. Every one of them only reads: there is no tool
// that edits a file, runs a command, or reaches git, GitHub or Docker, and
// the container mounts the repository read-only.

const (
	maxReadLines   = 250
	maxToolBytes   = 14_000
	maxSearchHits  = 60
	maxSearchFile  = 1 << 20
	maxListEntries = 200
)

// Reader answers the read tools.
type Reader struct {
	Repo   string // read-only checkout
	Jobs   *agentjob.Store
	Kanban *kanban.Store
	Redact func(string) string // hides secret values in job errors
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

// ReadTools describes the read tools to the model.
func ReadTools() []any {
	return []any{
		tool("list_dir", "List a directory of the repository.", map[string]any{"path": str("relative to the root; \".\" is the root")}, "path"),
		tool("read_file", fmt.Sprintf("Read up to %d lines of a repository file.", maxReadLines),
			map[string]any{"path": str("relative path"), "start": integer("first line, default 1")}, "path"),
		tool("search", "Search file contents with a regular expression. Returns path:line: text.",
			map[string]any{"pattern": str("Go regular expression"), "path": str("directory or file to search, default the whole repository")}, "pattern"),
		tool("kanban", "Read the kanban board. No argument lists the tasks; an id shows one task and its comments.",
			map[string]any{"id": str("task id or its first 8 characters")}),
		tool("job_failures", "List past jobs that failed, newest first, with their error.",
			map[string]any{"match": str("only jobs whose id, title or error contains this")}),
	}
}

// Call runs a read tool; ok is false when name is not one.
func (r *Reader) Call(ctx context.Context, name, args string) (out string, ok bool) {
	var a struct {
		Path, Pattern, ID, Match string
		Start                    int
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
	case "kanban":
		out, err = r.board(a.ID)
	case "job_failures":
		out, err = r.failures(a.Match)
	default:
		return "", false
	}
	if err != nil {
		return "error: " + strings.ReplaceAll(err.Error(), r.Repo+"/", ""), true
	}
	return clip(out), true
}

func clip(s string) string {
	if len(s) > maxToolBytes {
		return strings.ToValidUTF8(s[:maxToolBytes], "") + "\n... (cut; ask for less)"
	}
	return s
}

// secretFile matches files that may hold credentials, whatever the checkout.
var secretFile = regexp.MustCompile(`(?i)(^|/)(\.env[^/]*|[^/]*\.(pem|key|p12|pgpass)|id_(rsa|ed25519)[^/]*|\.git)(/|$)`)

// resolve maps a tool path to a real path inside the repository.
func (r *Reader) resolve(path string) (string, error) {
	path = filepath.Clean(strings.TrimPrefix(strings.TrimSpace(path), "/"))
	if path == "" {
		path = "."
	}
	if !filepath.IsLocal(path) || secretFile.MatchString(path) {
		return "", fmt.Errorf("%s is outside what you may read", path)
	}
	root, err := filepath.EvalSymlinks(r.Repo)
	if err != nil {
		return "", err
	}
	full, err := filepath.EvalSymlinks(filepath.Join(root, path))
	if err != nil {
		return "", fmt.Errorf("%s does not exist", path)
	}
	if rel, err := filepath.Rel(root, full); err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s is outside what you may read", path)
	}
	return full, nil
}

func (r *Reader) list(path string) (string, error) {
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

func (r *Reader) read(path string, start int) (string, error) {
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

func (r *Reader) search(ctx context.Context, pattern, path string) (string, error) {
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
	base, _ := filepath.EvalSymlinks(r.Repo)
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

func (r *Reader) board(id string) (string, error) {
	if r.Kanban == nil {
		return "", fmt.Errorf("the board is not available")
	}
	tasks, err := r.Kanban.ListTasks()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, t := range tasks {
		if id == "" {
			fmt.Fprintf(&b, "%.8s [%s] %s\n", t.ID, t.Status, t.Title)
			continue
		}
		if !strings.HasPrefix(t.ID, id) {
			continue
		}
		fmt.Fprintf(&b, "%s [%s] %s\n\n%s\n", t.ID, t.Status, t.Title, t.Content)
		comments, err := r.Kanban.ListComments(t.ID)
		if err != nil {
			return "", err
		}
		for _, c := range comments {
			fmt.Fprintf(&b, "\n%s: %s\n", c.Author, c.Body)
		}
		return b.String(), nil
	}
	if id != "" {
		return "", fmt.Errorf("no task %s", id)
	}
	return b.String(), nil
}

func (r *Reader) failures(match string) (string, error) {
	if r.Jobs == nil {
		return "", fmt.Errorf("the job store is not available")
	}
	jobs, err := r.Jobs.List()
	if err != nil {
		return "", err
	}
	match = strings.ToLower(match)
	var failed []agentjob.Job
	for _, j := range jobs {
		if j.Status == agentjob.Failed && strings.Contains(strings.ToLower(j.ID+" "+j.Title+" "+j.Error), match) {
			failed = append(failed, j)
		}
	}
	if len(failed) == 0 {
		return "no failed jobs match", nil
	}
	sort.Slice(failed, func(a, b int) bool { return failed[a].CreatedAt.After(failed[b].CreatedAt) })
	var b strings.Builder
	for i, j := range failed {
		if i == 15 {
			fmt.Fprintf(&b, "... %d more\n", len(failed)-i)
			break
		}
		e := strings.Join(strings.Fields(j.Error), " ")
		if len(e) > 400 {
			e = strings.ToValidUTF8(e[:400], "") + "..."
		}
		fmt.Fprintf(&b, "%s (%s): %s\n  %s\n", j.ID, j.CreatedAt.Format("2006-01-02"), j.Title, e)
	}
	out := b.String()
	if r.Redact != nil {
		out = r.Redact(out)
	}
	return out, nil
}
