package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewlocal"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewround"
)

var bundleName = regexp.MustCompile(`^pr-[0-9]+-r[0-9]+$`)

// Runner polls review bundles and runs one bounded reviewer conversation for
// each bundle. The offline tools never expose a shell or a general HTTP client.
type Runner struct {
	Inbox, Outbox string
	Client        reviewlocal.Client
	Prompt        string
	Poll          time.Duration
	MaxTurns      int
	MaxTokens     int
	Log           func(string, ...any)
}

func (r Runner) defaults() Runner {
	if r.Poll <= 0 {
		r.Poll = 2 * time.Second
	}
	if r.MaxTurns <= 0 {
		r.MaxTurns = 40
	}
	if r.MaxTokens <= 0 {
		r.MaxTokens = 8000
	}
	if r.Log == nil {
		r.Log = log.Printf
	}
	return r
}

func (r Runner) logf(format string, args ...any) {
	if r.Log != nil {
		r.Log(format, args...)
	}
}

// next returns the lexically first unreviewed bundle. A bundle is complete
// only when its matching outbox contains a verdict.json.
func (r Runner) next(ctx context.Context) (string, bool) {
	if ctx.Err() != nil {
		return "", false
	}
	entries, err := os.ReadDir(r.Inbox)
	if err != nil {
		r.logf("review-offline: read inbox: %v", err)
		return "", false
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		if !entry.IsDir() || !bundleName.MatchString(entry.Name()) {
			continue
		}
		verdict := filepath.Join(r.Outbox, entry.Name(), "verdict.json")
		if _, err := os.Stat(verdict); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			r.logf("review-offline: stat verdict for %s: %v", entry.Name(), err)
			continue
		}
		return filepath.Join(r.Inbox, entry.Name()), true
	}
	return "", false
}

// RunOnce reviews at most one bundle. The boolean reports whether a bundle
// was found, including when reading its request or talking to the engine fails.
func (r Runner) RunOnce(ctx context.Context) (bool, error) {
	r = r.defaults()
	dir, ok := r.next(ctx)
	if !ok {
		return false, nil
	}
	req, err := reviewround.ReadRequest(dir)
	if err != nil {
		return true, fmt.Errorf("review-offline: read request: %w", err)
	}

	offline := reviewlocal.Offline{
		Inbox:   dir,
		Outbox:  filepath.Join(r.Outbox, filepath.Base(dir)),
		Changed: req.Files,
	}
	msgs := []reviewlocal.Message{
		{Role: "system", Content: r.Prompt},
		{Role: "user", Content: fmt.Sprintf("Review PR #%d round %d of %d. The change is in change.patch, the head tree is in tree/ and the request is in request.json. Use write_verdict when you are done.", req.PR, req.Round, req.MaxRounds)},
	}
	toolDefs := offline.Tools()

	for turn := 0; turn < r.MaxTurns; turn++ {
		reply, err := r.Client.Chat(ctx, msgs, toolDefs, r.MaxTokens)
		if err != nil {
			return true, err
		}
		msg := reply.Message
		msg.Role = "assistant"
		msgs = append(msgs, msg)

		saved := false
		for _, call := range msg.ToolCalls {
			result, callErr := offline.Call(call.Function.Name, call.Function.Arguments)
			if callErr != nil {
				// Return tool errors to the model so it can correct the call.
				result = "error: " + callErr.Error()
			}
			msgs = append(msgs, reviewlocal.Message{Role: "tool", ToolCallID: call.ID, Content: result})
			if call.Function.Name == "write_verdict" && result == "verdict saved" {
				saved = true
			}
		}
		if saved {
			return true, nil
		}
	}
	return true, fmt.Errorf("review-offline: no verdict after %d turns", r.MaxTurns)
}

// Run polls until cancellation. Errors are logged and retried after a pause;
// an empty inbox is the normal idle case.
func (r Runner) Run(ctx context.Context) error {
	r = r.defaults()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		found, err := r.RunOnce(ctx)
		if err != nil {
			r.logf("%v", err)
		}
		if !found || err != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(r.Poll):
			}
		}
	}
}
