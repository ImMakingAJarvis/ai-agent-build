// jarvis-improve — the proposal side of the improve loop (docs/improve-loop.md).
//
// Idle improve runs post the system improvements they find but do not
// implement as proposals; the owner decides on them (the dashboard
// /improvements page when it lands; this CLI until then). Approving
// auto-schedules the work: a planning job (improveplan-<id>) is queued
// with the proposal text, so an approval becomes real work without
// further questions.
//
// Usage:
//
//	jarvis-improve add -title "..." [-area A] [-why "..."] -proposal "..."
//	jarvis-improve list [-status proposed|approved|rejected|scheduled]
//	jarvis-improve show <id>
//	jarvis-improve approve <id> [-by NAME] [-note "..."]
//	jarvis-improve reject <id> [-by NAME] [-note "..."]
//	jarvis-improve schedule <id>          # retry a failed auto-schedule
//
// Data: <JARVIS_DATA_DIR|~/.local/share/jarvis>/improve/proposals/.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/improve"
)

func usage() {
	fmt.Fprint(os.Stderr, `jarvis-improve — improvement proposals (docs/improve-loop.md)

usage:
  jarvis-improve add -title T [-area A] [-why W] -proposal P
  jarvis-improve list [-status S]
  jarvis-improve show ID
  jarvis-improve approve ID [-by NAME] [-note N]
  jarvis-improve reject ID [-by NAME] [-note N]
  jarvis-improve schedule ID

`)
	os.Exit(2)
}

func dataDir() string {
	if d := os.Getenv("JARVIS_DATA_DIR"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/home/agent"
	}
	return filepath.Join(home, ".local", "share", "jarvis")
}

func currentUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return "agent"
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	store := improve.NewStore(dataDir())
	var err error
	switch os.Args[1] {
	case "add":
		err = cmdAdd(store, os.Args[2:])
	case "list":
		err = cmdList(store, os.Args[2:])
	case "show":
		err = cmdShow(store, os.Args[2:])
	case "approve":
		err = cmdDecide(store, os.Args[2:], true)
	case "reject":
		err = cmdDecide(store, os.Args[2:], false)
	case "schedule":
		err = cmdSchedule(store, os.Args[2:])
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "jarvis-improve: unknown command %q\n", os.Args[1])
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "jarvis-improve:", err)
		os.Exit(1)
	}
}

func cmdAdd(s *improve.Store, args []string) error {
	fs := flag.NewFlagSet("add", flag.ExitOnError)
	title := fs.String("title", "", "one-line title (required)")
	area := fs.String("area", "", "area of the system (dashboard, voice, queue, ...)")
	why := fs.String("why", "", "the problem or opportunity")
	proposal := fs.String("proposal", "", "what to change and how, concretely (required)")
	fs.Usage = func() { usage() }
	_ = fs.Parse(args)
	p, err := s.Add(improve.Proposal{
		Title: *title, Area: *area, Why: *why, Proposal: *proposal,
	})
	if err != nil {
		return err
	}
	fmt.Printf("proposed %s — %s\n", p.ID, p.Title)
	return nil
}

func cmdList(s *improve.Store, args []string) error {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	status := fs.String("status", "", "filter: proposed, approved, rejected, scheduled")
	_ = fs.Parse(args)
	ps, err := s.List(*status)
	if err != nil {
		return err
	}
	if len(ps) == 0 {
		fmt.Println("no proposals")
		return nil
	}
	for _, p := range ps {
		fmt.Printf("%s  %-9s  %-12s  %s  %s\n",
			p.ID, p.Status, orDash(p.Area), p.CreatedAt.Format("2006-01-02"), p.Title)
	}
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func cmdShow(s *improve.Store, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("show takes one proposal id")
	}
	p, err := s.Get(args[0])
	if err != nil {
		return err
	}
	fmt.Printf("id:       %s\nstatus:   %s\narea:     %s\ntitle:    %s\ncreated:  %s\n",
		p.ID, p.Status, orDash(p.Area), p.Title, p.CreatedAt.Format("2006-01-02 15:04 UTC"))
	if p.Why != "" {
		fmt.Printf("why:\n%s\n", p.Why)
	}
	fmt.Printf("proposal:\n%s\n", p.Proposal)
	if p.DecidedBy != "" {
		fmt.Printf("decided:  %s by %s", p.DecidedAt.Format("2006-01-02 15:04 UTC"), p.DecidedBy)
		if p.Note != "" {
			fmt.Printf(" — %s", p.Note)
		}
		fmt.Println()
	}
	if p.JobID != "" {
		fmt.Printf("job:      %s\n", p.JobID)
	}
	return nil
}

