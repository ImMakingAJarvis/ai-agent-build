package fit

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/resources"
)

// Resourced is the Source for a container with no nvidia-smi (loopd): the
// resourced lease ledger's GET /state is the one place that knows the
// box's memory. Free VRAM is the gpu device's total minus the active gpu
// leases (the brain's standing lease included); free RAM is the cpu pool's
// total minus the active cpu and igpu leases (one shared pool).
type Resourced struct {
	// URL is the resourced base URL (RESOURCED_URL), e.g.
	// http://host.docker.internal:9104.
	URL string
	// Client is the HTTP client (default: a 5 s timeout).
	Client *http.Client
}

const mbPerGB = 1024.0

// Readings implements Source.
func (r Resourced) Readings(ctx context.Context) (Readings, error) {
	c := r.Client
	if c == nil {
		c = &http.Client{Timeout: 5 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(r.URL, "/")+"/state", nil)
	if err != nil {
		return Readings{}, fmt.Errorf("fit: resourced: %w", err)
	}
	resp, err := c.Do(req)
	if err != nil {
		return Readings{}, fmt.Errorf("fit: resourced: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Readings{}, fmt.Errorf("fit: resourced /state: %s", resp.Status)
	}
	var st resources.State
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return Readings{}, fmt.Errorf("fit: resourced /state: %w", err)
	}
	return readingsFromState(st), nil
}

func readingsFromState(st resources.State) Readings {
	var vramTotal, ramTotal, vramUsed, ramUsed int64
	for _, d := range st.Devices {
		if !d.Present {
			continue
		}
		switch d.Name {
		case "gpu":
			vramTotal = d.VRAMTotalMB
		case "cpu":
			ramTotal = d.RAMTotalMB
		}
	}
	for _, l := range st.Leases {
		switch l.Device {
		case "gpu":
			vramUsed += l.VRAMMB
		case "cpu", "igpu":
			ramUsed += l.RAMMB
		}
	}
	free := func(total, used int64) float64 {
		if used > total {
			return 0
		}
		return float64(total-used) / mbPerGB
	}
	return Readings{
		FreeVRAMGB:  free(vramTotal, vramUsed),
		FreeRAMGB:   free(ramTotal, ramUsed),
		TotalVRAMGB: float64(vramTotal) / mbPerGB,
		TotalRAMGB:  float64(ramTotal) / mbPerGB,
	}
}
