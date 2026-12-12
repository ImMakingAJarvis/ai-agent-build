package main

import (
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/loop"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// devicesFromRegistry builds one engine and one slot set per registered device. engf and slotf inject the constructors (llamacpp.New and slot.New in main) so tests run without live engines. It returns nil when the file has no devices — main keeps the legacy single-engine wiring then.
func devicesFromRegistry(reg *registry.File, engf func(endpoint string) engine.Engine, slotf func(dev registry.Device, eng engine.Engine) *slot.Manager) map[string]loop.DeviceSet {
	if reg == nil || len(reg.Devices) == 0 {
		return nil
	}
	sets := make(map[string]loop.DeviceSet, len(reg.Devices))
	for _, dev := range reg.Devices {
		// One engine per device, even when several models share it: engf
		// is called once here, keyed by the device, not once per model.
		eng := engf(dev.Endpoint)
		sets[dev.ID] = loop.DeviceSet{
			Engine: eng,
			Slots:  slotf(dev, eng),
		}
	}
	return sets
}

// slotIDs is the slot-index list a device's slot count means: a count of
// 2 is slots [0, 1], the same shape as the legacy config's slots list.
func slotIDs(count int) []int {
	ids := make([]int, 0, count)
	for i := 0; i < count; i++ {
		ids = append(ids, i)
	}
	return ids
}
