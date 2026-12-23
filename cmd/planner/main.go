// planner runs planning jobs, and only those, on a model that needs the whole
// 4090 (specs/planner.md). Once a night, or when the owner presses Run
// planning now, it asks resourced to swap the brain for the planner engine,
// plans everything that waits, and gives the card back. It reads the
// repository, the board and past failures, and writes designs and task
// cards; it has no way to edit code, merge or deploy.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/planner"
)

const tickEvery = 20 * time.Second

func main() {
	once := flag.Bool("once", false, "run one tick and exit")
	flag.Parse()
	if err := run(*once); err != nil {
		log.Fatalf("planner: %v", err)
	}
}

func run(once bool) error {
	b, err := newBox()
	if err != nil {
		return err
	}
	defer b.close()
	c := &planner.Controller{Box: b}
	b.outcome = func() string { return c.St.Outcome }
	readJSON(b.data("controller.json"), &c.St)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// While a window is wanted or open the marker is refreshed on its own
	// clock: a tick can block for minutes on the swap.
	go b.beat(ctx)

	c.Recover(b.schedule())
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		s := b.schedule()
		c.Tick(s)
		b.publish(s, c.St)
		if c.St.Phase == planner.Idle {
			b.brainMockup(ctx)
		}
		if once {
			return nil
		}
		select {
		case <-ctx.Done():
			return shutdown(b, c)
		case <-t.C:
		}
	}
}

// shutdown gives the brain back when the container is stopped mid-window. The
// compose stop_grace_period covers the brain's reload; if that is not enough,
// resourced sees the stale marker and finishes the job.
func shutdown(b *box, c *planner.Controller) error {
	if c.St.Phase != planner.Idle {
		log.Printf("planner: stopping during %s, closing the window", c.St.Phase)
		c.Recover(b.schedule())
		b.publish(b.schedule(), c.St)
	}
	return nil
}

func readJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

// writeJSON replaces path in one step, so a reader never sees half a file.
func writeJSON(path string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return errors.Join(os.MkdirAll(filepath.Dir(path), 0o755),
		os.WriteFile(path+".tmp", append(raw, '\n'), 0o644),
		os.Rename(path+".tmp", path))
}
