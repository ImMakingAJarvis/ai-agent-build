//go:build darwin

package agentjob

// macOS portability shim. darwin's syscall.SysProcAttr has no Pdeathsig —
// that is the Linux PR_SET_PDEATHSIG mechanism — so setChildSysProcAttr is
// a documented no-op here: attr stays zero, the child joins the parent's
// process group, and there is no death signal. killChild can therefore
// only kill the direct pid; a killed round's grandchildren may survive on
// macOS. The package still builds and tests there — the orphan-proofing
// guarantee (own process group + group kill) is Linux-only, which is where
// the runner actually runs.

import (
	"log"
	"os/exec"
	"syscall"
)

// setChildSysProcAttr is a no-op on darwin; see the comment above.
func setChildSysProcAttr(attr *syscall.SysProcAttr) {
	// Deliberately empty — darwin has no Pdeathsig and joining a fresh
	// group here would make killChild's pid-only kill miss descendants
	// the same way it does on Linux without Setpgid. Leave attr untouched.
}

// killChild kills the driver child's single pid (no process group on
// darwin — setChildSysProcAttr is a no-op there).
func killChild(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := cmd.Process.Kill(); err != nil {
		log.Printf("agentjob: kill %d: %v", cmd.Process.Pid, err)
	}
}