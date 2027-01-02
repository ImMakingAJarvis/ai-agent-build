package worktreestore

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// FinishOptions describes one worker's terminal publication. Branch defaults
// to the branch checked out in the instance tree; Base is the PR base branch.
type FinishOptions struct {
	Branch  string
	Base    string
	Message string
	Title   string
	Body    string
	NoPR    bool
}

// FinishResult identifies the commit and, when publishing was requested, its PR.
type FinishResult struct {
	Branch  string
	Commit  string
	PRURL   string
	Changed bool
	Notes   []string // left uncommitted in the tree
}

// PRPublisher finds or creates the open PR for a pushed worker branch.
type PRPublisher interface {
	Ensure(ctx context.Context, repoDir, head, base, title, body string) (string, error)
}

// GHPRPublisher uses the gh CLI and the GitHub App token helper. The token is
// passed through the environment, never argv or logs.
type GHPRPublisher struct{}

func (GHPRPublisher) Ensure(ctx context.Context, repoDir, head, base, title, body string) (string, error) {
	tok, err := exec.Command("ghapp-token").Output()
	if err != nil {
		return "", fmt.Errorf("github token: %w", err)
	}
	gh := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "gh", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(), "GH_TOKEN="+strings.TrimSpace(string(tok)), "GH_PROMPT_DISABLED=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("gh %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return strings.TrimSpace(string(out)), nil
	}
	url, err := gh("pr", "list", "--head", head, "--state", "open", "--json", "url", "--jq", ".[0].url // empty")
	if err != nil {
		return "", err
	}
	if url != "" {
		return url, nil
	}
	out, err := gh("pr", "create", "--base", base, "--head", head, "--title", title, "--body", body)
	if err != nil {
		return "", err
	}
	lines := strings.Split(out, "\n")
	url = strings.TrimSpace(lines[len(lines)-1])
	if url == "" {
		return "", fmt.Errorf("gh pr create returned no URL")
	}
	return url, nil
}

// Finish commits the instance tree's remaining repository changes, pushes its
// branch without force, and ensures an open PR. It does not release the tree;
// the CLI's finish command releases it after a successful publication, while
// agent-run publishes and releases in separate steps.
//
// Obvious secret files are refused; operational notes are left uncommitted.
// Ignored files are never committed and do not block publication; see
// LocalFiles for why a caller may keep the tree afterwards.
func (s *Store) Finish(ctx context.Context, slug, instanceID string, opts FinishOptions) (FinishResult, error) {
	if err := checkName(slug, "slug"); err != nil {
		return FinishResult{}, err
	}
	if err := checkName(instanceID, "instance-id"); err != nil {
		return FinishResult{}, err
	}
	mirror := s.MirrorPath(slug)
	if _, err := os.Stat(filepath.Join(mirror, "HEAD")); err != nil {
		return FinishResult{}, fmt.Errorf("worktreestore: store %q is missing: run `jarvis-worktree ensure %s` first", slug, slug)
	}
	path := filepath.Join(s.TreesDir(slug), instanceID)
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		return FinishResult{}, fmt.Errorf("worktreestore: instance tree %s is missing", path)
	}
	branchOut, err := gitRun(ctx, path, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return FinishResult{}, err
	}
	branch := strings.TrimSpace(branchOut)
	if branch == "" || branch == "HEAD" {
		return FinishResult{}, fmt.Errorf("worktreestore: instance %s is not on a branch", instanceID)
	}
	if branch == "main" || branch == "master" {
		return FinishResult{}, fmt.Errorf("worktreestore: refusing to push worker branch %q", branch)
	}
	if opts.Branch != "" && opts.Branch != branch {
		return FinishResult{}, fmt.Errorf("worktreestore: instance is on %s, not requested branch %s", branch, opts.Branch)
	}
	if opts.Base == "" {
		opts.Base = "main"
	}
	if opts.Message == "" {
		opts.Message = fmt.Sprintf("worker %s: automatic finish", instanceID)
	}
	if opts.Title == "" {
		opts.Title = fmt.Sprintf("worker %s: automatic finish", instanceID)
	}
	if !strings.Contains(opts.Message, "Co-Authored-By:") {
		opts.Message += "\n\nCo-Authored-By: Claude Code <noreply@anthropic.com>"
	}

	// A tracked cache a test run rewrote is not work: put it back first.
	changes, err := changedPaths(ctx, path)
	if err != nil {
		return FinishResult{}, err
	}
	for _, p := range changes {
		if !regenerable(p) {
			continue
		}
		if _, err := gitRun(ctx, path, "ls-files", "--error-unmatch", "--", ":(literal)"+p); err != nil {
			continue // untracked
		}
		if _, err := gitRun(ctx, path, "restore", "--staged", "--worktree", "--", ":(literal)"+p); err != nil {
			return FinishResult{}, err
		}
	}
	if changes, err = changedPaths(ctx, path); err != nil {
		return FinishResult{}, err
	}
	changed := false
	var notes []string
	for _, p := range changes {
		switch {
		case notesPath(p):
			notes = append(notes, p)
		case protectedPath(p):
			return FinishResult{}, fmt.Errorf("worktreestore: refusing to commit secret file %q", p)
		default:
			changed = true
		}
	}
	if changed {
		// Notes stay uncommitted in the tree (FinishResult.Notes).
		if len(notes) > 0 {
			if err := checkNotesMoves(ctx, path); err != nil {
				return FinishResult{}, err
			}
			if _, err := gitRun(ctx, path, "reset", "-q"); err != nil {
				return FinishResult{}, err
			}
		}
		if _, err := gitRun(ctx, path, "add", "-A", "--", ".", ":(exclude)notes", ":(exclude)job-notes.md"); err != nil {
			return FinishResult{}, err
		}
		if _, err := gitRun(ctx, path, "commit", "-m", opts.Message); err != nil {
			return FinishResult{}, err
		}
	}
	commitOut, err := gitRun(ctx, path, "rev-parse", "HEAD")
	if err != nil {
		return FinishResult{}, err
	}
	commit := strings.TrimSpace(commitOut)
	aheadOut, err := gitRun(ctx, path, "rev-list", "--count", "origin/main..HEAD")
	if err != nil {
		return FinishResult{}, err
	}
	ahead := strings.TrimSpace(aheadOut)
	result := FinishResult{Branch: branch, Commit: commit, Changed: changed, Notes: notes}
	stacked, err := s.stackHead(slug, instanceID)
	if err != nil {
		return FinishResult{}, err
	}
	if !changed && (ahead == "0" || commit == stacked) {
		return result, nil // a tree without work of its own needs no PR
	}
	if _, err := gitRun(ctx, path, "push", "-u", "origin", branch); err != nil {
		return FinishResult{}, err
	}
	if opts.NoPR {
		return result, nil
	}
	if opts.Body == "" {
		opts.Body = fmt.Sprintf("Automatic finalization for worker `%s`.\n\nCommit: `%s`.\n\n🤖 Generated with [Claude Code](https://claude.com/claude-code)", instanceID, commit)
	}
	url, err := publisherFor(s).Ensure(ctx, path, branch, opts.Base, opts.Title, opts.Body)
	if err != nil {
		return FinishResult{}, err
	}
	if url == "" {
		return FinishResult{}, fmt.Errorf("worktreestore: PR publisher returned an empty URL")
	}
	result.PRURL = url
	return result, nil
}

