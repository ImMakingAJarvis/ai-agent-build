package lease

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestNewRejectsNonPositiveCapacity(t *testing.T) {
	for _, c := range []int{0, -1} {
		l, err := New(c)
		if l != nil || err == nil {
			t.Fatalf("New(%d) = %v, %v; want nil and an error", c, l, err)
		}
		if !errors.Is(err, ErrCapacity) {
			t.Errorf("New(%d) error %v, want ErrCapacity", c, err)
		}
	}
}

type acquireResult struct {
	rel func()
	err error
}

// acquireIn runs Acquire(name) in a goroutine and returns its result
// channel, so the test can tell whether it blocked or got in.
func acquireIn(t *testing.T, l *Ledger, ctx context.Context, name string) <-chan acquireResult {
	t.Helper()
	ch := make(chan acquireResult, 1)
	go func() {
		rel, err := l.Acquire(ctx, name)
		ch <- acquireResult{rel: rel, err: err}
	}()
	return ch
}

// waitUntil polls cond until it holds or the deadline passes.
func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for condition")
}

func sameStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// The card's core behavior: acquires up to the capacity go in at once,
// the next Acquire blocks, and the first release hands its unit to the
// oldest waiter — FIFO, not first-come-first-served at the door.
func TestAcquireFIFO(t *testing.T) {
	ctx := context.Background()
	l, err := New(2)
	if err != nil {
		t.Fatal(err)
	}
	ra, err := l.Acquire(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	rb, err := l.Acquire(ctx, "b")
	if err != nil {
		t.Fatal(err)
	}
	// c joins the queue first, then d — the waits are observed before
	// the next goroutine starts, so the order is pinned.
	cRes := acquireIn(t, l, ctx, "c")
	waitUntil(t, func() bool { return l.Waiters() == 1 })
	dRes := acquireIn(t, l, ctx, "d")
	waitUntil(t, func() bool { return l.Waiters() == 2 })

	// a's release hands its unit to c, the oldest waiter — not to d.
	ra()
	rc := <-cRes
	if rc.err != nil {
		t.Fatalf("c: %v", rc.err)
	}
	select {
	case <-dRes:
		t.Fatal("d unblocked before c released")
	default:
	}
	if got := l.Holders(); !sameStrings(got, []string{"b", "c"}) {
		t.Errorf("Holders after a's release = %v, want [b c]", got)
	}

	// c's release then hands its unit to d.
	rc.rel()
	dr := <-dRes
	if dr.err != nil {
		t.Fatalf("d: %v", dr.err)
	}
	if got := l.Holders(); !sameStrings(got, []string{"b", "d"}) {
		t.Errorf("Holders after c's release = %v, want [b d]", got)
	}
	rb()
	dr.rel()
	if got, w := l.Holders(), l.Waiters(); len(got) != 0 || w != 0 {
		t.Errorf("at the end Holders = %v, Waiters = %d; want empty and 0", got, w)
	}
}

// A ctx cancel while waiting returns an error wrapping the ctx error
// and leaves the ledger unchanged.
func TestCancelWhileWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	l, err := New(1)
	if err != nil {
		t.Fatal(err)
	}
	ra, err := l.Acquire(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	res := acquireIn(t, l, ctx, "c")
	waitUntil(t, func() bool { return l.Waiters() == 1 })
	cancel()
	got := <-res
	if got.err == nil || !errors.Is(got.err, context.Canceled) {
		t.Fatalf("cancelled Acquire err = %v, want context.Canceled", got.err)
	}
	if gotH := l.Holders(); !sameStrings(gotH, []string{"a"}) {
		t.Errorf("Holders after cancel = %v, want [a]", gotH)
	}
	if w := l.Waiters(); w != 0 {
		t.Errorf("Waiters after cancel = %d, want 0", w)
	}
	// a's lease is untouched by the cancel: it still frees its unit.
	ra()
	if gotH := l.Holders(); len(gotH) != 0 {
		t.Errorf("Holders after a's release = %v, want []", gotH)
	}
}

// A second call to a release is a no-op: it frees nothing more, so
// exactly one unit comes back, not two.
func TestDoubleReleaseIsNoOp(t *testing.T) {
	ctx := context.Background()
	l, err := New(2)
	if err != nil {
		t.Fatal(err)
	}
	ra, err := l.Acquire(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	rb, err := l.Acquire(ctx, "b")
	if err != nil {
		t.Fatal(err)
	}
	ra()
	ra() // the second call frees nothing

	// Exactly one unit is free now: c takes it at once and d blocks.
	// Had the double release freed two units, d would not block and
	// waitUntil below would time out.
	rc, err := l.Acquire(ctx, "c")
	if err != nil {
		t.Fatal(err)
	}
	dRes := acquireIn(t, l, ctx, "d")
	waitUntil(t, func() bool { return l.Waiters() == 1 })
	if got := l.Holders(); !sameStrings(got, []string{"b", "c"}) {
		t.Errorf("Holders = %v, want [b c]", got)
	}
	rc()
	dr := <-dRes
	if dr.err != nil {
		t.Fatalf("d: %v", dr.err)
	}
	rb()
	dr.rel()
}

// The same name may hold two units at once; one release frees exactly
// one of them.
func TestSameNameHoldsTwoUnits(t *testing.T) {
	ctx := context.Background()
	l, err := New(2)
	if err != nil {
		t.Fatal(err)
	}
	r1, err := l.Acquire(ctx, "x")
	if err != nil {
		t.Fatal(err)
	}
	r2, err := l.Acquire(ctx, "x")
	if err != nil {
		t.Fatalf("second unit for x: %v", err)
	}
	if got := l.Holders(); !sameStrings(got, []string{"x", "x"}) {
		t.Errorf("Holders = %v, want [x x]", got)
	}
	r1()
	if got := l.Holders(); !sameStrings(got, []string{"x"}) {
		t.Errorf("Holders after one release = %v, want [x]", got)
	}
	r2()
	if got := l.Holders(); len(got) != 0 {
		t.Errorf("Holders after the second release = %v, want []", got)
	}
}

// Holders and Waiters reflect the ledger's state as it moves: sorted
// holders, a queue that grows and drains in wait order.
func TestHoldersAndWaiters(t *testing.T) {
	ctx := context.Background()
	l, err := New(3)
	if err != nil {
		t.Fatal(err)
	}
	rm, err := l.Acquire(ctx, "m")
	if err != nil {
		t.Fatal(err)
	}
	rz, err := l.Acquire(ctx, "z")
	if err != nil {
		t.Fatal(err)
	}
	rA, err := l.Acquire(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if got := l.Holders(); !sameStrings(got, []string{"a", "m", "z"}) {
		t.Errorf("Holders = %v, want [a m z] sorted", got)
	}
	if w := l.Waiters(); w != 0 {
		t.Errorf("Waiters = %d, want 0", w)
	}

	// The capacity is full: c queues first, then d.
	cRes := acquireIn(t, l, ctx, "c")
	waitUntil(t, func() bool { return l.Waiters() == 1 })
	dRes := acquireIn(t, l, ctx, "d")
	waitUntil(t, func() bool { return l.Waiters() == 2 })

	rm()
	rc := <-cRes
	if rc.err != nil {
		t.Fatalf("c: %v", rc.err)
	}
	if got := l.Holders(); !sameStrings(got, []string{"a", "c", "z"}) {
		t.Errorf("Holders after m's release = %v, want [a c z]", got)
	}
	if w := l.Waiters(); w != 1 {
		t.Errorf("Waiters = %d, want 1 (d)", w)
	}
	rA()
	dr := <-dRes
	if dr.err != nil {
		t.Fatalf("d: %v", dr.err)
	}
	if w := l.Waiters(); w != 0 {
		t.Errorf("Waiters = %d, want 0", w)
	}
	rz()
	rc.rel()
	dr.rel()
	if got := l.Holders(); len(got) != 0 {
		t.Errorf("Holders at the end = %v, want []", got)
	}
}
