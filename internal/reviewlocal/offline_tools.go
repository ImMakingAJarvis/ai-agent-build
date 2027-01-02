package reviewlocal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// offlineTool describes one OpenAI function tool. The parameters are kept
// as string properties because Call decodes tool arguments that way.
func offlineTool(name, description string, properties map[string]any, required ...string) any {
	parameters := map[string]any{
		"type":       "object",
		"properties": properties,
	}
	if len(required) > 0 {
		parameters["required"] = required
	}
	return map[string]any{"type": "function", "function": map[string]any{
		"name":        name,
		"description": description,
		"parameters":  parameters,
	}}
}

func offlineString(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

// Tools returns the fixed offline reviewer tool set. git_commit and run_gate
// are not offered on this path: the offline reviewer has no shell, gate or
// commit operation.
func (o Offline) Tools() []any {
	return []any{
		offlineTool("read_file", "Read a file from the inbox tree, up to 64 KB.",
			map[string]any{"path": offlineString("path relative to the inbox tree")}, "path"),
		offlineTool("list_dir", "List a directory in the inbox tree.",
			map[string]any{"path": offlineString("directory relative to the inbox tree; empty means the root")}, "path"),
		offlineTool("search", "Search the inbox tree with a regular expression.",
			map[string]any{
				"pattern": offlineString("regular expression"),
				"path":    offlineString("optional file or directory relative to the inbox tree"),
			}, "pattern"),
		offlineTool("pr_diff", "Read the pull request change patch.", map[string]any{}),
		offlineTool("write_file", "Write a changed file into the outbox copy.",
			map[string]any{
				"path":    offlineString("repo-relative path listed in the bundle"),
				"content": offlineString("file contents"),
			}, "path", "content"),
		offlineTool("write_verdict", "Save the review verdict in the outbox.",
			map[string]any{
				"verdict":  offlineString("approve, changes_requested or comment"),
				"summary":  offlineString("summary for the PR author"),
				"comments": offlineString("JSON array of path, line, body and severity fields"),
			}, "verdict", "summary", "comments"),
	}
}

// offlineComment is the local verdict comment shape. ID and Severity are
// assigned by the offline writer, just as they are by reviewverdict's JSON
// normalization.
type offlineComment struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Body     string `json:"body"`
	Severity string `json:"severity"`
}

type offlineVerdict struct {
	Verdict  string           `json:"verdict"`
	Summary  string           `json:"summary"`
	Comments []offlineComment `json:"comments"`
}

var errOfflineSeverity = errors.New("reviewlocal: severity must be blocker or minor")
var errOfflineSearchDone = errors.New("offline search: match limit reached")

// decodeOfflineArgs decodes the normal string-valued argument object. A
// native comments array is also accepted for write_verdict; its raw JSON is
// passed to the verdict decoder unchanged.
func decodeOfflineArgs(name, args string) (map[string]string, error) {
	if strings.TrimSpace(args) == "" {
		return map[string]string{}, nil
	}
	var a map[string]string
	err := json.Unmarshal([]byte(args), &a)
	if err == nil {
		return a, nil
	}
	if name == "write_verdict" {
		var native struct {
			Verdict  string          `json:"verdict"`
			Summary  string          `json:"summary"`
			Comments json.RawMessage `json:"comments"`
		}
		if nativeErr := json.Unmarshal([]byte(args), &native); nativeErr == nil {
			return map[string]string{
				"verdict":  native.Verdict,
				"summary":  native.Summary,
				"comments": string(native.Comments),
			}, nil
		}
	}
	return nil, fmt.Errorf("reviewlocal: arguments must be a JSON object of strings: %w", err)
}

// Call decodes a tool's arguments as a map of strings and dispatches one of
// the six fixed tools. Validation failures for writes are returned as text so
// the model can correct the call; unknown tools and malformed arguments are
// Go errors.
func (o Offline) Call(name, args string) (string, error) {
	switch name {
	case "read_file", "list_dir", "search", "pr_diff", "write_file", "write_verdict":
	default:
		return "", fmt.Errorf("reviewlocal: no such tool: %s", name)
	}

	a, err := decodeOfflineArgs(name, args)
	if err != nil {
		return "", err
	}

	switch name {
	case "read_file":
		return o.offlineRead(a)
	case "list_dir":
		return o.offlineList(a)
	case "search":
		return o.offlineSearch(a)
	case "pr_diff":
		return o.offlineDiff()
	case "write_file":
		return o.offlineWrite(a)
	case "write_verdict":
		return o.offlineWriteVerdict(a)
	default:
		return "", fmt.Errorf("reviewlocal: no such tool: %s", name)
	}
}

// cutOffline cuts data at limit bytes and appends marker as a new line.
func cutOffline(data []byte, limit int, marker string) string {
	if len(data) > limit {
		data = append(data[:limit:limit], []byte("\n"+marker)...)
	}
	return string(data)
}

func (o Offline) offlineRead(a map[string]string) (string, error) {
	path, ok := a["path"]
	if !ok {
		return "", fmt.Errorf("reviewlocal: read_file requires path")
	}
	full, err := o.tree(path)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	return cutOffline(data, offlineReadLimit, "[truncated at 64 KB]"), nil
}

func (o Offline) offlineList(a map[string]string) (string, error) {
	path, ok := a["path"]
	if !ok {
		return "", fmt.Errorf("reviewlocal: list_dir requires path")
	}
	full, err := o.tree(path)
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(full)
	if err != nil {
		return "", err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	if len(entries) > offlineListEntries {
		entries = entries[:offlineListEntries]
	}
	var out strings.Builder
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			name += "/"
		}
		out.WriteString(name)
		out.WriteByte('\n')
	}
	return out.String(), nil
}

