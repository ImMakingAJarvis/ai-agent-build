package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/art"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/config"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/hermes"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/memory"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/models"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/photomind"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/voices"
)

// hermesRunner wraps the Hermes agent for use as a Discord message handler.
// It provides the same typing/busy/timeout behavior as the basic chat handler
// but routes messages through Hermes for action execution.
type hermesRunner struct {
	agent     *hermes.Agent
	discord   *chat.Discord
	modelName string
	confDir   string
	photoSvc  *photomind.Service
}

// newHermesRunner creates a Hermes runner with the given bot configuration.
func newHermesRunner(botCfg config.BotConfig) *hermesRunner {
	confDir := os.Getenv("JARVIS_CONF")
	if confDir == "" {
		home, _ := os.UserHomeDir()
		confDir = filepath.Join(home, ".config", "jarvis")
	}

	modelName := os.Getenv("LOCAL_MODEL")
	if modelName == "" {
		modelName = defaultModel
	}

	agent := hermes.New(hermes.Config{
		Model:       modelName,
		MaxHistory:  20,
		AccessLevel: botCfg.AccessLevel,
		ChatSlot:    models.ChatSlotFromEnv(),
	})

	// Inject the Ollama client (runtime routing via withRuntime, m5-5l).
	ollamaClient := withRuntime(models.NewClient())
	agent.SetOllamaClient(ollamaClient)

	// Register default actions.
	for _, action := range hermes.DefaultActions() {
		agent.Register(action)
	}

	// Memory service: vector search over work logs, job history, queue.
	memClient := memory.NewClient(os.Getenv("MEMORY_URL"))
	agent.Register(hermes.MemoryAction(memClient))

	return &hermesRunner{
		agent:     agent,
		modelName: modelName,
		confDir:   confDir,
		photoSvc:  photomind.New(ollamaClient, modelName, art.New()),
	}
}

// SetDiscord links the Discord instance to this runner.
func (r *hermesRunner) SetDiscord(d *chat.Discord) {
	r.discord = d
}

// handleMessage processes an incoming message through Hermes.
func (r *hermesRunner) handleMessage(in chat.Incoming) {
	content := strings.TrimSpace(in.Content)
	if content == "" {
		return
	}

	// !pause works on the Hermes runner too.
	if content == "!pause" {
		_ = os.WriteFile(r.confDir+"/pause-signal", []byte("!pause"), 0o644)
		return
	}

	// !restart works on the Hermes runner too: kills the running round and
	// re-queues its job so the agent run starts over.
	if content == "!restart" {
		_ = os.WriteFile(r.confDir+"/restart-signal", []byte("!restart"), 0o644)
		if r.discord != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_ = r.discord.Notify(ctx, "Restarting the agent run: killing the current round and putting its job back in the queue.")
			cancel()
		}
		return
	}

	// !photo / !photoassist / !photocheck (and the "now" variants) work on
	// the Hermes runner too.
	if mode, size, prompt, ok := cutPhotoCmd(content); ok {
		handlePhoto(r.discord, r.photoSvc, in, r.confDir, mode, size, prompt)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), maxTimeout)
	defer cancel()

	// Start typing indicator.
	typingCtx, typingCancel := context.WithCancel(context.Background())
	defer typingCancel()
	go func() {
		ticker := time.NewTicker(typingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-typingCtx.Done():
				return
			case <-ticker.C:
				_ = r.discord.Typing()
			}
		}
	}()

	// Process through Hermes.
	reply, err := r.agent.Process(ctx, content)
	if err != nil {
		log.Printf("hermes runner: process error: %v", err)
		typingCancel()
		_ = r.discord.Notify(ctx, "Sorry, something went wrong processing your request.")
		return
	}

	typingCancel()

	if err := r.discord.Notify(ctx, reply); err != nil {
		log.Printf("hermes runner: notify: %v", err)
	}
}

// hermesSystemPrompt returns the system prompt for the Hermes runner bot.
func hermesSystemPrompt() string {
	return `You are Jarvis Hermes, the worker bot. You are smarter and more capable than the basic chatbot.

You can:
- Search the internet for up-to-date information
- Check system status and manage services
- Enqueue jobs for the coding worker
- Break complex tasks into smaller pieces for the worker
- Have conversations with the user

When the user asks about something you don't know, search the web first.
When the user wants something built, use enqueue_job or delegate to break it into pieces.
Keep replies brief and actionable.

` + voices.IGPUGuide + `

NoBrakes mode switches (auto mode, full auto, keep going) are not jobs:
the owner's !commands for them — !auto_mode on|off, !full_auto on|off,
!keep_going on|off, and the short forms !automode, !fullauto, !keepgoing —
go to the daemon and never reach you; do not answer one as a request, the
way you don't answer !build or !fix. If he asks in plain words to turn auto
mode or full auto on or off, flip it with the set_automode / set_fullauto
action. NEVER use enqueue_job or delegate to change a mode — a mode change
is a switch, not a job — and never tell him to run a !build or !fix job for
one. keep_going has no action: to change it he types !keep_going on|off.`
}
