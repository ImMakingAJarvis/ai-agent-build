// The planning-window gate for the local reviewer (specs/planner.md). The planner engine needs the whole 4090, so it exists only inside a planning window; a review waits for the window and never opens one — the planner controller owns the brain swap.
package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	holdStale     = 150 * time.Second
	healthTimeout = 5 * time.Second
	windowPoll    = 30 * time.Second
)

func engineURL() string {
	if url := os.Getenv("PLANNER_ENGINE_URL"); url != "" {
		return url
	}
	return "http://planner-engine:11437"
}

func holdFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/home/agent"
	}
	return filepath.Join(home, ".local", "state", "jarvis", "planning-hold")
}

func windowOpen(ctx context.Context, hold, engine string, now time.Time) bool {
	fi, err := os.Stat(hold)
	if err != nil || now.Sub(fi.ModTime()) > holdStale {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(engine, "/")+"/health", nil)
	if err != nil {
		return false
	}
	client := http.Client{Timeout: healthTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func defaultWindow(ctx context.Context) bool {
	return windowOpen(ctx, holdFile(), engineURL(), time.Now())
}
