// tiers.go is the snapshot tier wiring (card m7-1i): buildTiers builds
// the two-tier store from the config and hands it to the slot managers.
package main

import (
	"log"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/snaptier"
)

// buildTiers builds the snapshot tier store the slot managers consult
// (card m7-1i). When cfg.Snapshot.DiskDir is empty — the default —
// tiering is off and it returns nil tiers with a no-op close, so the
// managers behave exactly as before the hook existed. Otherwise it
// builds the store over the RAM slot dir and the disk dir, registers
// its metrics on reg, and logs what a reboot would have to restore.
// The returned close func is store.Close, drained by run after the loop
// stops, before exit, so the write-behind flushes the last copies to
// disk. A build error is fatal at start.
func buildTiers(cfg config.Config, reg prometheus.Registerer) (slot.Tiers, func(), error) {
	if cfg.Snapshot.DiskDir == "" {
		return nil, func() {}, nil
	}
	store, err := snaptier.New(cfg.Engine.SlotDir, cfg.Snapshot.DiskDir, cfg.Snapshot.WriteBehindQueue)
	if err != nil {
		return nil, nil, err
	}
	if err := snaptier.Register(reg, store); err != nil {
		store.Close()
		return nil, nil, err
	}
	log.Printf("loopd: snapshot tiers: ram=%s disk=%s on disk but not in RAM: %d",
		cfg.Engine.SlotDir, cfg.Snapshot.DiskDir, len(store.Scan()))
	return store, func() {
		if err := store.Close(); err != nil {
			log.Printf("loopd: snapshot tiers close: %v", err)
		}
	}, nil
}
