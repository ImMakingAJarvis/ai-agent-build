package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// cmdAsk is "jarvis-jobs ask <id> <question> [--done TEXT] [--pr N]...":
// park the running job on a question to its owner. jarvis-chat sends it.
// With --pr (or a question that asks for a PR to be merged) the merge wakes
// the job too; the switchboard sees it.
func cmdAsk(store *agentjob.Store, args []string) error {
	const usage = `usage: jarvis-jobs ask <id> "question" [--done TEXT] [--pr N]...`
	if len(args) < 2 {
		return fmt.Errorf(usage)
	}
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	done := fs.String("done", "", "what this round finished so far")
	var named []agentjob.PRRef
	fs.Func("pr", "pull request (number or URL) whose merge also wakes the job; repeatable", func(v string) error {
		p, err := agentjob.ParsePRRef(v)
		named = append(named, p)
		return err
	})
	if err := fs.Parse(args[2:]); err != nil {
		return err
	}
	prs := named
	if len(prs) == 0 {
		prs = agentjob.InferPRs(args[1])
	}
	prs, merged := openPRs(prs)
	if len(named) > 0 && merged == len(named) {
		// Its merge event is already past, so the job would wait for nothing.
		return fmt.Errorf("not asked: every --pr is already merged; carry on with this round")
	}
	q, err := store.Ask(args[0], args[1], *done, prs...)
	if err != nil {
		return err
	}
	if list := q.PRList(); list != "" {
		fmt.Printf("asked %s: the job now waits for the owner's reply or the merge of %s. End this round.\n", q.ID, list)
		return nil
	}
	fmt.Printf("asked %s: the job now waits for the owner. End this round.\n", q.ID)
	return nil
}

// openPRs keeps the pull requests that can still merge, with their repo
// filled in, and counts the ones merged already. One GitHub cannot be asked
// about is kept as it is.
func openPRs(prs []agentjob.PRRef) (open []agentjob.PRRef, merged int) {
	for _, p := range prs {
		state, url, err := lookupPR(p)
		if err != nil {
			fmt.Fprintf(os.Stderr, "jarvis-jobs: ask: PR #%d: %v (waiting for its merge anyway)\n", p.Number, err)
			open = append(open, p)
			continue
		}
		switch state {
		case "MERGED":
			merged++
		case "OPEN":
			if full, err := agentjob.ParsePRRef(url); err == nil {
				p.Repo = full.Repo
			}
			open = append(open, p)
		}
	}
	return open, merged
}

// lookupPR asks GitHub for a pull request's state (OPEN, CLOSED, MERGED) and
// URL. Without a repo, gh takes the one of the current checkout. A variable
// so the tests need no GitHub.
var lookupPR = func(p agentjob.PRRef) (state, url string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	args := []string{"pr", "view", strconv.Itoa(p.Number), "--json", "state,url"}
	if p.Repo != "" {
		args = append(args, "--repo", p.Repo)
	}
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1")
	if tok, err := exec.CommandContext(ctx, "ghapp-token").Output(); err == nil {
		cmd.Env = append(cmd.Env, "GH_TOKEN="+strings.TrimSpace(string(tok)))
	}
	out, err := cmd.Output()
	if err != nil {
		return "", "", fmt.Errorf("gh pr view: %w", err)
	}
	var v struct{ State, URL string }
	if err := json.Unmarshal(out, &v); err != nil {
		return "", "", fmt.Errorf("gh pr view: %w", err)
	}
	return v.State, v.URL, nil
}
