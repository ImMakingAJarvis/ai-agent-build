package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// cmdSkip closes a job the round is not going to do — `skip <id> [reason...]`.
//
// The reason is the point of the command: a skipped job otherwise says only
// that it was skipped, and the next round that stumbles on it (or the owner
// reading the queue site) has to rediscover why. 2026-12-15 (plan task t13):
// a round found its job was a duplicate of another job whose PR was already
// open, had no sanctioned way to say so, and ran `finish <id> 1` instead —
// which the error queue reads as a dead round and files a fix job for. The
// fix job then re-derived the same "it is a duplicate" conclusion and burned
// another round.
//
// Skipped is a terminal, non-error status (internal/errq files a fix job only
// for Failed), so closing a duplicate here keeps the queue quiet and the
// reason on the record. SetStatus replaces the whole state file, so the
// fields worth keeping (driver, timings, power) are carried over.
func cmdSkip(store *agentjob.Store, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: jarvis-jobs skip <id> [reason...]")
	}
	j, err := store.Get(args[0])
	if err != nil {
		return err
	}
	st := j.State
	reason := strings.TrimSpace(strings.Join(args[1:], " "))
	if reason != "" {
		st.Summary = reason
	}
	st.Status = agentjob.Skipped
	st.WaitReason, st.WaitNote, st.WaitingSince = "", "", ""
	st.DepBlock = ""
	if st.FinishedAt == "" {
		st.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := store.SetStatus(j.ID, st); err != nil {
		return err
	}
	if reason == "" {
		fmt.Printf("==> job %s skipped\n", j.ID)
		return nil
	}
	fmt.Printf("==> job %s skipped: %s\n", j.ID, reason)
	return nil
}