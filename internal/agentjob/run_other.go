//go:build !linux

// The driver child's process attributes (card pgq-14).
package agentjob

import (
	"os/exec"
)

// setDriverProcAttr is a no-op off linux: Pdeathsig and per-child process
// groups are Linux kernel features. The M1 plan handles the darwin gap
// (the card's words); nothing else changes — the signal watcher still
// kills the round on a stop signal.
func setDriverProcAttr(cmd *exec.Cmd) {}
