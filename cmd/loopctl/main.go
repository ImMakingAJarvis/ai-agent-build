// loopctl is the command-line client for the event-loop runtime
// (ELR-6 skeleton; M2.4 adds "config show", card ELR-23; M3.6a adds
// "run", card ELR-34; M4.1g adds "drain", card ELR-99; M5.1d adds
// "sched show", card M5.1d).
package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/config"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine/llamacpp"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/sched"
)

func main() {
	args := os.Args[1:]
	switch {
	case len(args) == 1 && args[0] == "version":
		fmt.Println("loopctl dev")
	case len(args) == 2 && args[0] == "config" && args[1] == "show":
		c, err := config.Load(configPath())
		if err != nil {
			fmt.Fprintln(os.Stderr, "loopctl:", err)
			os.Exit(1)
		}
		fmt.Print(c.YAML())
	case len(args) == 2 && args[0] == "sched" && args[1] == "show":
		// Show the scheduling knobs from the config (card M5.1d): the
		// Table for an empty ready list (just the cap line) plus one
		// line per class, base priority descending.
		c, err := config.Load(configPath())
		if err != nil {
			fmt.Fprintln(os.Stderr, "loopctl:", err)
			os.Exit(1)
		}
		p := sched.FromConfig(c)
		fmt.Print(p.Table(time.Now(), nil))
		classes := make([]string, 0, len(p.Priorities))
		for class := range p.Priorities {
			classes = append(classes, class)
		}
		sort.Slice(classes, func(i, j int) bool {
			bi, bj := p.Priorities[classes[i]], p.Priorities[classes[j]]
			if bi != bj {
				return bi > bj
			}
			return classes[i] < classes[j]
		})
		for _, class := range classes {
			fmt.Printf("class %s base=%d\n", class, p.Priorities[class])
		}
	case len(args) >= 1 && args[0] == "run":
		// The engine URL comes from the config; run() loads the config
		// again for the slots, timeouts and the rest.
		cfg, err := config.Load(configPath())
		if err != nil {
			fmt.Fprintln(os.Stderr, "loopctl:", err)
			os.Exit(1)
		}
		os.Exit(run(args, llamacpp.New(cfg.Engine.URL), os.Stdout))
	case len(args) >= 1 && args[0] == "drain":
		// The API address and token file come from the flags (defaults
		// in drain()); the daemon's config is not read.
		os.Exit(drain(args, http.DefaultClient, os.Stdout))
	default:
		fmt.Fprintln(os.Stderr, `usage: loopctl version
       loopctl config show
       loopctl sched show
       loopctl run [--slot N] [--workspace DIR] "<instructions>" ["<instructions>" ...]
       loopctl drain [--addr URL] [--token-file PATH] [--wait DURATION]`)
		os.Exit(1)
	}
}

// configPath is the runtime config file: $LOOPD_CONFIG, defaulting to
// ~/.config/jarvis/loopd.yaml (M2.4, ELR-23).
func configPath() string {
	if p := os.Getenv("LOOPD_CONFIG"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".config/jarvis/loopd.yaml"
	}
	return filepath.Join(home, ".config", "jarvis", "loopd.yaml")
}
