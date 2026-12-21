package main

// The brain's standing GPU lease is the engine process's OWN memory
// (card E1, "brain lease from real usage"): nvidia-smi's used total
// counts every co-tenant on the GPU (capability workers, desktop
// apps), and the old accounting subtracted each declared co-tenant
// lease from it — which double-counts whenever a declared budget drifts
// from the real footprint, and keeps a worker's lease counted against
// the brain's numbers even after that worker's process has left the
// GPU. Instead we read
//
//	nvidia-smi --query-compute-apps=pid,used_memory
//
// and sum only the processes that ARE the brain engine (the strata
// server, or a llama.cpp-server rollback). Co-tenants then never touch
// the brain's lease, and each worker's declared lease counts against
// the free remainder only through its own ledger entry.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// brainProcessMarkers are the substrings that identify the brain engine
// among the GPU compute processes. The containerized strata server's
// comm is "strata-host"; the GGUF rollback path runs as "llama-server".
// Matched case-insensitively against /proc/<pid>/comm.
var brainProcessMarkers = []string{"strata", "llama-server"}

// isBrainProcess reports whether a process name looks like the brain
// engine.
func isBrainProcess(name string) bool {
	name = strings.ToLower(name)
	for _, m := range brainProcessMarkers {
		if strings.Contains(name, m) {
			return true
		}
	}
	return false
}

// computeApp is one line of the compute-apps query: a host PID and its
// used GPU memory in MiB.
type computeApp struct {
	PID int
	MiB int64
}

// parseComputeApps parses `nvidia-smi --query-compute-apps=pid,used_memory
// --format=csv,noheader,nounits` output ("pid, MiB" lines). Malformed
// lines are an error; a row whose memory cell is not a number (e.g.
// "[Not Supported]" on some drivers) is skipped, not fatal.
func parseComputeApps(out string) ([]computeApp, error) {
	var apps []computeApp
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		pidStr, memStr, ok := strings.Cut(line, ",")
		if !ok {
			return nil, fmt.Errorf("parseComputeApps: bad line %q", line)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(pidStr))
		if err != nil {
			return nil, fmt.Errorf("parseComputeApps: bad pid %q: %w", pidStr, err)
		}
		mib, err := strconv.ParseInt(strings.TrimSpace(memStr), 10, 64)
		if err != nil {
			continue // not a number we can use — skip this row
		}
		apps = append(apps, computeApp{PID: pid, MiB: mib})
	}
	return apps, nil
}

// brainLeaseFromProcessMemory sums the used memory (MiB) of the brain
// engine's process(es) from compute-apps output. commOf maps a host PID
// to its process name ("" when unknown). ok is false when no GPU
// process looks like the brain — the brain is down, or the reading is
// unusable — and the caller then falls back to the total-used minus
// co-tenants accounting.
func brainLeaseFromProcessMemory(out string, commOf func(pid int) string) (mb int64, ok bool) {
	apps, err := parseComputeApps(out)
	if err != nil {
		return 0, false
	}
	for _, a := range apps {
		if isBrainProcess(commOf(a.PID)) {
			mb += a.MiB
			ok = true
		}
	}
	return mb, ok
}

// procComm reads a process's comm from /proc ("" when unreadable).
func procComm(pid int) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// brainUsageMB is the live probe behind service.brainUsage: nvidia-smi's
// compute-apps query plus /proc/<pid>/comm. ok == false means no brain
// process is on the GPU (or the query failed) — the caller falls back.
func brainUsageMB(ctx context.Context) (int64, bool, error) {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(qctx, "nvidia-smi",
		"--query-compute-apps=pid,used_memory",
		"--format=csv,noheader,nounits").Output()
	if err != nil {
		return 0, false, fmt.Errorf("nvidia-smi compute-apps: %w", err)
	}
	mb, ok := brainLeaseFromProcessMemory(string(out), procComm)
	return mb, ok, nil
}