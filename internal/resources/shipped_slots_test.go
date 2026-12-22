package resources

import (
	"os"
	"strconv"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/facts"
)

// TestShippedSlotsMatchTheEngine: the engine's PARALLEL, config/runtime.yaml
// and the brain.slots fact name the same number of slots, and at least one of
// them takes builds — with none, resourced grants no lease and no local job
// ever starts.
func TestShippedSlotsMatchTheEngine(t *testing.T) {
	b, err := os.ReadFile("../../docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Services struct {
			Engine struct {
				Environment map[string]string `yaml:"environment"`
			} `yaml:"engine"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	parallel := c.Services.Engine.Environment["PARALLEL"]

	slots, chatSlot, ok, err := ParseSlotConfig("../../config/runtime.yaml")
	if err != nil || !ok {
		t.Fatalf("runtime.yaml: ok=%v err=%v", ok, err)
	}
	if got := strconv.Itoa(len(slots)); got != parallel {
		t.Errorf("runtime.yaml has %s slot(s), the compose engine PARALLEL=%s", got, parallel)
	}
	if fact, _ := facts.Default().Get("brain.slots"); fact != parallel {
		t.Errorf("fact brain.slots = %s, the compose engine PARALLEL=%s", fact, parallel)
	}
	if len(BuildSlotIDs(slots, chatSlot)) == 0 {
		t.Errorf("slots %v minus chat_slot %d leaves no build slot", slots, chatSlot)
	}
}
