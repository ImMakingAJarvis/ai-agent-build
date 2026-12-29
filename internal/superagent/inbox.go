package superagent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

const inboxSourceTimeout = 15 * time.Second

// Source is one event source. Drain returns its unread lines, or an error
// when the source could not be read.
type Source interface {
	Name() string
	Drain(ctx context.Context) ([]string, error)
}

// Inbox merges the event sources in order. A slow or broken source is skipped
// so it cannot prevent the round from starting.
type Inbox struct {
	Sources []Source
}

// Drain returns the merged, source-prefixed lines. Each source gets its own
// bounded context; failures and deadlines are deliberately fail-open.
func (i *Inbox) Drain(ctx context.Context) []string {
	var lines []string
	for _, source := range i.Sources {
		if source == nil {
			continue
		}
		sourceCtx, cancel := context.WithTimeout(ctx, inboxSourceTimeout)
		drained, err := source.Drain(sourceCtx)
		sourceCtxErr := sourceCtx.Err()
		cancel()
		if err != nil || sourceCtxErr != nil {
			continue
		}
		for _, line := range drained {
			lines = append(lines, fmt.Sprintf("[%s] %s", source.Name(), line))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	s := strings.Join(lines, "\n")
	if s == "" {
		return nil
	}
	// Keep the result line-oriented after applying the same whole-output cap
	// used by the other superagent observations.
	return strings.Split(truncate(s, maxOutput), "\n")
}

type mailboxSource struct {
	Identity string
	Bin      string
	N        int
}

func (mailboxSource) Name() string { return "mailbox" }

func (m mailboxSource) Drain(ctx context.Context) ([]string, error) {
	n := m.N
	if n == 0 {
		n = 10
	}
	out, err := exec.CommandContext(ctx, resolveMQBin(m.Bin), "inbox", m.Identity, "-n", strconv.Itoa(n)).CombinedOutput()
	if err != nil || ctx.Err() != nil {
		// A missing bin, a failed CLI, or a wedged broker yields no mail;
		// the inbox remains durable and can be retried next round.
		return nil, nil
	}
	s := strings.TrimSpace(string(out))
	if s == "" || s == queue.MailboxQueueName(m.Identity)+": empty" {
		return nil, nil
	}
	return nonBlankLines(s), nil
}

type boardSource struct {
	Bin string
}

func (boardSource) Name() string { return "board" }

// Drain reads unread board posts. `jarvis-mq board unread` advances the job's
// board cursor, so a drained post is not drained twice; it prints nothing when
// the message-board plugin is off.
func (b boardSource) Drain(ctx context.Context) ([]string, error) {
	out, err := exec.CommandContext(ctx, resolveMQBin(b.Bin), "board", "unread").CombinedOutput()
	if err != nil || ctx.Err() != nil {
		return nil, nil
	}
	s := strings.TrimSpace(string(out))
	if s == "" {
		return nil, nil
	}
	return nonBlankLines(s), nil
}

// DefaultInbox returns the standard mailbox and message-board sources.
func DefaultInbox(identity string) *Inbox {
	return &Inbox{Sources: []Source{mailboxSource{Identity: identity}, boardSource{}}}
}

func resolveMQBin(bin string) string {
	if bin != "" {
		return bin
	}
	const installed = "/usr/local/bin/jarvis-mq"
	if _, err := os.Stat(installed); err == nil {
		return installed
	}
	return "jarvis-mq"
}

func nonBlankLines(s string) []string {
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}
