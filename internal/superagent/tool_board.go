package superagent

import (
	"context"
	"fmt"
	"regexp"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
)

var boardItemRe = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[0-9]+$`)

// boardTool exposes Plane board items through the jarvis-board CLI. Writes
// remain queued by the CLI's board outbox rather than calling Plane directly.
type boardTool struct{}

// Manifest declares the opt-in Plane board tool and its CLI setting.
func (boardTool) Manifest() ToolManifest {
	return ToolManifest{
		ID:      "plane-board",
		Name:    "Plane board",
		Summary: "read and update Plane board items through jarvis-board",
		Tool:    "board",
		Args:    `{"op":"item|link|comment|state|done|describe","item":"AAB-4","text":"...","state":"In progress"} — Plane board items through jarvis-board: item and link read; comment, state, done and describe write (the write goes through the board outbox, so a Plane outage queues it instead of failing the round)`,
		Settings: []plugin.Field{
			{
				Key:     "board_bin",
				Label:   "jarvis-board binary",
				Help:    "path to the jarvis-board CLI; empty uses the one on PATH",
				Type:    plugin.TypeString,
				Default: "",
			},
		},
		DefaultEnabled: false,
		Write:          true,
	}
}

// Execute runs one board operation through the configured CLI. The CLI's
// output is bounded for the round; command failures are returned to the caller.
func (boardTool) Execute(ctx context.Context, env ToolEnv, args map[string]any) (string, error) {
	op := argStr(args, "op", "")
	item := argStr(args, "item", "")
	if !boardItemRe.MatchString(item) {
		return "", fmt.Errorf("board: item must look like AAB-4 (got %q)", item)
	}
	if env.Run == nil {
		return "", fmt.Errorf("board: no command runner")
	}

	bin := argStr(env.Values, "board_bin", "")
	if bin == "" {
		bin = "jarvis-board"
	}
	run := func(cliArgs ...string) (string, error) {
		out, err := env.Run(ctx, bin, cliArgs...)
		if err != nil {
			return "", err
		}
		return truncate(out, maxOutput), nil
	}

	switch op {
	case "item":
		return run("item", item)
	case "link":
		return run("link", item)
	case "comment":
		text := argStr(args, "text", "")
		if text == "" {
			return "", fmt.Errorf("board comment needs text")
		}
		return run("comment", item, text)
	case "state":
		state := argStr(args, "state", "")
		if state == "" {
			return "", fmt.Errorf("board state needs a state")
		}
		text := argStr(args, "text", "")
		if text == "" {
			return run("state", item, state)
		}
		return run("state", item, state, text)
	case "done":
		return run("done", item, argStr(args, "text", ""))
	case "describe":
		return "", fmt.Errorf("board describe is not available from a round: use write_file and jarvis-board describe from the shell")
	default:
		return "", fmt.Errorf("board op must be item, link, comment, state, done or describe (got %q)", op)
	}
}

var _ ToolPlugin = boardTool{}
