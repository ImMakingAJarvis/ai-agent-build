package main

import (
	"log/slog"
	"sync"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// pauser is the part of queue.LocationWorkers the gate drives.
type pauser interface {
	Pause(queue string)
	Resume(queue string)
}

// gpuGate pauses the GPU location queue while any reason holds it: a game
// on the 4090, or a needs-brain cloud job holding the brain. Each change
// re-applies the combined state, so a game ending does not reopen the
// lane during a bench, and the reverse.
type gpuGate struct {
	lw  pauser
	log *slog.Logger

	mu     sync.Mutex
	game   bool
	brain  string // job id holding the brain, "" when free
	paused bool
}

func (g *gpuGate) setGame(on bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.game = on
	g.apply()
}

func (g *gpuGate) setBrain(holder string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if holder != g.brain {
		if holder != "" {
			g.log.Info("brain held by a needs-brain job — pausing the GPU location queue", "job", holder)
		} else {
			g.log.Info("brain hold released")
		}
	}
	g.brain = holder
	g.apply()
}

// apply must be called with mu held.
func (g *gpuGate) apply() {
	want := g.game || g.brain != ""
	if want == g.paused {
		return
	}
	if want {
		g.lw.Pause(queue.JobsGPUQueue)
	} else {
		g.lw.Resume(queue.JobsGPUQueue)
	}
	g.paused = want
}
