// claim.go — the scheduler's claim (card ELR-113, M4.4c): loopd takes
// ready loop jobs itself, straight from the store.
package loop

import (
	"strconv"
	"sync"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// ClaimNext takes the next ready loop job from the store: NextLoop picks
// it (the picker skips exactly the jobs agent-run can take), ClaimLoop
// claims it for this runtime under the store's lock, and Submit starts
// it. It returns "" when no loop job is ready.
//
// The FIRST claim of a runtime runs Recover (recover.go) over every job
// before anything is claimed: a restart never offers a job whose last
// tick left an op in flight, because those ops are adopted or finished
// first (card ELR-113 — recover always happens before the first claim).
func (l *Loop) ClaimNext() (string, error) {
	if err := l.bootRecover(); err != nil {
		return "", err
	}
	j, err := l.deps.Store.NextLoop()
	if err != nil {
		return "", err
	}
	if j == nil {
		return "", nil
	}
	round := "loopd-" + strconv.FormatInt(l.deps.Now().UnixNano(), 10)
	if _, err := l.deps.Store.ClaimLoop(j.ID, round); err != nil {
		return "", err
	}
	if err := l.Submit(j.ID); err != nil {
		return "", err
	}
	return j.ID, nil
}

// bootDone tracks which Loop values have run their startup Recover. The
// guard is a map rather than a process-wide sync.Once: a test builds
// many Loops in one process, and each must recover on its own first
// claim. It is a package variable rather than a field on Loop because
// this card touches only claim.go, tick.go and the Step in loop.go. The
// claim path runs one at a time — the scheduler takes one tick at a
// time — so the check-and-set below needs no more than this mutex.
var (
	bootMu   sync.Mutex
	bootDone = map[*Loop]struct{}{}
)

// bootRecover runs the startup Recover (recover.go) once per Loop,
// before the Loop's first claim.
func (l *Loop) bootRecover() error {
	bootMu.Lock()
	_, done := bootDone[l]
	bootMu.Unlock()
	if done {
		return nil
	}
	jobs, err := l.deps.Store.List()
	if err != nil {
		return err
	}
	// Only loop jobs: the runtime recovers and ticks loop work, and the
	// recover tail submits ready jobs straight into the ready list — a
	// local-driver job recovered here would be ticked by loopd instead
	// of agent-run (the mutual exclusion NextLoop/NextExcluding keep).
	ids := make([]string, 0, len(jobs))
	for _, j := range jobs {
		if j.Driver == agentjob.DriverLoop {
			ids = append(ids, j.ID)
		}
	}
	if err := l.Recover(ids); err != nil {
		return err
	}
	bootMu.Lock()
	bootDone[l] = struct{}{}
	bootMu.Unlock()
	return nil
}