// publisherFor selects an injected test/in-process publisher or the GitHub
// CLI default, without depending on task-runner (which already imports this
// package).
func publisherFor(s *Store) PRPublisher {
	if s.Publisher != nil {
		return s.Publisher
	}
	return GHPRPublisher{}
}

// changedPaths lists every path `git status` reports, both sides of a rename
// included. It reads the NUL-separated format as is: trimming or splitting the
// line format cuts the first path short (" M notes/x" became "otes/x") and
// leaves unusual names quoted, and either one slips past protectedPath.
func changedPaths(ctx context.Context, path string) ([]string, error) {
	out, err := gitOut(ctx, path, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	var paths []string
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if f == "" {
			continue
		}
		if len(f) < 4 || f[2] != ' ' {
			return nil, fmt.Errorf("worktreestore: unexpected git status entry %q", f)
		}
		paths = append(paths, f[3:])
		if strings.ContainsAny(f[:2], "RC") && i+1 < len(fields) {
			i++ // the next field is the old name
			paths = append(paths, fields[i])
		}
	}
	return paths, nil
}

// checkNotesMoves refuses a note moved out of notes/: under its new name it
// would be published like any other file.
func checkNotesMoves(ctx context.Context, path string) error {
	if _, err := gitRun(ctx, path, "add", "-A"); err != nil {
		return err
	}
	out, err := gitOut(ctx, path, "diff", "--cached", "--name-status", "-M", "-C", "-z", "HEAD")
	if err != nil {
		return err
	}
	fields := strings.Split(out, "\x00")
	for i := 0; i+1 < len(fields); {
		if !strings.HasPrefix(fields[i], "R") && !strings.HasPrefix(fields[i], "C") {
			i += 2
			continue
		}
		if i+2 >= len(fields) {
			return fmt.Errorf("worktreestore: unexpected git diff output")
		}
		if notesPath(fields[i+1]) && !notesPath(fields[i+2]) {
			return fmt.Errorf("worktreestore: refusing to commit %q, moved from %q", fields[i+2], fields[i+1])
		}
		i += 3
	}
	return nil
}

// LocalFiles lists the ignored files in a tree that exist nowhere else: not
// committed, and not a cache that can be rebuilt. They never block publishing,
// but removing the tree would delete them, so callers keep such a tree.
func LocalFiles(ctx context.Context, path string) ([]string, error) {
	out, err := gitOut(ctx, path, "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" && !regenerable(p) {
			files = append(files, p)
		}
	}
	return files, nil
}

// gitOut is gitRun for output that is parsed: stdout only, so a git warning is
// never read as a path.
func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.WaitDelay = 10 * time.Second
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// regenerable reports a Python cache file: every test run rewrites them.
func regenerable(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == "__pycache__" || part == ".pytest_cache" {
			return true
		}
	}
	return strings.HasSuffix(path, ".pyc")
}

// notesPath reports the operational notes, which never go into a job's PR.
func notesPath(path string) bool {
	path = filepath.ToSlash(path)
	return path == "job-notes.md" || strings.HasPrefix(path, "notes/")
}

func protectedPath(path string) bool {
	path = filepath.ToSlash(path)
	if notesPath(path) {
		return true
	}
	base := strings.ToLower(filepath.Base(path))
	envFile := base == ".env" || strings.HasSuffix(base, ".env") ||
		strings.Contains(base, ".env.") || base == ".envrc"
	return envFile || strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key") ||
		base == "id_rsa" || strings.HasSuffix(base, "token.txt") ||
		strings.HasSuffix(base, "password.txt") || strings.HasSuffix(base, "credential.txt") ||
		strings.HasSuffix(base, "secret.txt") || strings.Contains(base, "api_key") ||
		strings.Contains(base, "apikey")
}
