// Command review-offline runs the local reviewer against review bundles.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/facts"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewlocal"
)

func envOrDefault(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func main() {
	ioDir := envOrDefault("REVIEW_IO_DIR", "/var/lib/jarvis/review-io")
	// The local reviewer is the planner model (config/facts.yaml).
	plannerModel, _ := facts.Default().Get("planner.default")
	model := envOrDefault("REVIEW_MODEL", plannerModel)
	promptFile := envOrDefault("REVIEW_PROMPT_FILE", "/prompts/review-offline.md")

	prompt, err := os.ReadFile(promptFile)
	if err != nil {
		log.Fatalf("review-offline: read prompt %s: %v", promptFile, err)
	}
	client := reviewlocal.Client{
		URL:   "http://engine",
		Model: model,
		HTTP:  reviewlocal.UnixHTTP(filepath.Join(ioDir, "sock", "engine.sock")),
	}
	runner := Runner{
		Inbox:  filepath.Join(ioDir, "inbox"),
		Outbox: filepath.Join(ioDir, "outbox"),
		Client: client,
		Prompt: string(prompt),
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runner.Run(ctx); err != nil && ctx.Err() == nil {
		log.Fatalf("review-offline: %v", err)
	}
}
