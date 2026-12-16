//go:build linux

package agentjob

// Child-process lifecycle on Linux: every driver child runs in its own
// process group and carries a death signal.
//
// Why Pdeathsig alone is not enough (why Setpgid + group kill too):
//
//   - Pdeathsig kills only the DIRECT child of the exec. A driver round is
//     a shell: agent-local/claude spawns tool subprocesses of its own, and
//     killing the driver's pid leaves those grandchildren orphaned to init,
//     still burning CPU/GPU — exactly the leak this file exists to stop.
//     Setpgid puts the child AND every descendant that does not setsid()
//     into one group (pgid == child pid), so killChild reaps the whole tree
//     with a single syscall.
//   - Pdeathsig fires only when the parent THREAD exits. It does nothing on
//     the cancellation paths where the runner stays alive and kills the
//     round (!restart, dashboard Stop, pause, time budget, ctx cancel):
//     the kernel delivers the signal when the creating thread terminates,
//     not when we decide the round is over. Those paths need the explicit
//     group kill in killChild.
//   - In Go the "parent" is an arbitrary, migratable runtime thread, so the
//     Pdeathsig guarantee rides on a thread the runtime may reuse or move —
//     fine as a backstop for runner death, too subtle to rely on alone.
//
// So: Pdeathsig backstops runner death, Setpgid + killChild cover every
// cancellation path and the whole process tree.

import (
	"log"
	"os/exec"
	"syscall"
)

// setChildSysProcAttr prepares attr for a driver child: its own process
// group (so killChild can take the whole tree) and SIGKILL when the runner
// process dies (so a killed runner never leaves a round behind).
func setChildSysProcAttr(attr *syscall.SysProcAttr) {
	attr.Setpgid = true
	attr.Pdeathsig = syscall.SIGKILL
}

// killChild SIGKILLs a driver child's whole process group (pgid == child
// pid, because setChildSysProcAttr set Setpgid) and falls back to killing
// the single pid if the group kill fails, so the direct child dies even
// when the kernel refuses the group signal. Callers must only use this
// while the child is meant to be dead: after Wait has reaped it the pgid
// may name an unrelated group.
func killChild(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil {
		log.Printf("agentjob: group-kill %d: %v (falling back to pid kill)", pid, err)
		if err := cmd.Process.Kill(); err != nil {
			log.Printf("agentjob: kill %d: %v", pid, err)
		}
	}
}