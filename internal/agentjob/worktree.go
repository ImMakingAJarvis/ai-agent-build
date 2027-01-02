package agentjob

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/worktreestore"
)

// Per-job worktrees (shared mainline J5, docs/shared-mainline-workers.md §4):
// each model round starts in its own git worktree under the shared store, so
// concurrent rounds never share a checkout and the live checkout stays a
// ref-only mainline. Trees come from the bare mirror at /var/lib/jarvis/repos/
// through the jarvis-worktree CLI (J1/J2): `get <slug> <job-id>` adds or
// re-attaches the tree and prints its path. The same job id keeps the same
// tree across resume/continue rounds; the tree is released when the job
// reaches a terminal status (Done/Failed), so a re-queue gets a fresh one.
//
// loopd (J3) and the task-runner (J4) wire the same store for their own job
// classes — one mechanism, per-component wiring.
//
// Trees are opt-in per Runner: TreeSlug empty (the zero value, i.e. every
// hand-built Runner in the tests) disables them and the round runs in the
// inherited cwd, the pre-J5 behaviour. The jarvis-jobs CLI sets the slug.
const (
	// DefaultTreeSlug is the repo slug under the shared store that agent
	// jobs run in (the ai-agent-build repo itself).
	DefaultTreeSlug = "ai-agent-build"
	// DefaultTreesRoot mirrors the jarvis-worktree CLI's --trees-root
	// default; only used to locate a tree that Finish() did not create.
	DefaultTreesRoot = "/var/lib/jarvis/trees"
	// DefaultWorktreeCLI is where the worktree store installs the CLI.
	DefaultWorktreeCLI = "/usr/local/bin/jarvis-worktree"
	// DefaultMainlineDir is the live checkout notes are copied back into
	// before a tree is released: the notes-only commit flow, jarvis-notes
	// and the vector-graph reindex all read it, not the tree.
	DefaultMainlineDir = "/home/agent/ai-agent-build"
)

// treesEnabled reports whether this Runner runs rounds in trees.
// JARVIS_NO_TREES is the operator kill switch (export it in an agent-run
// drop-in to fall back to inherited-cwd rounds without a rebuild).
func (r *Runner) treesEnabled() bool {
	return r.TreeSlug != "" && os.Getenv("JARVIS_NO_TREES") == ""
}

func (r *Runner) treeSlug() string {
	if r.TreeSlug != "" {
		return r.TreeSlug
	}
	return DefaultTreeSlug
}

func (r *Runner) worktreeCLI() string {
	if r.TreeCLI != "" {
		return r.TreeCLI
	}
	return DefaultWorktreeCLI
}

func (r *Runner) mainlineDir() string {
	if r.MainlineDir != "" {
		return r.MainlineDir
	}
	return DefaultMainlineDir
}

// treeGet returns the job's tree path, creating it on first use. The CLI is
// idempotent: a resumed round (same job id) re-attaches the same tree. With
// trees disabled, the zero-value runner keeps the inherited-cwd fallback; a
// tree-enabled runner fails the round instead of silently losing isolation.
func (r *Runner) treeGet(jobID string, branches ...string) (string, error) {
	if r.TreeGet != nil {
		return r.TreeGet(jobID)
	}
	if !r.treesEnabled() {
		return "", nil
	}
	args := []string{"get", r.treeSlug(), jobID}
	if len(branches) > 0 && branches[0] != "" {
		args = append(args, "--branch", branches[0])
	}
	out, err := exec.Command(r.worktreeCLI(), args...).Output()
	if err != nil {
		return "", fmt.Errorf("jarvis-worktree get %s %s: %w", r.treeSlug(), jobID, err)
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return "", fmt.Errorf("jarvis-worktree get %s %s: no path on stdout", r.treeSlug(), jobID)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("jarvis-worktree get %s %s: %s is not a directory", r.treeSlug(), jobID, dir)
	}
	return dir, nil
}

