package taskrunner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// DefaultLoopdTimeout bounds one loopd round: the card's model round in
// the task worktree, from task creation to a settled job. A wedged loop
// (engine down, task never picked up) must not hold the runner forever.
const DefaultLoopdTimeout = 45 * time.Minute

// defaultLoopdPoll is the status-poll interval when Poll is zero.
const defaultLoopdPoll = 5 * time.Second

// LoopdHarness runs a card round as a loopd runtime task: POST the card
// prompt to loopd's /v1/tasks with the task worktree as the workspace,
// then poll GET /v1/tasks/<id> until the job settles. loopd's submit
// honors the request's Workspace (an existing directory is used as-is —
// no worktree created, none removed on rollback), and the shared store
// is mounted in the loopd container at its host path, so the tree (its
// .git file points into the store mirror under /var/lib/jarvis/repos)
// is visible and git works inside.
//
// The request carries no branch (the worktree is already on the card's
// task branch; the store's branch record is bookkeeping only) and no
// acceptance: the runner's own Checks.Check is the gate, so a job
// without acceptance settles done when the model reports done. The
// harness contract holds: it must not commit — the runner commits when
// the check passes.
type LoopdHarness struct {
	// BaseURL is the loopd address, e.g. http://127.0.0.1:9110.
	BaseURL string
	// TokenFile is the bearer token file, host path (the runner runs on
	// the host; loopd's Guard requires Authorization: Bearer <token>).
	TokenFile string
	// Poll is the status-poll interval; zero means 5s.
	Poll time.Duration
	// Timeout bounds the whole round; zero means DefaultLoopdTimeout.
	Timeout time.Duration
	// Log receives progress lines; nil is fine.
	Log *slog.Logger
}

// Run creates the loopd task for the card round and waits for it to
// settle: nil when job.status is done, an error when the job fails (the
// job's error text rides the error), or when the round times out (the
// error carries the last seen status). Transient HTTP errors during the
// poll are logged and re-polled — the round keeps its bound either way.
func (h LoopdHarness) Run(ctx context.Context, dir string, prompt string, files []string) error {
	token, err := readLoopdToken(h.TokenFile)
	if err != nil {
		return err
	}
	poll := h.Poll
	if poll <= 0 {
		poll = defaultLoopdPoll
	}
	timeout := h.Timeout
	if timeout <= 0 {
		timeout = DefaultLoopdTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	id, err := h.create(cctx, token, dir, prompt, files)
	if err != nil {
		return err
	}
	if h.Log != nil {
		h.Log.Info("loopd task created", "id", id, "dir", dir, "timeout", timeout)
	}
	err = h.wait(cctx, token, id, poll, timeout)
	// Giving up (the round's bound, or the runner stopping) must stop the
	// task too: left running it keeps editing the worktree and holds the
	// worker that the retry needs.
	if err != nil && cctx.Err() != nil {
		h.cancelTask(token, id)
	}
	return err
}

// cancelTask asks loopd to stop an abandoned task. Its own context: the
// round's is already done. Best effort — a failure is logged.
func (h LoopdHarness) cancelTask(token, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimSuffix(h.BaseURL, "/")+"/v1/tasks/"+id+"/cancel", nil)
	if err == nil {
		req.Header.Set("Authorization", "Bearer "+token)
		var resp *http.Response
		if resp, err = http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode >= 300 {
				err = fmt.Errorf("HTTP %d", resp.StatusCode)
			}
		}
	}
	if err != nil && h.Log != nil {
		h.Log.Warn("loopd: cancelling the abandoned task failed", "id", id, "err", err)
	}
}

// create POSTs the task request and returns the new task id. A non-2xx
// answer is an error carrying the response body.
func (h LoopdHarness) create(ctx context.Context, token, dir, prompt string, files []string) (string, error) {
	instructions := prompt
	if len(files) > 0 {
		instructions += "\nFiles: " + strings.Join(files, ", ")
	}
	body, err := json.Marshal(map[string]any{
		"title":        loopdTitle(prompt),
		"instructions": instructions,
		"workspace":    dir,
	})
	if err != nil {
		return "", fmt.Errorf("loopd: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimSuffix(h.BaseURL, "/")+"/v1/tasks", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("loopd: request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("loopd: create task at %s: %w", h.BaseURL, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("loopd: create task body: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("loopd: create task: HTTP %d: %s", resp.StatusCode, tail(string(b), 2000))
	}
	var doc struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return "", fmt.Errorf("loopd: create task response is not JSON: %w", err)
	}
	if doc.ID == "" {
		return "", fmt.Errorf("loopd: create task returned no id")
	}
	return doc.ID, nil
}

// wait polls GET /v1/tasks/<id> until the job settles or the context's
// deadline fires. Transient errors (transport, non-2xx) are logged and
// re-polled; the timeout error carries the last seen status.
func (h LoopdHarness) wait(cctx context.Context, token, id string, poll, timeout time.Duration) error {
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	lastStatus := ""
	for {
		status, jobErr, err := h.fetchTask(cctx, token, id)
		if err != nil {
			if cctx.Err() != nil {
				break
			}
			if h.Log != nil {
				h.Log.Warn("loopd poll error, re-polling", "id", id, "err", err)
			}
		} else {
			lastStatus = status
			switch status {
			case agentjob.Done:
				return nil
			case agentjob.Failed:
				return fmt.Errorf("loopd: task %s failed: %s", id, jobErr)
			}
		}
		select {
		case <-cctx.Done():
			return fmt.Errorf("loopd: task %s did not settle within %s (last status: %q)", id, timeout, lastStatus)
		case <-ticker.C:
		}
	}
	return fmt.Errorf("loopd: task %s did not settle within %s (last status: %q)", id, timeout, lastStatus)
}

// fetchTask GETs the task and returns the job's status and error text.
func (h LoopdHarness) fetchTask(ctx context.Context, token, id string) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimSuffix(h.BaseURL, "/")+"/v1/tasks/"+id, nil)
	if err != nil {
		return "", "", fmt.Errorf("loopd: poll request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("loopd: poll at %s: %w", h.BaseURL, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", "", fmt.Errorf("loopd: poll body: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("loopd: poll task %s: HTTP %d: %s", id, resp.StatusCode, tail(string(b), 2000))
	}
	var doc struct {
		Job struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		} `json:"job"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return "", "", fmt.Errorf("loopd: poll response is not JSON: %w", err)
	}
	return doc.Job.Status, doc.Job.Error, nil
}

// readLoopdToken reads the bearer token once: trailing newline trimmed
// (a token written with `echo` gains one); missing, unreadable or empty
// is an error.
func readLoopdToken(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("loopd: token file %s: %w", path, err)
	}
	tok := strings.TrimSuffix(string(b), "\n")
	if tok == "" {
		return "", fmt.Errorf("loopd: token file %s is empty", path)
	}
	return tok, nil
}

// loopdTitle is the task title: the prompt's first line, clipped to 100
// chars.
func loopdTitle(prompt string) string {
	line, _, _ := strings.Cut(prompt, "\n")
	line = strings.TrimSpace(line)
	if len(line) > 100 {
		line = line[:100]
	}
	return line
}
