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

// DefaultLoopdStarve is how long a task may sit with no sign of the
// runtime before the harness calls the lane starved (job ready, no ops,
// no tokens, no round — nothing loopd has ever recorded against it).
// 2026-12-17..21: loopd stopped scheduling for days (a wedged scheduler
// and, later, the local-fix outrank gate) and every card burned three
// full 45-minute attempts before blocking with a generic error; the
// starve check yields the card back to Ready after this long instead,
// so the bridge re-triggers it once the lane recovers.
const DefaultLoopdStarve = 10 * time.Minute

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
	// StarveAfter bounds the wait for the runtime's first sign of life
	// (a non-ready status, an op, tokens, a round); zero means
	// DefaultLoopdStarve. A starved round returns *LoopdStarvedError,
	// which the runner yields on instead of spending the attempts.
	// Values at or past the round timeout disable the check.
	StarveAfter time.Duration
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
	sawProgress := false
	started := time.Now()
	starve := h.StarveAfter
	if starve <= 0 {
		starve = DefaultLoopdStarve
	}
	for {
		tp, err := h.fetchTask(cctx, token, id)
		if err != nil {
			if cctx.Err() != nil {
				break
			}
			if h.Log != nil {
				h.Log.Warn("loopd poll error, re-polling", "id", id, "err", err)
			}
		} else {
			lastStatus = tp.status
			switch tp.status {
			case agentjob.Done:
				return nil
			case agentjob.Failed:
				return fmt.Errorf("loopd: task %s failed: %s", id, tp.jobErr)
			}
			if tp.status != agentjob.Ready || tp.tokens > 0 || tp.ops > 0 || tp.round != "" {
				sawProgress = true
			}
			// The starve check only fires below the round timeout: at or
			// past it the timeout error is the honest answer, and a
			// harness built with a short test timeout keeps it.
			if !sawProgress && starve < timeout && time.Since(started) >= starve {
				return &LoopdStarvedError{ID: id, Waited: time.Since(started).Round(time.Second)}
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

// LoopdStarvedError reports a task loopd never started: it sat ready for
// the whole starve window with no sign of the runtime against it — no
// op recorded, no tokens spent, no round set. The lane, not the card's
// work, is the problem (the scheduler wedged, or the queue gated behind
// other work), so the runner yields the card instead of spending its
// attempts on a runtime that is not scheduling.
type LoopdStarvedError struct {
	ID     string
	Waited time.Duration
}

func (e *LoopdStarvedError) Error() string {
	return fmt.Sprintf("loopd: task %s sat ready %s with no tick — the loop runtime is starved or wedged", e.ID, e.Waited)
}

// taskPoll is one GET /v1/tasks/<id> answer, reduced to what the harness
// decides on: the job's status and error text, plus the three signs a
// tick has touched the job (ops recorded, tokens spent, a round set).
type taskPoll struct {
	status string
	jobErr string
	tokens int
	round  string
	ops    int
}

// fetchTask GETs the task and reduces the answer to a taskPoll.
func (h LoopdHarness) fetchTask(ctx context.Context, token, id string) (taskPoll, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimSuffix(h.BaseURL, "/")+"/v1/tasks/"+id, nil)
	if err != nil {
		return taskPoll{}, fmt.Errorf("loopd: poll request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return taskPoll{}, fmt.Errorf("loopd: poll at %s: %w", h.BaseURL, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return taskPoll{}, fmt.Errorf("loopd: poll body: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return taskPoll{}, fmt.Errorf("loopd: poll task %s: HTTP %d: %s", id, resp.StatusCode, tail(string(b), 2000))
	}
	var doc struct {
		Job struct {
			Status string `json:"status"`
			Error  string `json:"error"`
			Tokens int    `json:"tokens"`
			Round  string `json:"round"`
		} `json:"job"`
		Ops []json.RawMessage `json:"ops"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return taskPoll{}, fmt.Errorf("loopd: poll response is not JSON: %w", err)
	}
	return taskPoll{
		status: doc.Job.Status,
		jobErr: doc.Job.Error,
		tokens: doc.Job.Tokens,
		round:  doc.Job.Round,
		ops:    len(doc.Ops),
	}, nil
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

// loopdTitle is the task title. A card prompt (Runner.prompt) opens with
// the same instruction line for every card, so its title is the card's
// name from the "Task <n>: <name>" header. Any other prompt is titled by
// its first line. Both are clipped to 100 characters.
func loopdTitle(prompt string) string {
	line, rest, _ := strings.Cut(prompt, "\n")
	if strings.TrimSpace(line) == cardPromptOpening {
		if name := cardName(rest); name != "" {
			line = name
		}
	}
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > 100 {
		line = string(r[:100])
	}
	return line
}

// cardName reads the card's name from a card prompt's header: the "Task"
// line that directly follows the "Epic:" line. Empty when there is none.
func cardName(header string) string {
	_, after, ok := strings.Cut(header, "Epic: ")
	if !ok {
		return ""
	}
	_, after, _ = strings.Cut(after, "\n")
	task, _, _ := strings.Cut(after, "\n")
	if !strings.HasPrefix(task, "Task ") {
		return ""
	}
	_, name, _ := strings.Cut(task, ": ")
	return strings.TrimSpace(name)
}
