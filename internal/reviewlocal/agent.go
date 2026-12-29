package reviewlocal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Chat is the local model's chat endpoint. The tools are fixed by the
// reviewer; the model cannot ask for a shell, web or HTTP tool.
type Chat interface {
	Chat(ctx context.Context, msgs []Message, tools []any, maxTokens int) (Reply, error)
}

// Agent runs one bounded review conversation over the restricted tools.
type Agent struct {
	Model         Chat
	Tools         *Runner
	ContextTokens int
	Log           func(format string, args ...any)
}

const (
	// The local model is served at 131072 tokens with thinking on. A review
	// that has not finished in 40 turns is an error, not a loop.
	maxTurns       = 40
	maxTurnTokens  = 14_000
	maxIdleReplies = 3
)

// Review runs the model until it returns a verdict or the bounded loop stops.
func (a *Agent) Review(ctx context.Context, pr int, branch string) (string, error) {
	msgs := []Message{
		{Role: "system", Content: Rules(a.Tools.ReadOnly)},
		{Role: "user", Content: Prompt(pr, branch, a.Tools.ReadOnly)},
	}
	tools := Tools(a.Tools.ReadOnly)
	idle, used := 0, 0
	for turn := 1; turn <= maxTurns; turn++ {
		// Leave room for a full turn, or the engine cuts the answer off.
		// The first turn establishes the token count; later turns must leave
		// room for another full reply.
		if turn > 1 && a.ContextTokens > 0 && used+maxTurnTokens/2 > a.ContextTokens {
			return "", fmt.Errorf("the review outgrew the reviewer's context (%d of %d tokens)", used, a.ContextTokens)
		}
		r, err := a.Model.Chat(ctx, msgs, tools, maxTurnTokens)
		if err != nil {
			return "", err
		}
		used = r.Tokens
		msg := r.Message
		msg.Role = "assistant"
		// A call cut off at the token limit is not JSON. Replace it before
		// sending the conversation back to the engine and tell the model why.
		cut := map[int]bool{}
		for i, c := range msg.ToolCalls {
			if !json.Valid([]byte(c.Function.Arguments)) {
				cut[i], msg.ToolCalls[i].Function.Arguments = true, "{}"
			}
		}
		msgs = append(msgs, msg)
		if len(msg.ToolCalls) == 0 {
			if text := strings.TrimSpace(msg.Content); text != "" {
				return text, nil
			}
			idle++
			if idle >= maxIdleReplies {
				return "", errors.New("the reviewer stopped using its tools without finishing")
			}
			msgs = append(msgs, Message{Role: "user", Content: "Continue with a tool call, or finish with your verdict."})
			continue
		}
		idle = 0
		for i, c := range msg.ToolCalls {
			out := ""
			switch {
			case cut[i]:
				out = "error: the call was cut off or was not valid JSON, so nothing was saved. Send it again, shorter."
			case a.ContextTokens > 0 && used > a.ContextTokens*2/3:
				out = "error: no room left for reading. Write the verdict now."
			default:
				var ok bool
				out, ok = a.Tools.Call(ctx, c.Function.Name, c.Function.Arguments)
				if !ok {
					out = fmt.Sprintf("error: there is no tool named %q. The only tools are the ones in your tool list: there is no shell, no web tool and no HTTP client.", c.Function.Name)
				}
			}
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			a.logf("turn %d (%d tokens): %s %.160s -> %.160s", turn, used, c.Function.Name,
				oneLine(c.Function.Arguments), oneLine(out))
			msgs = append(msgs, Message{Role: "tool", ToolCallID: c.ID, Content: out})
		}
	}
	return "", fmt.Errorf("the review did not finish after %d turns", maxTurns)
}

func (a *Agent) logf(format string, args ...any) {
	if a.Log != nil {
		a.Log(format, args...)
	}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
