package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// fixNowPriority is the top of the fix band, the same as a !fixnow typed on
// Discord (cmd/jarvis-chat, fixNowJobPriority).
const fixNowPriority = 1000

// cmdFixNow is `jarvis-jobs fixnow`: a !fixnow without Discord, for the
// watchdog and agent-run. It queues the fix first and then writes the
// preempt signal, so the loop always finds the job when it wakes.
func cmdFixNow(store *agentjob.Store, args []string) error {
	fs := flag.NewFlagSet("fixnow", flag.ContinueOnError)
	id := fs.String("id", "", "job id (default: fixnow-<unix time>)")
	title := fs.String("title", "", "job title")
	instructions := fs.String("instructions", "", "job body (default: the title)")
	source := fs.String("source", "fixnow", "who triggered it")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*title) == "" {
		return fmt.Errorf("usage: jarvis-jobs fixnow -title T [-instructions I] [-id ID] [-source S]")
	}
	if *id == "" {
		*id = fmt.Sprintf("fixnow-%d", time.Now().Unix())
	}
	body := strings.TrimSpace(*instructions)
	if body == "" {
		body = *title
	}
	added, err := store.Ingest(agentjob.Spec{
		ID:           *id,
		Title:        *title,
		Instructions: body,
		Driver:       agentjob.DriverLocal,
		Class:        agentjob.ClassFix,
		Priority:     fixNowPriority,
		Source:       *source,
		Owner:        defaultOwner(),
		Tags:         []string{agentjob.TagFixNow},
	})
	if err != nil {
		return err
	}
	if !added {
		fmt.Println("exists")
		return nil
	}
	if conf := confDir(); conf != "" {
		if err := os.WriteFile(filepath.Join(conf, "restart-signal"), []byte(agentjob.FixNowSignal), 0o644); err != nil {
			return fmt.Errorf("%s is queued, but the running work was not interrupted: %w", *id, err)
		}
	}
	fmt.Println(*id)
	return nil
}

// fixNowOnIGPU reports whether a !fixnow has to run on the iGPU model: it is
// specced for the brain, the brain cannot take a round now (a swap window, a
// game, a benchmark, the planner, the loop runtime, or it is down), and the
// iGPU engine is up. A fix that waits for the brain cannot repair a swap that
// never brings the brain back.
func fixNowOnIGPU(store *agentjob.Store, j *agentjob.Job, up func(string) bool) bool {
	if !j.HasTag(agentjob.TagFixNow) || (j.Driver != "" && j.Driver != agentjob.DriverLocal) {
		return false
	}
	blocked := gameHoldActive() || benchHoldActive() || planningHoldActive() ||
		agentjob.RuntimeHold(store.Dir()) || brainHolder(store) != "" || !up(agentjob.DriverLocal)
	return blocked && up(agentjob.DriverIGPU)
}
