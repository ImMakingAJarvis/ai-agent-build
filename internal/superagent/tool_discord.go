package superagent

import (
	"context"
	"fmt"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
)

// discordTool reaches the owner through Discord. Asking always goes through
// the queued job path; it never waits for an answer inside this round.
type discordTool struct{}

// Manifest declares the opt-in Discord tool and its CLI settings.
func (discordTool) Manifest() ToolManifest {
	return ToolManifest{
		ID:      "discord",
		Name:    "Discord",
		Summary: "notify the owner, or ask a question that parks the job",
		Tool:    "discord",
		Args:    `{"op":"notify|ask","text":"...","item":"AAB-4"} — notify sends the owner a Discord DM (jarvis-discord notify); ask runs jarvis-jobs ask, which parks the job so the answer arrives in the next round — it never waits inside this round; when you wait for a PR to be merged, say 'merge PR #N' in the text and its merge wakes the job too`,
		Settings: []plugin.Field{
			{
				Key:     "notify_bin",
				Label:   "jarvis-discord binary",
				Help:    "path to the jarvis-discord CLI; empty uses the one on PATH",
				Type:    plugin.TypeString,
				Default: "",
			},
			{
				Key:     "jobs_bin",
				Label:   "jarvis-jobs binary",
				Help:    "path to the jarvis-jobs CLI; empty uses the one on PATH",
				Type:    plugin.TypeString,
				Default: "",
			},
		},
		DefaultEnabled: false,
		Write:          true,
	}
}

// Execute runs one Discord operation through the configured CLI. Command
// output is bounded for the round and command failures are returned.
func (discordTool) Execute(ctx context.Context, env ToolEnv, args map[string]any) (string, error) {
	text := argStr(args, "text", "")
	if text == "" {
		return "", fmt.Errorf("discord needs text")
	}
	if env.Run == nil {
		return "", fmt.Errorf("discord: no command runner")
	}
	op := argStr(args, "op", "")

	run := func(bin string, cliArgs ...string) (string, error) {
		out, err := env.Run(ctx, bin, cliArgs...)
		if err != nil {
			return "", err
		}
		return truncate(out, maxOutput), nil
	}

	switch op {
	case "notify":
		notifyBin := argStr(env.Values, "notify_bin", "")
		if notifyBin == "" {
			notifyBin = "jarvis-discord"
		}
		cliArgs := []string{"notify"}
		if item := argStr(args, "item", ""); item != "" {
			cliArgs = append(cliArgs, "--item", item)
		}
		cliArgs = append(cliArgs, text)
		return run(notifyBin, cliArgs...)
	case "ask":
		if env.JobID == "" {
			return "", fmt.Errorf("discord ask needs a job (no JARVIS_JOB_ID in env) — use op notify and end the round instead")
		}
		jobsBin := argStr(env.Values, "jobs_bin", "")
		if jobsBin == "" {
			jobsBin = "jarvis-jobs"
		}
		return run(jobsBin, "ask", env.JobID, text)
	default:
		return "", fmt.Errorf("discord op must be notify or ask (got %q)", op)
	}
}

var _ ToolPlugin = discordTool{}
