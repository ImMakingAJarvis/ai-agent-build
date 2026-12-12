package catalog

import "testing"

// The ledger (internal/resources) denies any VRAM request on a RAM-only
// device — a cpu placement with vram_mb > 0 can never be granted a lease
// (observed 2026-12-12: image.describe@cpu denied every 32 s while the gpu
// placement waited for free VRAM). Keep the shipped catalog honest about
// that contract: cpu placements account their footprint in ram_mb.
func TestRealCatalogCPUPacementsRequestNoVRAM(t *testing.T) {
	cat, err := Load("../../config/capabilities.yaml")
	if err != nil {
		t.Fatalf("load shipped catalog: %v", err)
	}
	for name, cap := range cat.Capabilities {
		for _, w := range cap.Workers {
			if w.Location == "cpu" && w.VRAMMB > 0 {
				t.Errorf("%s@cpu declares vram_mb %d — the ledger denies VRAM on RAM-only devices; account it in ram_mb instead", name, w.VRAMMB)
			}
		}
	}
}