func (o Offline) offlineSearch(a map[string]string) (string, error) {
	pattern, ok := a["pattern"]
	if !ok {
		return "", fmt.Errorf("reviewlocal: search requires pattern")
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return err.Error(), nil
	}
	full, err := o.tree(a["path"])
	if err != nil {
		return "", err
	}

	var matches []string
	root := filepath.Join(o.Inbox, "tree")
	err = filepath.WalkDir(full, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		// Do not follow symlinks or other non-regular entries out of the bundle.
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Size() > offlineSearchFileSize {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for lineNumber, line := range strings.Split(string(data), "\n") {
			if !re.MatchString(line) {
				continue
			}
			matches = append(matches, fmt.Sprintf("%s:%d: %s", filepath.ToSlash(rel), lineNumber+1, line))
			if len(matches) == offlineSearchMatches {
				return errOfflineSearchDone
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errOfflineSearchDone) {
		return "", err
	}
	return strings.Join(matches, "\n"), nil
}

func (o Offline) offlineDiff() (string, error) {
	data, err := os.ReadFile(filepath.Join(o.Inbox, "change.patch"))
	if err != nil {
		return "", err
	}
	return cutOffline(data, offlinePatchLimit, "[truncated at 200 KB]"), nil
}

// countOutboxFiles counts regular files below the outbox files directory.
func (o Offline) countOutboxFiles() (int, error) {
	root := filepath.Join(o.Outbox, "files")
	if _, err := os.Stat(root); err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	count := 0
	err := filepath.WalkDir(root, func(_ string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type().IsRegular() {
			count++
		}
		return nil
	})
	return count, err
}

// writeOfflineAtomic replaces path through a temporary file in scratchDir.
// The scratch directory is outside the outbox files tree, so a concurrent
// outbox read cannot mistake a partial temporary file for a proposed file.
// The destination is unchanged until the complete temporary file is renamed.
func writeOfflineAtomic(scratchDir, path string, data []byte) error {
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(scratchDir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename

	n, err := tmp.Write(data)
	if err != nil {
		tmp.Close()
		return err
	}
	if n != len(data) {
		tmp.Close()
		return fmt.Errorf("reviewlocal: short write to %s", path)
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func (o Offline) offlineWrite(a map[string]string) (string, error) {
	path, ok := a["path"]
	if !ok {
		return "", fmt.Errorf("reviewlocal: write_file requires path")
	}
	content, ok := a["content"]
	if !ok {
		return "", fmt.Errorf("reviewlocal: write_file requires content")
	}
	full, err := o.outFile(path)
	if err != nil {
		return err.Error(), nil
	}
	if len(content) > offlineWriteLimit {
		return "reviewlocal: content exceeds 256 KB", nil
	}
	count, err := o.countOutboxFiles()
	if err != nil {
		return "", err
	}
	if count >= offlineMaxFiles {
		return "reviewlocal: outbox already has 20 files", nil
	}
	if err := writeOfflineAtomic(o.Outbox, full, []byte(content)); err != nil {
		return "", err
	}
	return "wrote " + path, nil
}

// normalizeOfflineComments drops malformed comments, supplies the default
// minor severity and numbers the retained comments F1..Fn in input order.
func normalizeOfflineComments(input []offlineComment) ([]offlineComment, error) {
	comments := make([]offlineComment, 0, len(input))
	for _, comment := range input {
		if comment.Path == "" || comment.Line < 1 || strings.TrimSpace(comment.Body) == "" {
			continue
		}
		if comment.Severity == "" {
			comment.Severity = "minor"
		}
		if comment.Severity != "blocker" && comment.Severity != "minor" {
			return nil, errOfflineSeverity
		}
		comment.ID = fmt.Sprintf("F%d", len(comments)+1)
		comments = append(comments, comment)
	}
	return comments, nil
}

func (o Offline) offlineWriteVerdict(a map[string]string) (string, error) {
	verdict, ok := a["verdict"]
	if !ok {
		return "", fmt.Errorf("reviewlocal: write_verdict requires verdict")
	}
	summary, ok := a["summary"]
	if !ok {
		return "", fmt.Errorf("reviewlocal: write_verdict requires summary")
	}
	rawComments := a["comments"]

	var input []offlineComment
	if rawComments != "" {
		if err := json.Unmarshal([]byte(rawComments), &input); err != nil {
			return "", fmt.Errorf("reviewlocal: comments must be a JSON array: %w", err)
		}
	}
	comments, err := normalizeOfflineComments(input)
	if errors.Is(err, errOfflineSeverity) {
		return err.Error(), nil
	}
	if err != nil {
		return "", err
	}

	switch verdict {
	case "approve", "changes_requested", "comment":
	default:
		return "", fmt.Errorf("reviewlocal: verdict must be approve, changes_requested or comment")
	}
	if verdict == "changes_requested" {
		hasBlocker := false
		for _, comment := range comments {
			if comment.Severity == "blocker" {
				hasBlocker = true
				break
			}
		}
		if !hasBlocker {
			return "changes_requested needs at least one blocker; use comment, or mark the finding blocker", nil
		}
	}

	value := offlineVerdict{Verdict: verdict, Summary: summary, Comments: comments}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	if err := writeOfflineAtomic(o.Outbox, filepath.Join(o.Outbox, "verdict.json"), data); err != nil {
		return "", err
	}
	return "verdict saved", nil
}
