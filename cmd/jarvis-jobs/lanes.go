package main

// lanes.go — dispatch lanes (docs/agent-lanes.md). agent-run used to be
// the only consumer of the job store, so a sonnet round and a local round
// could never overlap: 9.3 h of sonnet rounds in the week to 2026-11-30
// ran with the brain idle beside them. With split lanes agent-run takes
// the local lane and scripts/agent-cloud takes the cloud lane; each lane
// has its own running marker and signal files, and the needs-brain tag
// keeps benches and gates exclusive.

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

const (
	laneLocal = "local"
	laneCloud = "cloud"
)

func validLane(l string) bool { return l == "" || l == laneLocal || l == laneCloud }

// laneOf is the lane a driver belongs to: the paid API drivers run on the
// cloud lane; everything that runs on this machine (local, igpu,
// superagent, photo) on the local lane.
func laneOf(driver string) string {
	switch driver {
	case "sonnet", "opus":
		return laneCloud
	}
	return laneLocal
}

// laneSignalDir is where a lane's runner polls its signal files. The
// default lane ("") and the local lane keep $JARVIS_CONF itself — the
// paths jarvis-chat and the dashboard already write — so agent-run is
// unchanged. The cloud lane uses $JARVIS_CONF/lanes/cloud.
func laneSignalDir(lane string) string {
	conf := confDir()
	if conf == "" || lane == "" || lane == laneLocal {
		return conf
	}
	return filepath.Join(conf, "lanes", lane)
}

// brainHoldFile is the marker a cloud round of a needs-brain job holds
// while it runs; its content is the job id.
func brainHoldFile() string {
	if p := os.Getenv("JARVIS_BRAIN_HOLD_FILE"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "state", "jarvis", "brain-hold")
}

// brainHolder returns the id of the running job that holds the brain, or
// "". A marker whose job is no longer claimed or running is stale (a
// crash between start and release) and is ignored, so it can never hold
// the local lane forever.
func brainHolder(store *agentjob.Store) string {
	p := brainHoldFile()
	if p == "" {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(b))
	if id == "" {
		return ""
	}
	j, err := store.Get(id)
	if err != nil || (j.Status != agentjob.Running && j.Status != agentjob.Claimed) {
		return ""
	}
	return id
}

// localRoundRunning returns the id of a claimed or running round on the
// local brain, or "".
func localRoundRunning(store *agentjob.Store) string {
	jobs, err := store.List()
	if err != nil {
		return ""
	}
	for _, j := range jobs {
		if (j.Status == agentjob.Running || j.Status == agentjob.Claimed) && j.RanWith == "local" {
			return j.ID
		}
	}
	return ""
}

// takeBrainHold takes the brain-hold marker for a needs-brain job on the
// cloud lane. It writes the marker first and then checks for a local
// round, so a local round that started in between is seen and the hold is
// given back (held names it; the caller leaves the job ready). Any other
// job, lane or a missing marker path is a no-op. release removes the
// marker only while it still names id.
func takeBrainHold(store *agentjob.Store, id, lane string) (release func(), held string, err error) {
	noop := func() {}
	if lane != laneCloud {
		return noop, "", nil
	}
	j, err := store.Get(id)
	if err != nil || !j.HasTag(agentjob.TagNeedsBrain) {
		return noop, "", nil
	}
	p := brainHoldFile()
	if p == "" {
		return noop, "", nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return noop, "", err
	}
	if err := os.WriteFile(p, []byte(id+"\n"), 0o644); err != nil {
		return noop, "", err
	}
	release = func() {
		if b, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(b)) == id {
			_ = os.Remove(p)
		}
	}
	if busy := localRoundRunning(store); busy != "" {
		release()
		return noop, busy, nil
	}
	return release, "", nil
}