// splitArgs separates flag tokens from positional args so the id may come
// before or after the flags (`approve imp-x -by nathan` and
// `approve -by nathan imp-x` both work). Go's flag package stops at the
// first positional arg, so it cannot do this itself. A token after a flag
// that is not itself a flag is taken as that flag's value (every flag here
// takes one).
func splitArgs(args []string) (flags, pos []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		pos = append(pos, a)
	}
	return flags, pos
}

func cmdDecide(s *improve.Store, args []string, approve bool) error {
	flags, pos := splitArgs(args)
	fs := flag.NewFlagSet(map[bool]string{true: "approve", false: "reject"}[approve], flag.ExitOnError)
	by := fs.String("by", currentUser(), "decider")
	note := fs.String("note", "", "note recorded with the decision")
	if err := fs.Parse(flags); err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("one proposal id required")
	}
	id := pos[0]
	p, err := s.Decide(id, *by, *note, approve)
	if err != nil {
		return err
	}
	if !approve {
		fmt.Printf("rejected %s — %s\n", p.ID, p.Title)
		return nil
	}
	fmt.Printf("approved %s — %s\n", p.ID, p.Title)
	if err := schedule(s, p); err != nil {
		fmt.Fprintf(os.Stderr,
			"jarvis-improve: approval recorded but scheduling failed: %v\nretry with: jarvis-improve schedule %s\n",
			err, id)
		return err
	}
	return nil
}

// schedule queues the planning job for an approved proposal and marks it
// scheduled. The approval is already recorded when this runs, so a failed
// enqueue is recoverable with `jarvis-improve schedule <id>`.
func schedule(s *improve.Store, p improve.Proposal) error {
	jid := improve.JobID(p.ID)
	instructions := planInstructions(p, jid)
	cmd := exec.Command("jarvis-jobs", "add",
		"-id", jid,
		"-title", "improve: plan "+p.Title,
		"-instructions", instructions,
		"-class", "build",
		"-tags", "improve,plan",
		"-driver", "local",
		"-effort", "medium",
		"-source", "improve-approval")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("jarvis-jobs add: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if _, err := s.MarkScheduled(p.ID, jid); err != nil {
		return err
	}
	fmt.Printf("scheduled %s as job %s\n", p.ID, jid)
	return nil
}

func cmdSchedule(s *improve.Store, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("schedule takes one proposal id")
	}
	p, err := s.Get(args[0])
	if err != nil {
		return err
	}
	if p.Status == improve.StatusScheduled {
		fmt.Printf("%s already scheduled as job %s\n", p.ID, p.JobID)
		return nil
	}
	if p.Status != improve.StatusApproved {
		return fmt.Errorf("%w: %s is %s, not approved", improve.ErrBadStatus, p.ID, p.Status)
	}
	return schedule(s, p)
}

func planInstructions(p improve.Proposal, jid string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `This job comes from an approved improvement proposal
(docs/improve-loop.md). Nathan approved it — plan the work it describes
and drive it toward done.

Proposal %s — %s (area: %s)

Why:
%s

What to change:
%s

Do:
1. jarvis-improve show %s for the full record (note included).
2. Read the specs/docs for the affected services; verify the problem
   still exists on the live system before building anything.
3. Plan it: if it spans rounds, break it into phases and schedule the
   follow-up jobs (jarvis-jobs add) — the approval covers this work,
   do not re-ask.
4. Implement what fits this round under normal PR rules: branch,
   build/vet/test green, no notes/** commits, gh-pr-wait exit 0,
   Discord notify with the PR link.
5. jarvis-notes add done "improve plan %s: <outcome>" and write the
   conversation note.
6. jarvis-jobs finish %s 0
`, p.ID, p.Title, orDash(p.Area), p.Why, p.Proposal, p.ID, p.ID, jid)
	return b.String()
}