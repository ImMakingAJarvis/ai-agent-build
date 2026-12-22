package main

import (
	"context"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/fit"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/resources"
)

// TestBrainLeaseFromProcessMemory is card E1's acceptance test: the
// brain's standing GPU lease comes from the engine process's own memory
// in nvidia-smi's compute-apps table — pure functions only, no GPU,
// network or database.
func TestBrainLeaseFromProcessMemory(t *testing.T) {
	// A box like the live one: the strata brain plus desktop co-tenants
	// (gnome-remote-desktop, claude-desktop, a python helper).
	out := "2319820, 392\n3339589, 72\n502185, 388\n2207547, 22492\n"
	comms := map[int]string{
		2319820: "gnome-remote-de",
		3339589: "claude-desktop",
		502185:  "python3",
		2207547: "strata-host",
	}
	commOf := func(pid int) string { return comms[pid] }

	mb, ok := brainLeaseFromProcessMemory(out, commOf)
	if !ok {
		t.Fatal("brain process not found in compute-apps output")
	}
	if mb != 22492 {
		t.Errorf("lease = %d MiB, want 22492 (only the brain's own memory, co-tenants excluded)", mb)
	}

	// The GGUF rollback path: llama-server matches too, and several
	// brain-shaped processes sum.
	out2 := "111, 500\n222, 22600\n333, 900\n"
	comms2 := map[int]string{111: "llama-server", 222: "strata-host", 333: "python3"}
	mb, ok = brainLeaseFromProcessMemory(out2, func(pid int) string { return comms2[pid] })
	if !ok || mb != 23100 {
		t.Errorf("llama/strata sum = (%d, %v), want (23100, true)", mb, ok)
	}

	// No brain process on the GPU: ok=false, the caller falls back to
	// the total-used-minus-co-tenants accounting.
	noBrain := map[int]string{2319820: "gnome-remote-de", 3339589: "claude-desktop", 502185: "python3"}
	if mb, ok := brainLeaseFromProcessMemory(out, func(pid int) string { return noBrain[pid] }); ok || mb != 0 {
		t.Errorf("no-brain table = (%d, %v), want (0, false)", mb, ok)
	}

	// Unknown pids (comm unreadable) are not counted as the brain.
	if mb, ok := brainLeaseFromProcessMemory(out, func(pid int) string { return "" }); ok || mb != 0 {
		t.Errorf("unknown-comms table = (%d, %v), want (0, false)", mb, ok)
	}

	// "[Not Supported]" memory cells (some drivers) are skipped, not
	// fatal; a malformed line makes the whole reading unusable (ok=false
	// so the caller falls back rather than sizing the lease on junk).
	skipped := "2207547, 22492\n999, [Not Supported]\n"
	if mb, ok := brainLeaseFromProcessMemory(skipped, commOf); !ok || mb != 22492 {
		t.Errorf("skip-unsupported = (%d, %v), want (22492, true)", mb, ok)
	}
	if mb, ok := brainLeaseFromProcessMemory("2207547, 22492\ngarbage\n", commOf); ok || mb != 0 {
		t.Errorf("malformed = (%d, %v), want (0, false)", mb, ok)
	}
	if mb, ok := brainLeaseFromProcessMemory("", commOf); ok || mb != 0 {
		t.Errorf("empty = (%d, %v), want (0, false)", mb, ok)
	}
}

// TestRefreshBrainLeaseFromProcessMemory wires the probe into refresh:
// with the probe available the ledger's brain lease is the process's
// own memory even while co-tenant leases are active (no double-count);
// with the probe reporting no brain, the old accounting takes over.
func TestRefreshBrainLeaseFromProcessMemory(t *testing.T) {
	svc, _, _ := newTestService(t)
	// 24 GB card, 1.5 GB free (the brain is loaded); RAM irrelevant here.
	svc.readings = fakeReadings{r: fit.Readings{TotalVRAMGB: 24, FreeVRAMGB: 1.5, TotalRAMGB: 128, FreeRAMGB: 64}}

	// A co-tenant with a declared 12 GB lease already on the ledger.
	out := svc.ledger.Request(resources.Request{
		Holder: "image-gen", Capability: "image.generate",
		Device: resources.DeviceGPU, VRAMMB: 12288,
	})
	if out.Status != resources.Granted {
		t.Fatalf("co-tenant request = %v, want granted", out.Status)
	}

	// Probe says the strata process holds 22492 MiB. Under the old
	// accounting the lease would be (24−1.5) GiB − 12288 = 10752 MiB;
	// the process's own memory wins and co-tenants never subtract.
	svc.brainUsage = func(ctx context.Context) (int64, bool, error) { return 22492, true, nil }
	svc.refresh(context.Background())
	if mb := brainLeaseMB(svc.ledger); mb != 22492 {
		t.Errorf("brain lease = %d MiB, want 22492 (process memory, not total-minus-co-tenants)", mb)
	}

	// Probe error → fallback to the old accounting (used total minus the
	// co-tenant's declared lease, clamped at 0).
	svc.brainUsage = func(ctx context.Context) (int64, bool, error) { return 0, false, context.DeadlineExceeded }
	svc.refresh(context.Background())
	if mb := brainLeaseMB(svc.ledger); mb != 10752 {
		t.Errorf("fallback brain lease = %d MiB, want 10752", mb)
	}

	// No brain process (ok=false, no error) → same fallback.
	svc.brainUsage = func(ctx context.Context) (int64, bool, error) { return 0, false, nil }
	svc.refresh(context.Background())
	if mb := brainLeaseMB(svc.ledger); mb != 10752 {
		t.Errorf("no-brain fallback lease = %d MiB, want 10752", mb)
	}
}

// brainLeaseMB reads the brain's standing lease size out of the ledger
// (0 when there is none).
func brainLeaseMB(l *resources.Ledger) int64 {
	for _, lease := range l.ActiveLeases() {
		if lease.Holder == resources.BrainHolder && lease.Device == resources.DeviceGPU {
			return lease.VRAMMB
		}
	}
	return 0
}