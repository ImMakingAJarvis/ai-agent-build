// Package instructions assembles the instruction text a root task
// starts with (card ELR-130, M4.9a): the configured instruction files
// in order, then the CLAUDE.md and AGENTS.md of the task's working
// directory if present. Each file becomes a "## <path>" block; a file
// over 64 KiB is cut at the limit and marked; the assembled text goes
// through the redactor before it is returned.
package instructions

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/redact"
)

// maxFileBytes is the per-file size limit: a file larger than it is
// cut at exactly maxFileBytes and gets cutMarker appended.
const maxFileBytes = 64 << 10

// cutMarker is the line appended to a file that was cut.
const cutMarker = "[cut: file larger than 64 KiB]"

// Load reads the instruction files and assembles their text.
//
// The files in files are read in order; a listed file that cannot be
// read is an error naming it — unless it is repo-relative and the task's
// working directory has it, in which case the workdir copy is read (the
// cutover: the deploy's repo checkout may sit on a branch without the
// file, the task worktrees do not). After them, CLAUDE.md and AGENTS.md in
// workdir are read if present (absence is not an error). A file that
// was already read is skipped — the comparison runs on the path after
// filepath.EvalSymlinks, so a symlinked duplicate loads once. Each file
// contributes one block, "## <path>\n<text>"; the blocks are joined
// with a blank line. A file larger than maxFileBytes is cut to
// maxFileBytes and the cutMarker line is appended. The assembled text
// is passed through r.Apply before it is returned (a nil r is a no-op).
func Load(files []string, workdir string, r *redact.Redactor) (string, error) {
	seen := map[string]bool{}
	var blocks []string
	add := func(p string, required bool) error {
		if p == "" {
			return nil
		}
		resolved, err := filepath.EvalSymlinks(p)
		if err != nil {
			if required {
				return fmt.Errorf("instructions: %s: %w", p, err)
			}
			return nil // a workdir file that is not there is not an error
		}
		if seen[resolved] {
			return nil
		}
		seen[resolved] = true
		b, err := os.ReadFile(resolved)
		if err != nil {
			if required {
				return fmt.Errorf("instructions: %s: %w", p, err)
			}
			return nil
		}
		if len(b) > maxFileBytes {
			b = append(b[:maxFileBytes:maxFileBytes], []byte("\n"+cutMarker)...)
		}
		blocks = append(blocks, "## "+p+"\n"+string(b))
		return nil
	}
	for _, f := range files {
		if err := add(f, true); err != nil {
			// Cutover fallback: a listed file may be repo-relative
			// (docs/agent-loop.md). The LOOPD_REPO checkout the deploy
			// points at can sit on a feature branch that lacks it, while
			// every task's worktree — cut from the base ref — has it.
			// Try the path relative to the task's working directory
			// before failing; an absolute path that is not there stays
			// an error.
			if !filepath.IsAbs(f) {
				if err2 := add(filepath.Join(workdir, f), true); err2 != nil {
					return "", err
				}
				continue
			}
			return "", err
		}
	}
	for _, name := range []string{"CLAUDE.md", "AGENTS.md"} {
		if err := add(filepath.Join(workdir, name), false); err != nil {
			return "", err
		}
	}
	return r.Apply(strings.Join(blocks, "\n\n")), nil
}
