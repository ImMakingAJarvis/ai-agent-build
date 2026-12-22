// enqueue publishes a test job to the RabbitMQ task queue. It lives under
// testtools/ (not cmd/): it is the manual verification publisher used by
// the "Verify live" step of specs/worker.md, not a deployed command.
// Run it with: go run ./testtools/enqueue ...
//
// Usage:
//
//	enqueue --type=voice --id=test-001 --prompt="Say hello"
//	enqueue --type=fix --id=test-002 --prompt="Fix the login bug"
//	enqueue --type=image --id=test-003 --prompt="A red panda in snow"
//	enqueue --type=coding --id=test-004 --prompt="Write a Go hello world"
//	enqueue --type=background --id=test-005 --prompt="Benchmark the model"
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

func main() {
	jobType := flag.String("type", "background", "job type: voice, fix, image, coding, background")
	jobID := flag.String("id", fmt.Sprintf("cli-%d", time.Now().Unix()), "unique job id")
	prompt := flag.String("prompt", "", "prompt or description for the job")
	forceAPI := flag.Bool("force-api", false, "force dispatch to Claude API")
	modelOverride := flag.String("model-override", "", "override model selection")
	effort := flag.String("effort", "",
		"reasoning effort: off, low, medium, high, xhigh, max (default: off for voice, medium otherwise)")
	flag.Parse()

	if *prompt == "" {
		log.Fatal("--prompt is required")
	}

	msg := queue.Message{
		ID:        *jobID,
		Type:      *jobType,
		Priority:  1,
		CreatedAt: time.Now().UTC(),
		Source:    "cli",
		Payload: map[string]string{
			"prompt": *prompt,
		},
		ForceAPI:        *forceAPI,
		ModelOverride:   *modelOverride,
		ReasoningEffort: queue.CanonicalEffort(*effort, *jobType),
	}

	// Set priority based on type (per-message priority within the queue;
	// image sits between fix and coding, matching the queue order).
	switch *jobType {
	case "voice":
		msg.Priority = 10
	case "image":
		msg.Priority = 9
	case "fix":
		msg.Priority = 7
	case "coding":
		msg.Priority = 5
	default:
		msg.Priority = 1
	}

	conn, err := queue.NewConn()
	if err != nil {
		log.Fatalf("connect: %v", err)
	}
	defer conn.Close()

	routingKey := *jobType + ".default"
	if err := conn.Publish(msg, routingKey); err != nil {
		log.Fatalf("publish: %v", err)
	}

	fmt.Printf("Enqueued job %s → %s queue (routing key: %s)\n", msg.ID, *jobType, routingKey)
	os.Exit(0)
}
