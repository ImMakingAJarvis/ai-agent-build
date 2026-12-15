package main

// nodes.go — the workers table (card pgq-18): who is picking, on which
// node, for which pool, and what they are running. `jarvis-jobs nodes` is
// the answer to "is the cloud lane alive" without a pid file or an ssh.

import (
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/infra"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// brokerURL is the broker the doorbell wait dials: the infra endpoint
// (RABBITMQ_URL / the settings endpoint) when it resolves, else the queue
// package's own default.
func brokerURL() string {
	if u, err := infra.RabbitURL(); err == nil && u != "" {
		return u
	}
	return queue.AMQPURL()
}

// workerID is this worker's id: $JARVIS_WORKER_ID when a launcher named it
// (scripts/agent-cloud, the Runner), else <node>/<lane|all>/<n>.
func workerID(lane string, n int) string {
	if w := os.Getenv("JARVIS_WORKER_ID"); w != "" {
		return w
	}
	name := lane
	if name == "" {
		name = "all"
	}
	return agentjob.Node() + "/" + name + "/" + strconv.Itoa(n)
}

// upsertWorkerRow records this picker in the workers table. It never fails
// the command: a store that will not take the row still answers `next`.
func upsertWorkerRow(store *agentjob.Store, lane string, pools []string, n int) {
	if n < 1 {
		n = 1
	}
	w := agentjob.Worker{
		ID:   workerID(lane, n),
		Node: agentjob.Node(),
		Pool: strings.Join(pools, ","),
		Info: map[string]string{
			"version": buildRevision(),
			"pid":     strconv.Itoa(os.Getpid()),
			"lane":    lane,
		},
	}
	if err := store.UpsertWorker(w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvis-jobs: workers row: %v\n", err)
	}
}

// buildRevision is the short vcs revision of this binary, for the workers
// row's version column ("is the running picker the new one").
func buildRevision() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	for _, s := range bi.Settings {
		if s.Key == "vcs.revision" {
			if len(s.Value) > 12 {
				return s.Value[:12]
			}
			return s.Value
		}
	}
	return "unknown"
}

// cmdNodes prints the workers table: worker, node, pool, job, last seen and
// version. A worker idle for longer than the reaper's window is still
// printed — the age is the point.
func cmdNodes(store *agentjob.Store, w io.Writer) error {
	workers, err := store.Workers()
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "%-24s %-10s %-18s %-28s %-10s %s\n", "WORKER", "NODE", "POOL", "JOB", "LAST SEEN", "VERSION")
	for _, wk := range workers {
		job := wk.JobID
		if job == "" {
			job = "-"
		}
		fmt.Fprintf(w, "%-24s %-10s %-18s %-28s %-10s %s\n",
			wk.ID, wk.Node, wk.Pool, job, ageString(wk.LastSeen), wk.Info["version"])
	}
	return nil
}

// ageString is "3s", "5m", "2h" or "3d" since t (and "never" when unset).
func ageString(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := time.Since(t)
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return strconv.FormatInt(int64(d.Seconds()), 10) + "s"
	case d < time.Hour:
		return strconv.FormatInt(int64(d.Minutes()), 10) + "m"
	case d < 24*time.Hour:
		return strconv.FormatInt(int64(d.Hours()), 10) + "h"
	default:
		return strconv.FormatInt(int64(d.Hours()/24), 10) + "d"
	}
}
