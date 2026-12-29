package reviewlocal

import (
	"fmt"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewverdict"
)

// Rules describes the reviewer's fixed capabilities and verdict format.
func Rules(readOnly bool) string {
	rules := "You are reviewing one pull request in a throwaway worktree. You have no shell, no internet, no GitHub or Plane access and no credentials: the tools in your tool list are the only things you can do, and every command is built for you.\n\n" +
		"Read the diff with pr_diff, then the code you need with list_dir, read_file and search. Run run_gate to see the Go gate's result.\n\n"
	if readOnly {
		rules += "This review is read-only: you cannot change a file.\n\n"
	} else {
		rules += "You may fix a problem with write_file and commit it on the same pull request branch with git_commit. Never commit to main, never push, never open a pull request and never merge: the worker does those, not you.\n\n"
	}
	return rules + reviewverdict.Instructions
}

// Prompt identifies the pull request and asks for the verdict block.
func Prompt(pr int, branch string, readOnly bool) string {
	prompt := fmt.Sprintf("Review pull request #%d (branch %s). Start with pr_diff, read the code around every change, and finish with your verdict in the review-verdict format and nothing else.", pr, branch)
	if readOnly {
		prompt += " This review is read-only."
	}
	return prompt
}