// treeRelease removes the job's tree (non-force: a dirty tree stays for the
// pruner, and the branch keeps its commits on origin either way).
func (r *Runner) treeRelease(jobID string) error {
	if r.TreeRelease != nil {
		return r.TreeRelease(jobID)
	}
	if !r.treesEnabled() {
		return nil
	}
	out, err := exec.Command(r.worktreeCLI(), "release", r.treeSlug(), jobID).CombinedOutput()
	if err != nil {
		return fmt.Errorf("jarvis-worktree release %s %s: %w: %s", r.treeSlug(), jobID, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// treeFinish publishes the job's remaining repository changes. The CLI's
// --no-release keeps the tree here; releaseTree removes it after publication.
// The returned string is the PR URL, or empty when there was nothing to publish.
// A non-empty job branch is passed through so Finish refuses a tree that was
// switched to a different branch instead of publishing the wrong worker branch.
func (r *Runner) treeFinish(jobID string, branches ...string) (string, error) {
	if r.TreeFinish != nil {
		return r.TreeFinish(jobID)
	}
	if !r.treesEnabled() {
		return "", nil
	}
	args := []string{"finish", "--no-release", r.treeSlug(), jobID}
	if len(branches) > 0 && branches[0] != "" {
		args = append(args, "--branch", branches[0])
	}
	cmd := exec.Command(r.worktreeCLI(), args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr // apart from stdout, which is the PR URL
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("jarvis-worktree finish %s %s: %w: %s", r.treeSlug(), jobID, err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// treePath locates an existing tree without creating it — Finish() uses it
// to release the tree of a round that ran in an earlier process. "" = none.
func (r *Runner) treePath(jobID string) string {
	if !r.treesEnabled() {
		return ""
	}
	p := filepath.Join(DefaultTreesRoot, r.treeSlug(), jobID)
	if fi, err := os.Stat(p); err == nil && fi.IsDir() {
		return p
	}
	return ""
}

// releaseTree is the terminal-status cleanup: copy the round's notes back
// into the live checkout, undo the notes in the tree, publish any remaining
// repository changes, then remove the tree. Publication failures are returned
// so the round can fail honestly; an unsuccessful release is still best effort
// and leaves the tree for the pruner. A copy-back or publication failure keeps
// the tree untouched for recovery.
func (r *Runner) releaseTree(jobID, treeDir string, branches ...string) (string, error) {
	if treeDir == "" {
		return "", nil
	}
	if err := copyBackNotes(treeDir, r.mainlineDir()); err != nil {
		log.Printf("agentjob: %s: notes copy-back failed, tree kept: %v", jobID, err)
		return "", err
	}
	cleanTreeNotes(treeDir)
	var pr string
	if r.treesEnabled() || r.TreeFinish != nil {
		var err error
		pr, err = r.treeFinish(jobID, branches...)
		if err != nil {
			return "", err
		}
	}
	if local, err := worktreestore.LocalFiles(context.Background(), treeDir); err == nil && len(local) > 0 {
		log.Printf("agentjob: %s: worktree kept: %d ignored local file(s), e.g. %s", jobID, len(local), local[0])
		return pr, nil
	}
	if err := r.treeRelease(jobID); err != nil {
		log.Printf("agentjob: %s: worktree release: %v", jobID, err)
	}
	return pr, nil
}

// cleanTreeNotes restores the note files copyBackNotes just merged: tracked
// ones go back to their committed state, untracked ones (the common case —
// the day's conversation note, not yet in a notes-only commit) are removed.
// job-notes.md is saved to the job store before this cleanup too. Other
// notes/** changes stay uncommitted: Finish publishes the rest, and git then
// refuses to remove the dirty tree, which is left for the pruner.
func cleanTreeNotes(treeDir string) {
	rel := []string{
		"job-notes.md",
		filepath.Join("notes", "agent", "done.md"),
		filepath.Join("notes", "agent", "system.md"),
		filepath.Join("notes", "agent", "asked.md"),
	}
	if matches, err := filepath.Glob(filepath.Join(treeDir, "notes", "conversations", "agent-*.md")); err == nil {
		for _, p := range matches {
			if r, rerr := filepath.Rel(treeDir, p); rerr == nil {
				rel = append(rel, r)
			}
		}
	}
	for _, r := range rel {
		p := filepath.Join(treeDir, r)
		if _, err := os.Stat(p); err != nil {
			continue // the tree never had this file
		}
		if err := exec.Command("git", "-C", treeDir, "checkout", "--", r).Run(); err != nil {
			os.Remove(p) // untracked — checkout cannot match it; drop the merged copy
		}
	}
}

// withTreeNote puts the worktree fact at the top of the round prompt: the
// round must know it is not in the live checkout. Everything repo-relative
// (CLAUDE.md, scripts/, specs/, the .claude hooks) resolves inside the tree;
// the exception is the notes copy-back, which releaseTree handles.
func withTreeNote(prompt, treeDir, jobID string) string {
	branch := ""
	if b, err := exec.Command("git", "-C", treeDir, "rev-parse", "--abbrev-ref", "HEAD").Output(); err == nil {
		branch = strings.TrimSpace(string(b))
	}
	if branch != "" {
		branch = ", branch " + branch
	}
	note := fmt.Sprintf("WORKTREE: this round runs in the per-job worktree %s (job %s%s). "+
		"Everything repo-relative — CLAUDE.md, scripts/, specs/, the .claude hooks — resolves inside "+
		"this tree; the live checkout at /home/agent/ai-agent-build is not yours this round. Work on "+
		"the branch; at terminal finish the runner automatically commits and pushes remaining "+
		"repository changes and ensures a PR. Notes: conversation notes written inside this "+
		"tree are copied back to the live checkout when the job finishes (done or failed), and "+
		"notes/** and job-notes.md must never be committed into a PR.",
		treeDir, jobID, branch)
	return withRoundNote(prompt, note)
}

// withRoundNote puts a note right before the job text. An empty note changes
// nothing.
func withRoundNote(prompt, note string) string {
	if note == "" {
		return prompt
	}
	const marker = "=== YOUR JOB THIS ROUND"
	if i := strings.Index(prompt, marker); i >= 0 {
		return prompt[:i] + note + "\n\n" + prompt[i:]
	}
	return note + "\n\n" + prompt
}
