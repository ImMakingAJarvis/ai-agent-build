// claim.go — the scheduler's claim (card ELR-113, M4.4c): loopd takes
// ready loop jobs itself, straight from the store.
package loop

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// ClaimNext takes the next ready loop job from the store: NextLoop picks
// it (the picker skips exactly the jobs agent-run can take), ClaimLoop
// claims it for this runtime under the store's lock, and Submit starts
// it. It returns "" when no loop job is ready.
//
// The claim is GATED (card pgq-19): with a claim poll configured, the
// attempt runs only when a doorbell has rung (WantClaim — the dispatch.
// loop.* consumer in loopd), when loop_claim_poll has passed since the
// last attempt, or when one of the loop's tasks ended (Step's tick-done
// path). A poll of 0 keeps the pre-pgq-19 behaviour: an attempt on every
// idle scheduler wake. Every attempt that runs is counted in
// loopd_claim_attempts_total.
//
// The FIRST claim of a runtime runs Recover (recover.go) over every job
// before anything is claimed: a restart never offers a job whose last
// tick left an op in flight, because those ops are adopted or finished
// first (card ELR-113 — recover always happens before the first claim).
func (l *Loop) ClaimNext() (string, error) {
	if !l.gate.allow() {
		return "", nil
	}
	l.deps.Metrics.noteClaimAttempt()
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
	// The cutover: a store-claimed loop job (chat, ingest) arrives
	// without a worktree — only the API submit path creates one. Cut it
	// after claiming, so a failed create cannot leave a dangling
	// branch that jams the next tick's create; the job stays claimed
	// and the startup Recover adopts it. The path is recorded on the
	// spec so the checkout survives a restart.
	if j.Spec.Workspace == "" && l.deps.NewWorkspace != nil {
		branch := j.Spec.Branch
		if branch == "" {
			branch = "loop/" + j.ID
		}
		base := l.deps.WorkspaceBase
		if base == "" {
			base = "HEAD"
		}
		path, err := l.deps.NewWorkspace(context.Background(), j.ID, branch, base)
		if err != nil {
			return "", fmt.Errorf("claim %s: worktree: %w", j.ID, err)
		}
		if err := l.deps.Store.SetWorkspace(j.ID, path); err != nil {
			return "", fmt.Errorf("claim %s: record workspace: %w", j.ID, err)
		}
	}
	if err := l.Submit(j.ID); err != nil {
		return "", err
	}
	return j.ID, nil
}

// WantClaim rings the claim doorbell from outside the scheduler (card
// pgq-19): loopd's dispatch.loop.* consumer calls it when jobsd's outbox
// relay says a loop job may be ready. It sets the wanted flag and, when
// the daemon handed the gate a wake channel (Deps.ClaimWake), pokes the
// scheduler so the claim runs at once instead of after the idle sleep.
func (l *Loop) WantClaim() { l.gate.want() }

// claimGate bounds how often ClaimNext runs (card pgq-19). Before this
// card the scheduler took a claim attempt on every idle wake — at the
// 200ms poll floor that is up to 300 store polls a minute against a
// queue that is usually empty. The gate lets an attempt through when a
// doorbell has rung (wanted), when the poll interval has passed since
// the last attempt, or on the very first attempt (a daemon starting with
// ready jobs in the store must not wait a whole interval); a poll of 0
// disables the gate entirely — the legacy "attempt on every idle wake"
// behaviour the pre-pgq-19 code had, which the tests rely on.
type claimGate struct {
	mu   sync.Mutex
	poll time.Duration    // 0 = gate off (legacy: every wake claims)
	now  func() time.Time // the clock the poll interval is measured with
	wake chan struct{}    // optional scheduler wake (Deps.ClaimWake, buffered 1)

	wanted bool      // a doorbell (or an ended task) asked for a claim
	last   time.Time // when the last attempt ran; zero = never
}

// allow reports whether a claim attempt may run now, consuming one rung
// of the doorbell when it does.
func (g *claimGate) allow() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.poll <= 0 {
		return true // gate off: legacy behaviour
	}
	now := time.Now
	if g.now != nil {
		now = g.now
	}
	if g.wanted {
		g.wanted = false
		g.last = now()
		return true
	}
	if g.last.IsZero() || now().Sub(g.last) >= g.poll {
		g.last = now()
		return true
	}
	return false
}

// want rings the doorbell: the next allow() passes at once, and the
// scheduler (if it has a wake channel) stops sleeping now. The send is
// non-blocking — a scheduler already awake does not need a second poke,
// and a full channel means exactly that.
func (g *claimGate) want() {
	g.mu.Lock()
	g.wanted = true
	g.mu.Unlock()
	if g.wake != nil {
		select {
		case g.wake <- struct{}{}:
		default:
		}
	}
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
