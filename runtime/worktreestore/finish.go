package worktreestore

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
// Operational notes and obvious secret files are refused rather than committed.
// Ignored/untracked files are also refused: removing such a tree could delete
// local data that was never part of the repository.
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

	statusOut, err := gitRun(ctx, path, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return FinishResult{}, err
	}
	status := strings.TrimSpace(statusOut)
	ignoredOut, err := gitRun(ctx, path, "ls-files", "--others", "--ignored", "--exclude-standard", "-z")
	if err != nil {
		return FinishResult{}, err
	}
	if strings.TrimSpace(ignoredOut) != "" {
		return FinishResult{}, fmt.Errorf("worktreestore: instance %s has ignored/untracked files; refusing to remove local data", instanceID)
	}
	if status != "" {
		if err := checkProtectedChanges(status); err != nil {
			return FinishResult{}, err
		}
		if _, err := gitRun(ctx, path, "add", "-A"); err != nil {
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
	result := FinishResult{Branch: branch, Commit: commit, Changed: status != ""}
	if status == "" && ahead == "0" {
		return result, nil // a fresh, unchanged tree needs no empty PR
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

func checkProtectedChanges(status string) error {
	for _, line := range strings.Split(status, "\n") {
		if len(line) < 4 {
			continue
		}
		path := strings.TrimSpace(line[3:])
		for _, p := range strings.Split(path, " -> ") {
			if protectedPath(p) {
				return fmt.Errorf("worktreestore: refusing to commit operational or secret file %q", p)
			}
		}
	}
	return nil
}

func protectedPath(path string) bool {
	path = filepath.ToSlash(strings.Trim(strings.TrimSpace(path), "\""))
	if path == "job-notes.md" || strings.HasPrefix(path, "notes/") {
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
