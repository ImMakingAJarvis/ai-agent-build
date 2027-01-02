// Command jarvis-worktree manages the shared mainline worktree store:
// one bare mirror per repo under /var/lib/jarvis/repos and one worktree per
// worker instance under /var/lib/jarvis/trees. See specs/jarvis-worktree.md.
//
//	jarvis-worktree ensure <slug> [--origin URL]
//	jarvis-worktree get <slug> <instance-id> [--base REF] [--branch NAME]
//	jarvis-worktree stack <slug> <instance-id> <branch>...
//	jarvis-worktree release <slug> <instance-id> [--force]
//	jarvis-worktree finish <slug> <instance-id> [--no-release] [--no-pr]
//	jarvis-worktree prune <slug> [--older-than DUR]
//
// Flags may appear before or after the positional arguments.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/worktreestore"
)

// valueFlags take a separate argument (--flag value); the rest are booleans.
var valueFlags = map[string]bool{
	"--origin": true, "--base": true, "--branch": true,
	"--pr-base": true, "--message": true, "--title": true, "--body": true,
	"--older-than": true, "--repos-root": true, "--trees-root": true,
}

func usage() {
	fmt.Fprintln(os.Stderr, `jarvis-worktree — shared mainline worktree store

Usage:
  jarvis-worktree ensure  <slug> [--origin URL]     create/refresh the bare mirror
  jarvis-worktree get     <slug> <instance-id>     add (or re-attach) the instance tree; prints its path
  jarvis-worktree stack   <slug> <instance-id> <branch>...  merge unmerged PR branches into a tree without work
  jarvis-worktree release <slug> <instance-id>     remove the instance tree (--force: even if dirty)
  jarvis-worktree finish  <slug> <instance-id>     commit/push/ensure PR, then release (--no-release: keep tree)
  jarvis-worktree prune   <slug>                   remove trees idle longer than --older-than (default 48h)

Flags (before or after positionals):
  --repos-root DIR   mirrors root (default /var/lib/jarvis/repos)
  --trees-root DIR   worktrees root (default /var/lib/jarvis/trees)
  --base REF         base ref for get (default origin/main)
  --branch NAME      branch for get/finish (default jarvis/<instance-id> for get)
  --pr-base NAME     PR base branch for finish (default main)
  --message TEXT     automatic finish commit message
  --title TEXT       automatic PR title
  --body TEXT        automatic PR body
  --no-release       finish: publish but keep the instance tree
  --no-pr            finish: push without creating a PR
  --older-than DUR   prune age threshold (default 48h)

The store is never checked out; workers push branches to origin, never to the
store. Release deletes just the tree — the branch keeps its commits.`)
	os.Exit(2)
}

// splitArgs separates flag tokens (with their values) from positionals so
// flags work on either side of the positional arguments.
func splitArgs(args []string) (flags, pos []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return flags, append(pos, args[i+1:]...)
		case strings.HasPrefix(a, "--") || (len(a) > 1 && a[0] == '-' && a[1] != '-'):
			flags = append(flags, a)
			name := a
			if idx := strings.Index(a, "="); idx >= 0 {
				name = a[:idx]
			}
			if !strings.Contains(a, "=") && valueFlags[name] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		default:
			pos = append(pos, a)
		}
	}
	return flags, pos
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(os.Args) < 2 {
		usage()
	}
	cmd := os.Args[1]
	flagArgs, pos := splitArgs(os.Args[2:])

	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	reposRoot := fs.String("repos-root", worktreestore.DefaultReposRoot, "mirrors root")
	treesRoot := fs.String("trees-root", worktreestore.DefaultTreesRoot, "worktrees root")
	origin := fs.String("origin", "", "origin URL for ensure when the mirror is missing")
	base := fs.String("base", worktreestore.DefaultBase, "base ref for get")
	branch := fs.String("branch", "", "branch for get (default jarvis/<instance-id>)")
	force := fs.Bool("force", false, "release: remove even when dirty")
	prBase := fs.String("pr-base", "main", "PR base branch for finish")
	message := fs.String("message", "", "automatic finish commit message")
	title := fs.String("title", "", "automatic PR title")
	body := fs.String("body", "", "automatic PR body")
	noRelease := fs.Bool("no-release", false, "finish: keep the instance tree")
	noPR := fs.Bool("no-pr", false, "finish: push without creating a PR")
	older := fs.String("older-than", "48h", "prune: remove trees idle longer than this")
	fs.Usage = usage
	if err := fs.Parse(flagArgs); err != nil {
		os.Exit(2)
	}
	store := &worktreestore.Store{ReposRoot: *reposRoot, TreesRoot: *treesRoot}
	arg := func(i int) string {
		if i < len(pos) {
			return pos[i]
		}
		return ""
	}

	var err error
	switch cmd {
	case "ensure":
		if len(pos) != 1 {
			usage()
		}
		err = store.Ensure(ctx, arg(0), *origin)
	case "get":
		if len(pos) != 2 {
			usage()
		}
		var path string
		path, err = store.Get(ctx, arg(0), arg(1), *base, *branch)
		if err == nil {
			fmt.Println(path)
		}
	case "stack":
		if len(pos) < 3 {
			usage()
		}
		var res worktreestore.StackResult
		res, err = store.Stack(ctx, arg(0), arg(1), pos[2:])
		if err == nil {
			if res.Head != "" {
				fmt.Println("head", res.Head)
			}
			for _, b := range res.Included {
				fmt.Println("included", b)
			}
			for _, b := range res.Conflicts {
				fmt.Println("conflict", b)
			}
			for _, b := range res.Skipped {
				fmt.Println("skipped", b)
			}
		}
	case "release":
		if len(pos) != 2 {
			usage()
		}
		if *force {
			err = store.ReleaseForce(ctx, arg(0), arg(1))
		} else {
			err = store.Release(ctx, arg(0), arg(1))
		}
	case "finish":
		if len(pos) != 2 {
			usage()
		}
		var result worktreestore.FinishResult
		result, err = store.Finish(ctx, arg(0), arg(1), worktreestore.FinishOptions{
			Branch: *branch, Base: *prBase, Message: *message,
			Title: *title, Body: *body, NoPR: *noPR,
		})
		if err == nil && !*noRelease {
			var local []string
			local, err = worktreestore.LocalFiles(ctx, filepath.Join(store.TreesDir(arg(0)), arg(1)))
			if local = append(local, result.Notes...); err == nil && len(local) > 0 {
				fmt.Fprintf(os.Stderr, "jarvis-worktree: published; tree kept, it has %d uncommitted or ignored local file(s), e.g. %s\n", len(local), local[0])
			} else if err == nil {
				err = store.Release(ctx, arg(0), arg(1))
			}
		}
		if err == nil {
			fmt.Println(result.PRURL)
		}
	case "prune":
		if len(pos) != 1 {
			usage()
		}
		var d time.Duration
		d, err = time.ParseDuration(*older)
		if err == nil {
			var removed []string
			removed, err = store.Prune(ctx, arg(0), d)
			for _, p := range removed {
				fmt.Println(p)
			}
		}
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "jarvis-worktree: unknown command %q\n", cmd)
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "jarvis-worktree:", strings.TrimPrefix(err.Error(), "worktreestore: "))
		// Exit 3 = the directory exists but is not a registered
		// worktree (ErrNotWorktree): the jarvis-worktree-prune sweep
		// keeps it for manual review and does not count it as an error.
		if errors.Is(err, worktreestore.ErrNotWorktree) {
			os.Exit(3)
		}
		os.Exit(1)
	}
}
