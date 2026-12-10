package agentjob

import (
	"os"
	"path/filepath"
	"strings"
)

// copyBackNotes merges the notes a round wrote inside its per-job worktree
// back into the live checkout, so the notes pipeline keeps working when
// rounds no longer run there: the Stop hook's notes/conversations check, the
// notes-only commits, jarvis-notes and the vector-graph reindex all read the
// live checkout (jarvis-notes even writes it directly — its default repo dir
// is absolute). Without this copy-back, conversation notes written inside a
// tree would die with the tree on release.
//
// Note files are append-only and shared, and no job branch may commit them
// (CLAUDE.md "Never commit note files"), so the merge is a union: lines in
// the tree's copy that the live copy does not already have are appended as a
// tail. The result is chronological per side but the two sides' entries can
// interleave out of order — the notes-only commit resolves that by hand,
// the same as any two unmerged notes PRs.
func copyBackNotes(treeDir, mainlineDir string) error {
	if treeDir == "" || mainlineDir == "" {
		return nil
	}
	if same, _ := sameDir(treeDir, mainlineDir); same {
		return nil
	}
	var firstErr error
	note := func(rel string) {
		if err := copyBackFile(filepath.Join(treeDir, rel), filepath.Join(mainlineDir, rel)); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	// The jarvis-notes buckets.
	for _, f := range []string{"done.md", "system.md", "asked.md"} {
		note(filepath.Join("notes", "agent", f))
	}
	// Conversation notes: every agent-<date>.md present in the tree.
	matches, err := filepath.Glob(filepath.Join(treeDir, "notes", "conversations", "agent-*.md"))
	if err != nil {
		return err
	}
	for _, p := range matches {
		if rel, rerr := filepath.Rel(treeDir, p); rerr == nil {
			note(rel)
		}
	}
	return firstErr
}

// copyBackFile appends the tree file's tail into the live file: the longest
// common line prefix is skipped (both copies share their base), and any
// remaining line the live copy already contains (exact, non-blank match) is
// dropped, so replaying a tree never duplicates. A live file that does not
// exist is created from the tree's copy.
func copyBackFile(treePath, livePath string) error {
	src, err := os.ReadFile(treePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	dst, err := os.ReadFile(livePath)
	if os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(livePath), 0o755); err != nil {
			return err
		}
		return os.WriteFile(livePath, src, 0o644)
	}
	if err != nil {
		return err
	}
	sLines, dLines := splitLines(string(src)), splitLines(string(dst))
	i := 0
	for i < len(sLines) && i < len(dLines) && sLines[i] == dLines[i] {
		i++
	}
	if i >= len(sLines) {
		return nil // the tree has nothing beyond the shared base
	}
	have := make(map[string]bool, len(dLines))
	for _, l := range dLines {
		if strings.TrimSpace(l) != "" {
			have[l] = true
		}
	}
	var tail []string
	for _, l := range sLines[i:] {
		if strings.TrimSpace(l) != "" && have[l] {
			continue
		}
		tail = append(tail, l)
	}
	if len(tail) == 0 {
		return nil
	}
	prefix := ""
	if len(dst) > 0 && dst[len(dst)-1] != '\n' {
		prefix = "\n"
	}
	f, err := os.OpenFile(livePath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(prefix + strings.Join(tail, "\n") + "\n")
	return err
}

// splitLines splits on newlines, keeping the empty field a trailing newline
// produces (so "a\n" and "a" compare as different files' contents, which is
// what the append decision below wants).
func splitLines(s string) []string { return strings.Split(s, "\n") }

// sameDir compares two paths after cleaning and symlink resolution; it
// guards against copying a tree onto itself if MainlineDir is ever pointed
// at a tree.
func sameDir(a, b string) (bool, error) {
	ca, err := filepath.EvalSymlinks(a)
	if err != nil {
		ca = filepath.Clean(a)
	}
	cb, err := filepath.EvalSymlinks(b)
	if err != nil {
		cb = filepath.Clean(b)
	}
	return ca == cb, nil
}