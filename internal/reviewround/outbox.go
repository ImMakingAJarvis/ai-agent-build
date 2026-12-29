// Package reviewround reads a reviewer's outbox without applying its
// proposed changes.
package reviewround

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewverdict"
)

const (
	MaxFiles        = 20
	MaxTotalBytes   = 256 << 10
	MaxVerdictBytes = 64 << 10
)

// Outbox is a parsed verdict and the proposed file contents that passed the
// outbox checks. Dropped explains why the proposal was discarded.
type Outbox struct {
	Verdict reviewverdict.Verdict
	Files   map[string][]byte
	Dropped []string
}

// Allowed reports whether path is a changed file or its Go test sibling.
func Allowed(path string, changed []string) bool {
	for _, entry := range changed {
		if path == entry {
			return true
		}
		if strings.HasSuffix(entry, ".go") && path == strings.TrimSuffix(entry, ".go")+"_test.go" {
			return true
		}
	}
	return false
}

func unsafeProposalPath(path string) bool {
	return path == "." || filepath.IsAbs(path) || strings.Contains(path, "..")
}

// ReadOutbox reads verdict.json and the proposed files below dir/files. An
// unusable verdict is an error; an unusable proposal keeps the verdict and
// returns no files, with the reason in Dropped.
func ReadOutbox(dir string, changed []string) (Outbox, error) {
	verdictPath := filepath.Join(dir, "verdict.json")
	info, err := os.Lstat(verdictPath)
	if err != nil {
		return Outbox{}, fmt.Errorf("reviewround: verdict.json is not a regular file")
	}
	if !info.Mode().IsRegular() {
		return Outbox{}, fmt.Errorf("reviewround: verdict.json is not a regular file")
	}
	if info.Size() > MaxVerdictBytes {
		return Outbox{}, fmt.Errorf("reviewround: verdict.json is larger than %d bytes", MaxVerdictBytes)
	}
	data, err := os.ReadFile(verdictPath)
	if err != nil {
		return Outbox{}, fmt.Errorf("reviewround: read verdict.json: %w", err)
	}
	if len(data) > MaxVerdictBytes {
		return Outbox{}, fmt.Errorf("reviewround: verdict.json is larger than %d bytes", MaxVerdictBytes)
	}
	verdict, err := reviewverdict.ParseJSON(data)
	if err != nil {
		return Outbox{}, fmt.Errorf("reviewround: verdict.json: %w", err)
	}

	out := Outbox{Verdict: verdict, Files: make(map[string][]byte)}
	filesDir := filepath.Join(dir, "files")
	filesInfo, err := os.Lstat(filesDir)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		out.Files = nil
		out.Dropped = append(out.Dropped, fmt.Sprintf("files: %v", err))
		return out, nil
	}
	if filesInfo.Mode()&os.ModeSymlink != 0 {
		out.Files = nil
		out.Dropped = append(out.Dropped, "files: symlink")
		return out, nil
	}
	if !filesInfo.IsDir() {
		out.Files = nil
		out.Dropped = append(out.Dropped, "files: not a directory")
		return out, nil
	}

	dropped := false
	var total int64
	drop := func(reason string) {
		dropped = true
		out.Files = nil
		out.Dropped = append(out.Dropped, reason)
	}
	count := 0
	walkErr := filepath.WalkDir(filesDir, func(path string, entry fs.DirEntry, err error) error {
		if dropped {
			return nil
		}
		if err != nil {
			drop(fmt.Sprintf("%s: walk: %v", path, err))
			return nil
		}
		if path == filesDir {
			if entry.Type()&os.ModeSymlink != 0 {
				drop("files: symlink")
			} else if !entry.IsDir() {
				drop("files: not a directory")
			}
			return nil
		}
		rel, relErr := filepath.Rel(filesDir, path)
		if relErr != nil {
			drop(fmt.Sprintf("%s: invalid path: %v", path, relErr))
			return nil
		}
		rel = filepath.ToSlash(rel)
		if entry.Type()&os.ModeSymlink != 0 {
			drop(fmt.Sprintf("%s: symlink", rel))
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			drop(fmt.Sprintf("%s: not a regular file", rel))
			return nil
		}
		if unsafeProposalPath(rel) {
			drop(fmt.Sprintf("%s: unsafe path", rel))
			return nil
		}
		if !Allowed(rel, changed) {
			drop(fmt.Sprintf("%s: not allowed", rel))
			return nil
		}
		count++
		if count > MaxFiles {
			drop(fmt.Sprintf("%s: more than %d files", rel, MaxFiles))
			return nil
		}
		entryInfo, infoErr := entry.Info()
		if infoErr != nil {
			drop(fmt.Sprintf("%s: cannot stat: %v", rel, infoErr))
			return nil
		}
		if entryInfo.Size() < 0 || entryInfo.Size() > int64(MaxTotalBytes)-total {
			drop(fmt.Sprintf("%s: exceeds the total size limit", rel))
			return nil
		}
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			drop(fmt.Sprintf("%s: read: %v", rel, readErr))
			return nil
		}
		if int64(len(content)) > int64(MaxTotalBytes)-total {
			drop(fmt.Sprintf("%s: exceeds the total size limit", rel))
			return nil
		}
		total += int64(len(content))
		out.Files[rel] = content
		return nil
	})
	if walkErr != nil {
		drop(fmt.Sprintf("files: walk: %v", walkErr))
	}
	if dropped {
		out.Files = nil
	}
	return out, nil
}

// ProposalPatch renders a suggestion to read, never applied. It contains
// only files whose new content differs from the original, sorted by path.
func ProposalPatch(original map[string][]byte, files map[string][]byte) []byte {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	var patch bytes.Buffer
	changed := false
	for _, path := range paths {
		content := files[path]
		old, ok := original[path]
		if ok && bytes.Equal(old, content) {
			continue
		}
		changed = true
		patch.WriteString("=== ")
		patch.WriteString(path)
		patch.WriteByte('\n')
		patch.Write(content)
		if len(content) == 0 || content[len(content)-1] != '\n' {
			patch.WriteByte('\n')
		}
	}
	if !changed {
		return nil
	}
	return patch.Bytes()
}
