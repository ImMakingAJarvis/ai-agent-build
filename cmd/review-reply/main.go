// review-reply records the coder's answer to one finding in a local PR
// review round.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewround"
)

const usage = `usage: review-reply <pr> --finding F1 --fixed "what" | --rejected "why"`

// run answers one finding in the requested review round. A round of zero
// selects the newest round directory present for the pull request.
func run(args []string, share string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	pr, err := strconv.Atoi(args[0])
	if err != nil || pr <= 0 {
		return errors.New(usage)
	}

	fs := flag.NewFlagSet("review-reply", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	finding := fs.String("finding", "", "finding ID from the verdict")
	fixed := fs.String("fixed", "", "what was fixed")
	rejected := fs.String("rejected", "", "why the finding was rejected")
	roundFlag := fs.Int("round", 0, "round number (0 selects the newest)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New(usage)
	}

	if (*fixed == "" && *rejected == "") || (*fixed != "" && *rejected != "") {
		return errors.New("review-reply: give exactly one of --fixed or --rejected")
	}
	id := strings.TrimSpace(*finding)
	if id == "" {
		return errors.New("review-reply: --finding is required")
	}

	round := *roundFlag
	if round == 0 {
		round, err = newestRound(share, pr)
		if err != nil {
			return err
		}
	} else if round < 0 {
		return errors.New(usage)
	}

	dir := reviewround.Dir(share, pr, round)
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("review-reply: no round for PR %d", pr)
		}
		return fmt.Errorf("review-reply: stat round: %w", err)
	}

	verdict, err := reviewround.ReadVerdict(dir)
	if err != nil {
		return fmt.Errorf("review-reply: read verdict: %w", err)
	}
	known := false
	for _, comment := range verdict.Comments {
		if comment.ID == id {
			known = true
			break
		}
	}
	if !known {
		return fmt.Errorf("review-reply: no finding %s in round %d", id, round)
	}

	resp, err := reviewround.ReadResponse(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("review-reply: read response: %w", err)
		}
		resp = reviewround.Response{}
	}
	req, err := reviewround.ReadRequest(dir)
	if err != nil {
		return fmt.Errorf("review-reply: read request: %w", err)
	}
	resp.PR = req.PR
	resp.Round = req.Round
	resp.HeadSHA = req.HeadSHA

	outcome, text := "fixed", *fixed
	if *rejected != "" {
		outcome, text = "rejected", *rejected
	}
	if err := resp.Add(reviewround.Answer{Finding: id, Outcome: outcome, Text: text}); err != nil {
		return fmt.Errorf("review-reply: add answer: %w", err)
	}
	if err := reviewround.WriteResponse(dir, resp); err != nil {
		return fmt.Errorf("review-reply: write response: %w", err)
	}
	_, err = fmt.Fprintf(out, "answered %s: %s\n", id, outcome)
	return err
}

// newestRound returns the largest round-N directory under a PR's review
// directory. Other directory names are not review rounds.
func newestRound(share string, pr int) (int, error) {
	entries, err := os.ReadDir(filepath.Join(share, "review", fmt.Sprintf("pr-%d", pr)))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, fmt.Errorf("review-reply: no round for PR %d", pr)
		}
		return 0, fmt.Errorf("review-reply: list rounds: %w", err)
	}

	newest := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "round-") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(name, "round-"))
		if err == nil && n > newest {
			newest = n
		}
	}
	if newest == 0 {
		return 0, fmt.Errorf("review-reply: no round for PR %d", pr)
	}
	return newest, nil
}

func main() {
	share := os.Getenv("JARVIS_SHARE")
	if share == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		share = filepath.Join(home, ".local", "share", "jarvis")
	}
	if err := run(os.Args[1:], share, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
