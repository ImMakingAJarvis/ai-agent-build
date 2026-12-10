// ledger.go wires the unified memory budget into the daemon (card
// m7-3h): buildLedger builds the ledger from config.memory (cards
// m7-3a, m7-3f) with the store's EvictRAM (card m7-3e) as the snapshot
// evictor and ledger.Forget (card m7-3d) as the weight evictor, and a
// feed goroutine that each tick mirrors the store's snapshot holders
// into the ledger and tracks the engine's model weights.
package main

import (
	"context"
	"os"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/ledger"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/snaptier"
)

// buildLedger wires the unified memory budget. A zero cap (the key is
// off) returns nil and leaves the store's own cap (M7.2) in charge.
func buildLedger(cfg config.Config, eng engine.Engine, store *snaptier.Store,
	reg prometheus.Registerer, tick time.Duration) *ledger.Ledger {
	if cfg.Memory.CapMB <= 0 {
		return nil
	}
	l := ledger.New(int64(cfg.Memory.CapMB)<<20, ledger.Evictors{
		Snapshot: snapshotEvictor(store),
		Weight:   ledger.Forget,
	})
	if store != nil {
		// The unified budget owns the snapshot tier now: the store's
		// own pass (card m7-2c) steps aside.
		store.SetCap(0)
	}
	ledger.Register(l, reg)
	// The feed goroutine runs on tick for the life of the daemon; it is
	// stopped through the done channel, which the process exit supersedes
	// (the daemon has no other teardown that reaches here).
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(tick)
		defer ticker.Stop()
		var lastModel string
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				feedSnapshots(l, store)
				feedWeights(l, eng, &lastModel)
			}
		}
	}()
	return l
}

// snapshotEvictor is the ledger's snapshot evictor: the store's
// EvictRAM (card m7-3e), or nil when tiering is off (no store) — the
// pass skips a nil evictor, and there are no snapshot holders to evict
// anyway.
func snapshotEvictor(store *snaptier.Store) func(string) (int64, error) {
	if store == nil {
		return nil
	}
	return store.EvictRAM
}

// feedSnapshots mirrors the store's tracked names into l, one
// KindSnapshot holder per name: the holder's touch is the store's,
// except for a waiting name, which gets the zero time so the pass
// evicts it before any non-waiting one (the card m7-2e rule, carried
// into the ledger's order). Names the store no longer tracks are
// dropped. A nil store (tiering off) is a no-op.
func feedSnapshots(l *ledger.Ledger, store *snaptier.Store) {
	if store == nil {
		return
	}
	holders := store.Holders()
	current := make(map[string]bool, len(holders))
	for _, h := range holders {
		current[h.Name] = true
		touch := h.Touch
		if h.Waiting {
			touch = time.Time{}
		}
		l.Put(ledger.Holder{
			Name:     h.Name,
			Kind:     ledger.KindSnapshot,
			Bytes:    h.Bytes,
			Touch:    touch,
			Fallback: h.Fallback,
		})
	}
	for _, h := range l.Holders() {
		if h.Kind == ledger.KindSnapshot && !current[h.Name] {
			l.Drop(h.Name)
		}
	}
}

// feedWeights tracks the engine's model in l. The resident model is
// pinned (Resident: never a victim) with the size the engine reports;
// a model that is swapped out, or a resident model whose engine went
// down (e.g. the swap window), is Put with Resident false, so its
// page-cache pages are reclaimable. When the ledger already holds the
// current model as Resident the holder is left alone, so the resident
// weight does not churn the LRU. lastModel is the path the last tick
// saw the engine report; only the feed goroutine touches it.
func feedWeights(l *ledger.Ledger, eng engine.Engine, lastModel *string) {
	info, err := eng.Info(context.Background())
	if err != nil {
		// The engine is down (e.g. the swap window): the tracked
		// resident model's pages are reclaimable now.
		if *lastModel != "" {
			l.Put(weightHolder(*lastModel))
		}
		return
	}
	if info.ModelFile != *lastModel {
		if *lastModel != "" {
			// Swapped out: the old model's pages are reclaimable.
			l.Put(weightHolder(*lastModel))
		}
		*lastModel = info.ModelFile
	}
	// First sight, or the engine came back from a swap window: pin the
	// current model when the ledger does not hold it as Resident yet.
	for _, h := range l.Holders() {
		if h.Name == info.ModelFile && h.Resident {
			return
		}
	}
	l.Put(ledger.Holder{
		Name:     info.ModelFile,
		Kind:     ledger.KindWeight,
		Bytes:    info.ModelBytes,
		Touch:    time.Now(),
		Resident: true,
		Fallback: true,
	})
}

// weightHolder is one non-resident weight holder: the file on disk is
// the fallback, the stat size the bytes (0 when the path is not
// visible here), and the zero touch makes it the coldest weight.
func weightHolder(path string) ledger.Holder {
	return ledger.Holder{
		Name:     path,
		Kind:     ledger.KindWeight,
		Bytes:    statBytes(path),
		Touch:    time.Time{},
		Resident: false,
		Fallback: true,
	}
}

// statBytes is the size of path, 0 when it cannot be stat'ed.
func statBytes(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}
