// Command plane-sweep removes the scratch projects the repo's live Plane
// tests leave behind on the real board.
//
// The live tests (internal/plane, internal/bridge, internal/planlabels,
// cmd/jarvis-board) each create a throwaway project, exercise the client
// against it, and delete it again in a t.Cleanup. When the test process
// dies before that cleanup runs — a `go test` timeout, a job round that
// ended mid-test, a failed delete — the project stays, and the next run
// creates another one. That is how ~70 p3_test_/p4_live_/p6b_test_
// projects piled up in the jarvis workspace (found 2026-12-12 by job
// chat-1796941674-cff3). The tests are opt-in now (plane.LiveEnabled,
// JARVIS_PLANE_LIVE=1), so the pile stops growing; this removes what is
// already there.
//
// Only projects whose NAME matches one of the scratch patterns are
// touched — the real epics (E2E, TST, NBR, …) have human names and never
// match. Deleting a project deletes its work items with it.
//
// Dry run by default: it prints what it would delete and writes nothing.
// Pass -yes for real.
//
// Environment (process env, falling back to ~/.config/jarvis/agent.env):
//
//	PLANE_URL, PLANE_API_KEY, PLANE_WORKSPACE  (as for every Plane tool)
//
// Flags:
//
//	-yes      delete for real (default: print the plan only)
//	-pattern  extra regular expression to treat as scratch (repeatable)
//	-delay    pause between deletes (default 250ms — Plane rate limits)
//	-timeout  overall budget for the run (default 5m)
//
// Exit: 0 ok (including "nothing to sweep") · 1 failure.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"regexp"
	"sort"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
)

// scratchPatterns are the project-name shapes the live tests create:
//
//	internal/plane/live_test.go        p3_test_<unix>
//	internal/bridge/live_test.go       p4_live_<unix>
//	cmd/jarvis-board/state_test.go     p6b_test_<unix>
//	internal/planlabels/live_test.go   planlabels_test_<unix>
//
// Anchored on both ends, so a real project that merely mentions one of
// these words is not matched.
var scratchPatterns = []string{
	`^p3_test_[0-9]+$`,
	`^p4_live_[0-9]+$`,
	`^p6b_test_[0-9]+$`,
	`^planlabels_test_[0-9]+$`,
}

func main() {
	yes := flag.Bool("yes", false, "delete the matched projects (default: dry run)")
	delay := flag.Duration("delay", 250*time.Millisecond, "pause between deletes")
	timeout := flag.Duration("timeout", 5*time.Minute, "overall budget")
	var extra []string
	flag.Func("pattern", "extra scratch regular expression (repeatable)", func(v string) error {
		if _, err := regexp.Compile(v); err != nil {
			return fmt.Errorf("invalid -pattern %q: %w", v, err)
		}
		extra = append(extra, v)
		return nil
	})
	flag.Parse()

	pats, err := compile(append(append([]string{}, scratchPatterns...), extra...))
	if err != nil {
		fmt.Fprintf(os.Stderr, "plane-sweep: %v\n", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	c, err := plane.FromEnv()
	if err != nil {
		fmt.Fprintf(os.Stderr, "plane-sweep: Plane env unavailable: %v\n", err)
		os.Exit(1)
	}
	projects, err := c.ListProjects(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "plane-sweep: list projects: %v\n", err)
		os.Exit(1)
	}

	var match, keep []plane.Project
	for _, p := range projects {
		if isScratch(p.Name, pats) {
			match = append(match, p)
		} else {
			keep = append(keep, p)
		}
	}
	sort.Slice(match, func(i, j int) bool { return match[i].Name < match[j].Name })

	fmt.Printf("plane-sweep: %d project(s) on the board, %d scratch match(es), %d kept\n",
		len(projects), len(match), len(keep))
	if len(match) == 0 {
		fmt.Println("nothing to sweep")
		return
	}
	for _, p := range match {
		fmt.Printf("  %s\t%s\t%s\n", p.Identifier, p.Name, p.ID)
	}

	if !*yes {
		fmt.Printf("\ndry run — %d project(s) would be deleted. Re-run with -yes.\n", len(match))
		return
	}

	var deleted, failed int
	for i, p := range match {
		if err := c.DeleteProject(ctx, p.ID); err != nil {
			fmt.Fprintf(os.Stderr, "delete %s (%s): %v\n", p.Name, p.Identifier, err)
			failed++
		} else {
			deleted++
			fmt.Printf("deleted %s (%s)\n", p.Name, p.Identifier)
		}
		if i < len(match)-1 && *delay > 0 {
			select {
			case <-ctx.Done():
				fmt.Fprintf(os.Stderr, "plane-sweep: budget exhausted after %d delete(s)\n", deleted)
				os.Exit(1)
			case <-time.After(*delay):
			}
		}
	}

	fmt.Printf("\nplane-sweep: deleted %d, failed %d, kept %d\n", deleted, failed, len(keep))
	if failed > 0 {
		os.Exit(1)
	}
}

func compile(pats []string) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, 0, len(pats))
	for _, p := range pats {
		r, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("bad scratch pattern %q: %w", p, err)
		}
		out = append(out, r)
	}
	return out, nil
}

func isScratch(name string, pats []*regexp.Regexp) bool {
	for _, r := range pats {
		if r.MatchString(name) {
			return true
		}
	}
	return false
}