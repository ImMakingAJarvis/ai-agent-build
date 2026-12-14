// Slot layout of the brain engine (card lw-4). The engine's parallel
// slots are declared in loopd's runtime config (`slots`, `chat_slot`);
// the chat slot is reserved for chat replies and never takes a build, so
// the build slots — the unit a local round leases — are the rest.
//
// resourced reads it on every refresh and registers the brain-slot pool
// (Ledger.SetBrainSlots); the local dispatcher reads it as the clamp on
// the local_workers setting.

package resources

import (
	"fmt"
	"os"

	"go.yaml.in/yaml/v3"
)

// DefaultRuntimeConfig is where the runtime config lives on this box when
// neither the caller nor $JARVIS_RUNTIME_CONFIG names it: the deploy tree
// (services read their config only from there, never the agent's working
// checkout).
const DefaultRuntimeConfig = "/home/agent/deploy/ai-agent-build/config/runtime.yaml"

// slotConfig is the part of config/runtime.yaml this reads.
type slotConfig struct {
	Slots    []int `yaml:"slots"`
	ChatSlot int   `yaml:"chat_slot"`
}

// ParseSlotConfig reads the slot layout from a runtime config file. A
// missing file is not an error: it returns no slots and ok=false, and the
// caller decides (resourced then has no brain-slot pool, and the local
// dispatcher falls back to counting running rounds).
func ParseSlotConfig(path string) (slots []int, chatSlot int, ok bool, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, 0, false, nil
		}
		return nil, 0, false, fmt.Errorf("resources: read %s: %w", path, err)
	}
	var c slotConfig
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, 0, false, fmt.Errorf("resources: parse %s: %w", path, err)
	}
	return c.Slots, c.ChatSlot, true, nil
}

// BuildSlotIDs is the engine's slot list minus the chat slot: the slots a
// local round may lease. Duplicates and negative ids are dropped.
func BuildSlotIDs(slots []int, chatSlot int) []int {
	out := make([]int, 0, len(slots))
	seen := map[int]bool{}
	for _, s := range slots {
		if s < 0 || s == chatSlot || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// RuntimeConfigPath is the runtime config resourced and the dispatcher
// read: $JARVIS_RUNTIME_CONFIG, else DefaultRuntimeConfig.
func RuntimeConfigPath() string {
	if p := os.Getenv("JARVIS_RUNTIME_CONFIG"); p != "" {
		return p
	}
	return DefaultRuntimeConfig
}

// BuildSlots reads the build slot ids from the runtime config
// ($JARVIS_RUNTIME_CONFIG, else the deploy tree). No file or no `slots`
// key means no pool: an empty slice, no error.
func BuildSlots() ([]int, error) {
	slots, chatSlot, ok, err := ParseSlotConfig(RuntimeConfigPath())
	if err != nil || !ok {
		return nil, err
	}
	return BuildSlotIDs(slots, chatSlot), nil
}
