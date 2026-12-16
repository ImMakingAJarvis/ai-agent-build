package main

import (
	"flag"
	"fmt"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// cmdAsk is "jarvis-jobs ask <id> <question> [--done TEXT]": park the
// running job on a question to its owner. jarvis-chat sends it.
func cmdAsk(store *agentjob.Store, args []string) error {
	const usage = `usage: jarvis-jobs ask <id> "question" [--done TEXT]`
	if len(args) < 2 {
		return fmt.Errorf(usage)
	}
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	done := fs.String("done", "", "what this round finished so far")
	if err := fs.Parse(args[2:]); err != nil {
		return err
	}
	q, err := store.Ask(args[0], args[1], *done)
	if err != nil {
		return err
	}
	fmt.Printf("asked %s: the job now waits for the owner. End this round.\n", q.ID)
	return nil
}
