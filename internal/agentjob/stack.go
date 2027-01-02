package agentjob

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Stacked job trees: a dependency counts as done once its PR is open, but a
// job's tree is cut from origin/main, which does not have that code until
// Nathan merges. Rounds used to stop there and ask for the merge, and every
// job behind them waited too. Instead, the open PR branches a job depends on
// are merged into its fresh tree. The PR still goes to main and nothing is
// merged for Nathan.

// stackEnabled: JARVIS_NO_STACK is the operator kill switch, like
// JARVIS_NO_TREES.
func (r *Runner) stackEnabled() bool {
	return r.treesEnabled() && os.Getenv("JARVIS_NO_STACK") == ""
}

// depBranches lists the branches of every job j depends on, directly or
// not, dependencies before their dependents.
func depBranches(j Job, jobs []Job) []string {
	byID := make(map[string]Job, len(jobs))
	for _, d := range jobs {
		byID[d.ID] = d
	}
	seen := map[string]bool{j.ID: true}
	var out []string
	var walk func(ids []string)
	walk = func(ids []string) {
		for _, id := range ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			d, ok := byID[id]
			if !ok {
				continue
			}
			walk(d.DependsOn)
			branch := d.Branch
			if branch == "" {
				branch = "jarvis/" + d.ID
			}
			out = append(out, branch)
		}
	}
	walk(j.DependsOn)
	return out
}

// defaultOpenPRs maps the head branch of each open PR to its URL. PRs from
// forks are left out: their branch names are not ours.
func defaultOpenPRs(ctx context.Context, dir string) (map[string]string, error) {
	tok, err := exec.CommandContext(ctx, "ghapp-token").Output()
	if err != nil {
		return nil, fmt.Errorf("github token: %w", err)
	}
	cmd := exec.CommandContext(ctx, "gh", "pr", "list", "--state", "open", "--limit", "300",
		"--json", "url,headRefName,isCrossRepository")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GH_TOKEN="+strings.TrimSpace(string(tok)), "GH_PROMPT_DISABLED=1")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gh pr list: %w", err)
	}
	return parseOpenPRs(out)
}

func parseOpenPRs(b []byte) (map[string]string, error) {
	var prs []struct {
		URL   string `json:"url"`
		Head  string `json:"headRefName"`
		Cross bool   `json:"isCrossRepository"`
	}
	if err := json.Unmarshal(b, &prs); err != nil {
		return nil, fmt.Errorf("gh pr list: %w", err)
	}
	m := map[string]string{}
	for _, p := range prs {
		if !p.Cross {
			m[p.Head] = p.URL
		}
	}
	return m, nil
}

// stackTree merges the open PRs j depends on into its tree and returns the
// note for the round prompt, "" when there is nothing to stack. Any failure
// is logged and the round runs on plain main, as before.
func (r *Runner) stackTree(j Job, treeDir string) string {
	if !r.stackEnabled() || treeDir == "" || len(j.DependsOn) == 0 {
		return ""
	}
	jobs, err := r.Store.List()
	if err != nil {
		log.Printf("agentjob: %s: stack: %v", j.ID, err)
		return ""
	}
	branches := depBranches(j, jobs)
	if len(branches) == 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	openPRs := r.OpenPRs
	if openPRs == nil {
		openPRs = defaultOpenPRs
	}
	prs, err := openPRs(ctx, treeDir)
	if err != nil {
		log.Printf("agentjob: %s: stack: %v", j.ID, err)
		return ""
	}
	args := []string{"stack", r.treeSlug(), j.ID}
	for _, b := range branches {
		if prs[b] != "" {
			args = append(args, b)
		}
	}
	if len(args) == 3 {
		return ""
	}
	cmd := exec.CommandContext(ctx, r.worktreeCLI(), args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		log.Printf("agentjob: %s: jarvis-worktree stack: %v: %s", j.ID, err, strings.TrimSpace(stderr.String()))
		return ""
	}
	return stackNote(string(out), prs)
}

// stackNote turns the CLI's "<state> <value>" lines into the prompt note.
func stackNote(out string, prs map[string]string) string {
	var head string
	var in, urls, missing []string
	for _, l := range strings.Split(out, "\n") {
		state, v, ok := strings.Cut(strings.TrimSpace(l), " ")
		if !ok {
			continue
		}
		switch state {
		case "head":
			head = v
		case "included":
			in = append(in, fmt.Sprintf("%s (branch %s)", prs[v], v))
			urls = append(urls, prs[v])
		case "conflict", "skipped":
			missing = append(missing, fmt.Sprintf("%s (`git merge origin/%s`)", prs[v], v))
		}
	}
	var b strings.Builder
	if len(in) > 0 {
		fmt.Fprintf(&b, "STACKED: jobs this one depends on have open, unmerged PRs, and their code is already in this tree: %s. "+
			"Build on it. Do not wait for those PRs or ask Nathan to merge them, even where the job says the code must be on main. "+
			"Open your PR against main as usual and start its description with \"Stacked on %s: merge that first.\" "+
			"Do not change their work unless the job needs it.",
			strings.Join(in, ", "), strings.Join(urls, ", "))
		if head != "" {
			fmt.Fprintf(&b, " Your own changes are `git diff %s`.", head)
		}
	}
	if len(missing) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "UNMERGED DEPENDENCIES not in this tree: %s. If the job needs that code, run the merge yourself "+
			"and resolve any conflict instead of waiting for Nathan to merge the PR.", strings.Join(missing, ", "))
	}
	return b.String()
}
