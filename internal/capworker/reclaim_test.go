// The overcommit of 2026-12-22, end to end over a real ledger: workers
// granted while the brain was out must hand their leases back once it is
// home, without a job losing its lease and without a grant/yield loop.
package capworker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http/httptest"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/resources"
)

const (
	testGPUMB   = 24564 // the 4090
	testBrainMB = 23022 // the brain's process, measured 2026-12-22
)

// reclaimRig is a ledger behind resourced's HTTP API.
type reclaimRig struct {
	t      *testing.T
	ledger *resources.Ledger
	url    string
}

func newReclaimRig(t *testing.T) *reclaimRig {
	ledger := resources.New(resources.Device{Name: resources.DeviceGPU, Present: true, VRAMTotalMB: testGPUMB})
	srv := httptest.NewServer(newFakeResourced(ledger))
	t.Cleanup(srv.Close)
	return &reclaimRig{t: t, ledger: ledger, url: srv.URL}
}

func (r *reclaimRig) worker(capability string, vramMB int64, h Handler, unload func(context.Context) error) *Worker {
	return New(Config{
		Cap: capability, Name: capability + "@gpu/test", Location: "gpu",
		LeaseBroker: NewResourcedBroker(r.url),
		LeaseSpec:   LeaseSpec{Holder: capability + "@gpu/test", Capability: capability, Device: "gpu", VRAMMB: vramMB},
		LeasePollS:  time.Second,
		IdleS:       time.Hour,
		Unload:      unload,
		Handler:     h,
		Measurer:    func(context.Context) (int64, error) { return 0, errors.New("no gpu") },
		OutDirBase:  r.t.TempDir(),
		Log:         log.New(io.Discard, "", 0),
	})
}

// poll runs one lease poll, past the one-call-per-interval limit.
func poll(w *Worker) {
	w.lease.mu.Lock()
	w.lease.askedAt = time.Time{}
	w.lease.mu.Unlock()
	w.leasePoll(context.Background())
}

func (r *reclaimRig) gpuMB() int64 {
	var sum int64
	for _, l := range r.ledger.ActiveLeases() {
		sum += l.VRAMMB
	}
	return sum
}

func TestIdleWorkersYieldWhenBrainReturns(t *testing.T) {
	r := newReclaimRig(t)
	r.ledger.RefreshBrainLease(0) // the window is open
	unloads := 0
	unload := func(context.Context) error { unloads++; return nil }
	small := r.worker("llm.small", 5500, fakeHandler{}, unload)
	describe := r.worker("image.describe", 3244, fakeHandler{}, unload)
	workers := []*Worker{small, describe}
	for _, w := range workers {
		poll(w)
		if !w.lease.holding() {
			t.Fatalf("%s: not granted with the brain out", w.cfg.Cap)
		}
	}
	// llm.small already idle-unloaded and was granted again in the same
	// window: the state the leaked leases were in.
	small.loaded.Store(false)
	lost := small.lease.lost()

	r.ledger.RefreshBrainLease(testBrainMB) // the window closed
	for _, w := range workers {
		poll(w)
	}
	if got := r.gpuMB(); got > testGPUMB {
		t.Fatalf("GPU leases total %d MB with the brain back, the card has %d", got, testGPUMB)
	}
	if unloads != 1 {
		t.Errorf("unloads = %d, want 1 (only image.describe was still loaded)", unloads)
	}
	select {
	case <-lost:
	default:
		t.Error("the consumer was not told to stop")
	}

	// They re-ask once, queue, and stay there: no grant/yield loop.
	for i := 0; i < 5; i++ {
		for _, w := range workers {
			poll(w)
		}
		r.ledger.Reevaluate()
	}
	queued := r.ledger.Queued()
	if len(queued) != 2 || r.gpuMB() != testBrainMB {
		t.Fatalf("queue = %+v, GPU leases %d MB; want both workers queued behind the brain", queued, r.gpuMB())
	}
	if last := queued[1].ID; last != "l5" {
		t.Errorf("last lease id = %s, want l5 (one re-ask per worker)", last)
	}

	// The next window grants the queued requests.
	r.ledger.RefreshBrainLease(0)
	r.ledger.Reevaluate()
	for _, w := range workers {
		poll(w)
		if !w.lease.holding() {
			t.Errorf("%s: not granted in the next window", w.cfg.Cap)
		}
	}
}

func TestWorkerThatFitsKeepsItsLease(t *testing.T) {
	r := newReclaimRig(t)
	r.ledger.RefreshBrainLease(0)
	w := r.worker("llm.small", 5500, fakeHandler{}, nil)
	poll(w)
	r.ledger.RefreshBrainLease(18000) // a smaller brain: both fit
	poll(w)
	if !w.lease.holding() {
		t.Fatal("a lease that fits beside the brain was handed back")
	}
}

func TestBusyWorkerKeepsItsLeaseUntilDone(t *testing.T) {
	r := newReclaimRig(t)
	r.ledger.RefreshBrainLease(0)
	started, finish := make(chan struct{}), make(chan struct{})
	w := r.worker("llm.small", 5500, fakeHandler{side: func(queue.Message) {
		close(started)
		<-finish
	}}, func(context.Context) error { return nil })
	poll(w)

	deliver := func(corr string) *fakeAck {
		body, err := json.Marshal(queue.Message{CorrelationID: corr, Capability: "llm.small", OutDir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		fa := &fakeAck{}
		w.handle(context.Background(), amqp.Delivery{Body: body, Acknowledger: fa})
		return fa
	}
	done := make(chan *fakeAck)
	go func() { done <- deliver("c1") }()
	<-started
	r.ledger.RefreshBrainLease(testBrainMB)
	poll(w)
	if !w.lease.holding() || !w.isLoaded() {
		t.Error("a worker running a job lost its lease or its model")
	}
	close(finish)
	if fa := <-done; !fa.acked {
		t.Error("the running job was not finished")
	}

	poll(w)
	if w.lease.holding() || w.isLoaded() || r.gpuMB() != testBrainMB {
		t.Errorf("after the job: holding %v, loaded %v, GPU leases %d MB", w.lease.holding(), w.isLoaded(), r.gpuMB())
	}
	// A message that was already on its way is requeued, not run.
	if fa := deliver("c2"); !fa.nacked {
		t.Error("a delivery after the yield was not requeued")
	}
}

func TestFailedUnloadKeepsTheLease(t *testing.T) {
	r := newReclaimRig(t)
	r.ledger.RefreshBrainLease(0)
	err := errors.New("stuck")
	w := r.worker("llm.small", 5500, fakeHandler{}, func(context.Context) error { return err })
	poll(w)
	r.ledger.RefreshBrainLease(testBrainMB)
	poll(w)
	if !w.lease.holding() {
		t.Fatal("the lease went while the model is still in VRAM")
	}
	err = nil
	poll(w)
	if w.lease.holding() {
		t.Error("the next poll did not retry the unload")
	}
}
