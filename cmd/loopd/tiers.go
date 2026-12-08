// tiers.go is the snapshot tier wiring (cards m7-1i, m7-2f): buildTiers
// builds the two-tier store from the config, passes the RAM cap to the
// store and the approval-park hook to the loop, and hands the tiers to
// the slot managers.
package main

import (
	"log"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/snaptier"
)

// buildTiers builds the snapshot tier store the slot managers consult
// (card m7-1i) and the loop's SnapshotWaiting hook (card m7-2f). When
// cfg.Snapshot.DiskDir is empty — the default — tiering is off and it
// returns nil tiers, a nil hook and a no-op close, so the managers and
// the loop behave exactly as before the hooks existed. Otherwise it
// builds the store over the RAM slot dir and the disk dir, sets the
// store's RAM cap from cfg.Snapshot.RamCapMB, registers its metrics on
// reg, and logs what a reboot would have to restore and the cap. The
// returned hook tells the store when a job parks on the owner's
// approval and when the approval is decided: the snapshot is named
// "<jobID>.bin" (the convention of card m7-1f), and the budget evicts a
// waiting task's snapshot before less recently used ones. The returned
// close func is store.Close, drained by run after the loop stops, before
// exit, so the write-behind flushes the last copies to disk. A build
// error is fatal at start.
func buildTiers(cfg config.Config, reg prometheus.Registerer) (slot.Tiers, func(jobID string, waiting bool), func(), error) {
	if cfg.Snapshot.DiskDir == "" {
		return nil, nil, func() {}, nil
	}
	store, err := snaptier.New(cfg.Engine.SlotDir, cfg.Snapshot.DiskDir, cfg.Snapshot.WriteBehindQueue)
	if err != nil {
		return nil, nil, nil, err
	}
	store.SetCap(int64(cfg.Snapshot.RamCapMB) << 20)
	if err := snaptier.Register(reg, store); err != nil {
		store.Close()
		return nil, nil, nil, err
	}
	log.Printf("loopd: snapshot tiers: ram=%s disk=%s cap=%dMB on disk but not in RAM: %d",
		cfg.Engine.SlotDir, cfg.Snapshot.DiskDir, cfg.Snapshot.RamCapMB, len(store.Scan()))
	return store,
		func(jobID string, waiting bool) { store.Waiting(jobID + ".bin", waiting) },
		func() {
			if err := store.Close(); err != nil {
				log.Printf("loopd: snapshot tiers close: %v", err)
			}
		}, nil
}
