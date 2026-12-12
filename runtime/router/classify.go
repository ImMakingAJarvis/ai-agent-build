package router

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
)

// classifyMaxTokens bounds the classify reply: the answer is one short JSON
// object, so it cannot usefully need more than this.
const classifyMaxTokens = 256

// classifyPrompt is the fixed system prompt: the brain names what the work
// item is with exactly one JSON object, or with an empty one when it has no
// opinion.
const classifyPrompt = `You are the work-item router of the Jarvis agent runtime. For the work item the user gives you, reply with exactly one JSON object and nothing else - no prose, no code fences, no second object:
{"capability":"","model":"","class":"","priority":0}
capability is empty or the exact name of one capability from the catalog. model is empty or the model that should serve the item. class is empty, "fix", "build" or "background". priority is 0 or the owner's queue order (higher runs first). An all-empty object means you have no opinion; use it when the item is ambiguous.`

// classifyUser renders the catalog and the job into the single user
// message: the capability catalog first, then the work item's title and
// instructions. The fake engine keys a conversation on this text, so tests
// script it through the same helper.
func classifyUser(catalog string, job agentjob.Job) string {
	return "Capabilities:\n" + catalog +
		"\n\nWork item:\nTitle: " + job.Title +
		"\nInstructions: " + job.Instructions
}

// Classify asks the brain what a work item is (card m9-4e, the router's
// last step): one Chat in the given slot - the fixed system prompt plus the
// capability catalog and the job's title and instructions, asking for
// exactly one JSON object {"capability","model","class","priority"} -
// streamed to the end and parsed. Capability must be empty or match
// [a-z0-9.]+; class must be empty or fix, build or background; anything
// else is an error. An all-empty decision is a valid "no opinion" answer.
//
// The caller erases the slot afterwards: it holds the classify
// conversation, not the task's. The router is a hint, not a gate: a failed
// or unparseable answer comes back as an error and the caller leaves the
// job at the default local model.
func Classify(ctx context.Context, e engine.Engine, slot int, catalog string, job agentjob.Job) (Decision, error) {
	stream, err := e.Chat(ctx, engine.ChatRequest{
		Slot: slot,
		Messages: []engine.Message{
			{Role: "system", Content: classifyPrompt},
			{Role: "user", Content: classifyUser(catalog, job)},
		},
		MaxTokens: classifyMaxTokens,
	})
	if err != nil {
		return Decision{}, err
	}
	defer stream.Close()

	// Stream to the end: the text chunks carry the reply, and the Done
	// chunk's message is the fallback for a backend that emits no deltas.
	var (
		text strings.Builder
		done *engine.Message
	)
	for {
		ch, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Decision{}, fmt.Errorf("router: classify stream: %w", err)
		}
		if ch.Err != nil {
			return Decision{}, fmt.Errorf("router: classify stream: %w", ch.Err)
		}
		text.WriteString(ch.Text)
		if ch.Done {
			done = ch.Message
			break
		}
	}
	reply := text.String()
	if reply == "" && done != nil {
		reply = done.Content
	}

	var a struct {
		Capability string `json:"capability"`
		Model      string `json:"model"`
		Class      string `json:"class"`
		Priority   int    `json:"priority"`
	}
	if err := json.Unmarshal([]byte(reply), &a); err != nil {
		return Decision{}, fmt.Errorf("router: classify reply is not one JSON object: %w", err)
	}
	if a.Capability != "" && !capNameRe.MatchString(a.Capability) {
		return Decision{}, fmt.Errorf("router: classify capability %q is not [a-z0-9.]+", a.Capability)
	}
	switch a.Class {
	case "", agentjob.ClassFix, agentjob.ClassBuild, agentjob.ClassBackground:
	default:
		return Decision{}, fmt.Errorf("router: classify class %q is not fix, build or background", a.Class)
	}
	return Decision{Capability: a.Capability, Model: a.Model, Class: a.Class, Priority: a.Priority}, nil
}

// capNameRe: a capability name is the catalog's own spelling - lowercase,
// digits and dots only.
var capNameRe = regexp.MustCompile(`^[a-z0-9.]+$`)