package main

import (
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/fake"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/slot"
)

// TestDevicesFromRegistry: two devices, and two models sharing the first
// one. The result holds one set per device (two), engf is called once per
// device (twice — the two models on dev-1 do not add a third engine), and
// each device's slot count is handed to slotf.
func TestDevicesFromRegistry(t *testing.T) {
	reg := &registry.File{
		Models: []registry.Model{
			{ID: "m-a", Device: "dev-1"},
			{ID: "m-b", Device: "dev-1"}, // shares dev-1 with m-a
		},
		Devices: []registry.Device{
			{ID: "dev-1", Engine: "llama.cpp", Endpoint: "http://e1", Slots: 2},
			{ID: "dev-2", Engine: "llama.cpp", Endpoint: "http://e2", Slots: 3},
		},
	}

	// engf records every endpoint it builds for and returns a fresh fake
	// engine per call, so the test can tell one device's engine from the
	// other's.
	var engCalls []string
	engByEndpoint := map[string]*fake.Engine{}
	engf := func(endpoint string) engine.Engine {
		engCalls = append(engCalls, endpoint)
		e := fake.New(2)
		engByEndpoint[endpoint] = e
		return e
	}

	// slotf records the device's slot count and returns a real manager for
	// it, so the test can check both the count and the set's identity.
	slotsSeen := map[string]int{}
	mgrByDevice := map[string]*slot.Manager{}
	slotf := func(dev registry.Device, eng engine.Engine) *slot.Manager {
		slotsSeen[dev.ID] = dev.Slots
		m := slot.New(slot.Config{Slots: slotIDs(dev.Slots)}, eng, nil)
		mgrByDevice[dev.ID] = m
		return m
	}

	got := devicesFromRegistry(reg, engf, slotf)
	if got == nil {
		t.Fatal("devicesFromRegistry returned nil, want two sets")
	}
	if len(got) != 2 {
		t.Fatalf("got %d device sets, want one per device (2)", len(got))
	}

	// One engine per device: exactly two engf calls, one for each device's
	// endpoint. The two models sharing dev-1 must not add a third call.
	if len(engCalls) != 2 {
		t.Fatalf("engf called %d times (%v), want once per device (2)", len(engCalls), engCalls)
	}
	for _, want := range []string{"http://e1", "http://e2"} {
		found := false
		for _, gotEp := range engCalls {
			if gotEp == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("engf not called for endpoint %q (calls: %v)", want, engCalls)
		}
	}

	// The slot counts reached slotf, and each set holds that device's own
	// engine and manager.
	if slotsSeen["dev-1"] != 2 || slotsSeen["dev-2"] != 3 {
		t.Errorf("slotf saw counts %v, want dev-1=2 dev-2=3", slotsSeen)
	}
	wantEngine := map[string]*fake.Engine{"dev-1": engByEndpoint["http://e1"], "dev-2": engByEndpoint["http://e2"]}
	for id, eng := range wantEngine {
		ds, ok := got[id]
		if !ok {
			t.Errorf("no set for device %q", id)
			continue
		}
		if ds.Engine != eng {
			t.Errorf("device %q engine = %p, want the engine engf built for it", id, ds.Engine)
		}
		if ds.Slots != mgrByDevice[id] {
			t.Errorf("device %q slots = %p, want the manager slotf built for it", id, ds.Slots)
		}
	}
}

// TestDevicesFromRegistryEmpty: a file without a devices section yields
// nil — main then keeps the legacy single-engine wiring — and builds no
// engines at all.
func TestDevicesFromRegistryEmpty(t *testing.T) {
	reg := &registry.File{
		Models: []registry.Model{{ID: "m-a", Device: ""}},
	}
	var engCalls int
	engf := func(string) engine.Engine { engCalls++; return fake.New(1) }
	slotf := func(registry.Device, engine.Engine) *slot.Manager { return nil }

	if got := devicesFromRegistry(reg, engf, slotf); got != nil {
		t.Errorf("no-devices file: got %v, want nil", got)
	}
	if engCalls != 0 {
		t.Errorf("engf called %d times for a no-devices file, want 0", engCalls)
	}
}
