//go:build linux

// The driver child's process attributes (card pgq-14).
package agentjob

import (
	"os/exec"
	"syscall"
)

// setDriverProcAttr puts the driver child in its own process group with
// SIGTERM on parent death: when the jarvis-jobs process running a round
// dies — crash, OOM, or a lease kill that only reaches the direct child —
// the kernel terminates the driver too, instead of leaving an orphaned
// round burning tokens (and an engine slot) for a job nobody owns. Fields
// SysProcAttr already has are kept; only these two are set.
func setDriverProcAttr(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.SysProcAttr.Pdeathsig = syscall.SIGTERM
}
