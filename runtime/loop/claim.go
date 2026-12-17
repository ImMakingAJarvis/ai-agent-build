// claim.go — the scheduler's claim (card ELR-113, M4.4c): loopd takes
// ready loop jobs itself, straight from the store — plus the doorbell
// claim gate (queue-dispatch-contract): loopd claims only when a
// doorbell says work arrived, the poll fallback expires, or a task just
// finished, instead of polling the store on every idle sleep.
package loop

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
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
	if err := l.requeueOrphans(); err != nil {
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

// maxReclaims is how often one job's claim may be lost before the job
// fails: a claim that breaks every time (no worktree, say) must not loop.
const maxReclaims = 3

// requeueOrphans hands back claims nothing holds: a claimed loop job that
// is not in the ready list and not in a tick was lost (a restart, a claim
// that failed half way). It is set ready and, when it has its worktree,
// put straight back in the list: ClaimNext only runs on an empty list,
// which a busy loop may not reach for hours. A job that keeps getting
// lost fails after maxReclaims. Only the scheduler goroutine may call it:
// that is what makes an unlisted claim an abandoned one.
func (l *Loop) requeueOrphans() error {
	jobs, err := l.deps.Store.List()
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if j.Status != agentjob.Claimed || j.RanWith != agentjob.DriverLoop {
			continue
		}
		st := agentjob.State{Status: agentjob.Ready}
		l.mu.Lock()
		if j.ID == l.tickJob || slices.Contains(l.ready, j.ID) {
			l.mu.Unlock()
			continue
		}
		if l.reclaims == nil {
			l.reclaims = make(map[string]int)
		}
		l.reclaims[j.ID]++
		lost := l.reclaims[j.ID]
		l.mu.Unlock()
		if lost > maxReclaims {
			st = agentjob.State{Status: agentjob.Failed, RanWith: agentjob.DriverLoop,
				Error: fmt.Sprintf("claim lost %d times without a tick; see the loopd log", lost)}
		}
		if err := l.deps.Store.SetStatus(j.ID, st); err != nil {
			return err
		}
		log.Printf("loopd: claim on %s was lost: now %s", j.ID, st.Status)
		if st.Status == agentjob.Ready && (j.Spec.Workspace != "" || l.deps.NewWorkspace == nil) {
			if err := l.Submit(j.ID); err != nil {
				return err
			}
		}
	}
	return nil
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

// ClaimGate consumes the pool's dispatch doorbells — dispatch.<pool>.any
// and dispatch.<pool>.<node> — and raises an atomic claimWanted boolean
// when a message arrives. It is the doorbell half of the claim rule
// (queue-dispatch-contract): the scheduler claims a task only when a
// doorbell set claimWanted, the loop_claim_poll timeout expired, or a
// task loopd is running just ended; a doorbell also shortens the
// scheduler's idle sleep via WaitCh, so a wake is acted on promptly
// instead of after the next poll.
//
// A gate built with a nil conn (the broker was unreachable at start)
// still works as a plain wanted-flag: Wanted/WaitCh behave, no consumer
// runs, and the claim rule degrades to the poll timeout — the same
// contract the capability tool keeps when the broker is down.
type ClaimGate struct {
	claimWanted atomic.Bool

	conn *queue.Conn

	// wake is signalled on every doorbell: signal closes the current
	// channel and replaces it, so a scheduler parked on WaitCh wakes and
	// re-arms for the next one.
	mu   sync.Mutex
	wake chan struct{}

	cancel context.CancelFunc
}

// NewClaimGate starts the two doorbell consumers for pool/node on conn
// (each on its own goroutine, so one queue's failure never stalls the
// other) and returns the gate. ctx ends the consumers (the daemon's
// process context); conn == nil leaves the gate listener-less.
func NewClaimGate(ctx context.Context, pool, node string, conn *queue.Conn) *ClaimGate {
	g := &ClaimGate{conn: conn, wake: make(chan struct{})}
	if conn == nil {
		return g
	}
	ctx, g.cancel = context.WithCancel(ctx)
	for _, key := range []string{queue.DoorbellKey(pool, "any"), queue.DoorbellKey(pool, node)} {
		go g.listen(ctx, key)
	}
	return g
}

// listen declares and consumes one doorbell queue until ctx ends. A
// declare/consume failure (broker restart, channel gone) is logged and
// retried after a pause: the queue is declared idempotently, so a retry
// re-attaches without side effects.
func (g *ClaimGate) listen(ctx context.Context, key string) {
	qName := queue.QueueName(key)
	for ctx.Err() == nil {
		err := g.consume(ctx, key, qName)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("loopd: claim gate %s: %v (retrying)", qName, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

// consume attaches an autoAck consumer to the queue and raises
// claimWanted on every delivery. The deliveries channel closing (the
// broker dropped the consumer or the connection died) is an error, so
// listen retries with a fresh channel.
func (g *ClaimGate) consume(ctx context.Context, key, qName string) error {
	ch := g.conn.Channel()
	if ch == nil {
		return fmt.Errorf("no channel")
	}
	if err := queue.EnsureDispatchExchange(ch); err != nil {
		return err
	}
	if _, err := queue.DeclareDoorbellQueue(ch, key); err != nil {
		return err
	}
	dels, err := ch.ConsumeWithContext(ctx, qName, "", true, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("consume %s: %w", qName, err)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-dels:
			if !ok {
				return fmt.Errorf("consumer on %s closed", qName)
			}
			// The doorbell is a signal, not the work: arriving means
			// claimWanted, and the claim itself reads the store.
			g.claimWanted.Store(true)
			g.signal()
		}
	}
}

// Wanted reports whether a doorbell arrived since the last call and
// clears the flag — the claim rule's first trigger. It is a swap, so two
// claim decisions never both consume the same doorbell.
func (g *ClaimGate) Wanted() bool { return g.claimWanted.Swap(false) }

// WaitCh returns a channel signalled when the next doorbell arrives;
// each signal replaces the channel, so a consumer parks, wakes and
// re-arms. The scheduler selects on it beside its idle sleep.
func (g *ClaimGate) WaitCh() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.wake
}

func (g *ClaimGate) signal() {
	g.mu.Lock()
	old := g.wake
	g.wake = make(chan struct{})
	g.mu.Unlock()
	close(old)
}

// Close ends the gate's consumers (idempotent; a nil-conn gate has none).
func (g *ClaimGate) Close() {
	if g.cancel != nil {
		g.cancel()
	}
}

// orphanSweep is how often Step looks for claims the loop has lost.
const orphanSweep = time.Minute

// sweepOrphans runs requeueOrphans from Step, at most once per
// orphanSweep. Before boot recovery there is nothing to compare against.
func (l *Loop) sweepOrphans() error {
	bootMu.Lock()
	_, booted := bootDone[l]
	bootMu.Unlock()
	now := l.deps.Now()
	if !booted || now.Sub(l.lastSweep) < orphanSweep {
		return nil
	}
	l.lastSweep = now
	return l.requeueOrphans()
}
