package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/hermes"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/photo"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

const chatJobPriority = 80

// fixNowJobPriority places a !fixnow job at the top of the fix band — ahead
// of every other fix, including a !photonow — so once the current round is
// interrupted it is the very next work pulled. It matches photoNowJobPriority
// (both are "do this before anything else" top-of-fix-band actions).
const fixNowJobPriority = 1000

type scheduleBlock struct {
	Title        string
	Instructions string
}

// cutBuildFix recognizes the queueing commands: !build (build band),
// !fix (fix band) and !fixnow (top of the fix band, interrupts the running
// round — the "stop whatever is being worked on and do this first" action).
// !fixnow is matched before !fix so its prefix is never swallowed; a word
// boundary is required so !fixnowxyz is not cut as !fixnow.
func cutBuildFix(content string) (kind, rest string, ok bool) {
	low := strings.ToLower(content)
	switch {
	case strings.HasPrefix(low, "!build"):
		return "build", strings.TrimSpace(content[len("!build"):]), true
	case strings.HasPrefix(low, "!fixnow"):
		rest = content[len("!fixnow"):]
		if rest != "" && rest[0] != ' ' && rest[0] != '\t' && rest[0] != '\n' {
			return "", "", false
		}
		return "fixnow", strings.TrimSpace(rest), true
	case strings.HasPrefix(low, "!fix"):
		return "fix", strings.TrimSpace(content[len("!fix"):]), true
	default:
		return "", "", false
	}
}

func titleAndBody(rest string) (title, body string) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", ""
	}
	first, after, _ := strings.Cut(rest, "\n")
	title = strings.TrimSpace(first)
	if len(title) > 80 {
		title = strings.TrimSpace(title[:80])
	}
	body = strings.TrimSpace(after)
	if body == "" {
		body = rest
	}
	return title, body
}

func parseSchedule(text string) (block scheduleBlock, found, malformed bool, stripped string) {
	stripped = text
	body, foundFence := extractFence(text, "schedule")
	if !foundFence {
		body, foundFence = extractPrefixBlock(text)
	}
	if !foundFence {
		// No SCHEDULE header: the brain sometimes emits the fields bare
		// ("title: …" / "instructions: …"). It is the same intent with the
		// header dropped, and pasting it back at the owner is the bug that
		// job chat-1796889014-fec6 is about — so recognise it and strip it
		// either way. Any prose in front of the block stays visible.
		if start, ok := bareBlockStart(text); ok {
			title, instructions := parseTitleInstructions(text[start:])
			head := strings.TrimSpace(text[:start])
			if title == "" || instructions == "" {
				return scheduleBlock{}, true, true, head
			}
			return scheduleBlock{Title: title, Instructions: instructions}, true, false, head
		}
		return scheduleBlock{}, false, false, text
	}
	title, instructions := parseTitleInstructions(body)
	if title == "" || instructions == "" {
		return scheduleBlock{}, true, true, stripSchedule(text)
	}
	return scheduleBlock{Title: title, Instructions: instructions}, true, false, stripSchedule(text)
}

// bareBlockStart returns the offset of a headerless SCHEDULE block: the
// first line starting with "title:" that is followed by an "instructions:"
// line. Requiring both keeps an ordinary reply that happens to mention a
// title (a config key, a job name) from being eaten — a half-written block
// is left as text rather than silently consumed.
func bareBlockStart(text string) (int, bool) {
	offset := 0
	titleAt := -1
	for _, line := range strings.Split(text, "\n") {
		low := strings.ToLower(strings.TrimSpace(line))
		if titleAt < 0 {
			if strings.HasPrefix(low, "title:") {
				titleAt = offset
			}
		} else if strings.HasPrefix(low, "instructions:") {
			return titleAt, true
		}
		offset += len(line) + 1 // +1 for the newline
	}
	return 0, false
}

func extractFence(text, lang string) (body string, found bool) {
	low := strings.ToLower(text)
	open := "```" + strings.ToLower(lang)
	i := strings.Index(low, open)
	if i < 0 {
		return "", false
	}
	start := i + len(open)
	// skip optional newline after the fence tag
	rest := text[start:]
	if r := strings.TrimLeft(rest, " \t"); strings.HasPrefix(r, "\n") {
		rest = strings.TrimPrefix(strings.TrimLeft(rest, " \t"), "\n")
	}
	end := strings.Index(rest, "```")
	if end < 0 {
		return strings.TrimSpace(rest), true
	}
	return strings.TrimSpace(rest[:end]), true
}

func extractPrefixBlock(text string) (body string, found bool) {
	low := strings.ToLower(text)
	i := strings.Index(low, "schedule:")
	if i < 0 {
		return "", false
	}
	// require start of line
	if i > 0 && text[i-1] != '\n' {
		return "", false
	}
	return strings.TrimSpace(text[i+len("schedule:"):]), true
}

func parseTitleInstructions(body string) (title, instructions string) {
	var inst []string
	inInst := false
	for _, line := range strings.Split(body, "\n") {
		trim := strings.TrimSpace(line)
		low := strings.ToLower(trim)
		switch {
		case strings.HasPrefix(low, "title:"):
			title = strings.TrimSpace(trim[len("title:"):])
			inInst = false
		case strings.HasPrefix(low, "instructions:"):
			rest := strings.TrimSpace(trim[len("instructions:"):])
			inInst = true
			if rest != "" {
				inst = append(inst, rest)
			}
		case inInst:
			inst = append(inst, line)
		}
	}
	return title, strings.TrimSpace(strings.Join(inst, "\n"))
}

func stripSchedule(text string) string {
	low := strings.ToLower(text)
	if i := strings.Index(low, "```schedule"); i >= 0 {
		endRel := strings.Index(text[i+3:], "```")
		if endRel >= 0 {
			end := i + 3 + endRel + 3
			return strings.TrimSpace(text[:i] + text[end:])
		}
		return strings.TrimSpace(text[:i])
	}
	if i := strings.Index(low, "schedule:"); i >= 0 && (i == 0 || text[i-1] == '\n') {
		return strings.TrimSpace(text[:i])
	}
	return strings.TrimSpace(text)
}

func newChatJobID() string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	return fmt.Sprintf("chat-%d-%s", time.Now().Unix(), hex.EncodeToString(b))
}

// agentRunUp reports whether the host agent-run loop is alive — the check
// (and the reasoning behind it) lives in hermes.AgentRunLoopUp, shared with
// the check_status action.
func agentRunUp() bool {
	return hermes.AgentRunLoopUp()
}

// enqueueConfirm is the owner-facing note that work was scheduled. It names
// the job: the owner could not tell from "Queued agent job chat-…" whether
// the thing he asked for was the job that got created (job
// chat-1796889014-fec6), so the title goes in the message.
func enqueueConfirm(id, title string) string {
	if loopJobsOn() {
		return fmt.Sprintf("Queued agent job %s. The loop-jobs switch is on: loopd takes it at its next tick (agent-run skips loop-driver jobs).", id)
	}
	name := strings.TrimSpace(title)
	if name == "" {
		name = "job"
	}
	if len(name) > 80 {
		name = strings.TrimSpace(name[:80])
	}
	base := fmt.Sprintf("Queued agent job %s — %q — for the worker.", id, name)
	if agentRunUp() {
		return base + " agent-run is up; it will pick this up at the next checkpoint."
	}
	return base + " agent-run is not running, so it will wait."
}

// loopJobsOn reports whether chat-queued agent jobs go to loopd instead
// of agent-run: the marker file $JARVIS_CONF/loop-jobs (default
// ~/.config/jarvis/loop-jobs; the no-cloud toggle's pattern — a switch,
// not a job). With the file present, enqueueFromChat stores driver
// "loop", which agent-run's NextExcluding skips and loopd's NextLoop
// claims; removing the file rolls back to driver "local" with agent-run
// untouched as the fallback path.
func loopJobsOn() bool {
	dir := os.Getenv("JARVIS_CONF")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		dir = filepath.Join(home, ".config", "jarvis")
	}
	_, err := os.Stat(filepath.Join(dir, "loop-jobs"))
	return err == nil
}

// fixNowConfirm is the owner reply to a !fixnow: the fix is queued at the top
// of the fix band and the current round is being interrupted (its context
// saved so it resumes right after the fix runs).
func fixNowConfirm(id string) string {
	return fmt.Sprintf("!fixnow: queued %s at the top of the fix band and interrupted the current round. The interrupted job's work is saved and it picks back up right after this fix runs.", id)
}

func enqueueFromChat(in chat.Incoming, class, title, instructions string, priority int, tags ...string) (id string, err error) {
	if title == "" {
		return "", fmt.Errorf("empty title")
	}
	store, err := agentjob.Open(agentjob.DataDir())
	if err != nil {
		return "", err
	}
	id = newChatJobID()
	// The cutover switch: with ~/.config/jarvis/loop-jobs present the
	// job goes to loopd (driver "loop"); otherwise agent-run takes it
	// as before (driver "local").
	driver := "local"
	if loopJobsOn() {
		driver = agentjob.DriverLoop
	}
	_, err = store.Ingest(agentjob.Spec{
		ID:               id,
		Owner:            users.Resolve(in.Owner),
		Title:            title,
		Instructions:     instructions,
		Driver:           driver,
		Class:            class,
		Priority:         priority,
		Source:           "discord",
		DiscordChannelID: in.ChannelID,
		DiscordMessageID: in.MessageID,
		Tags:             tags,
	})
	return id, err
}

// photoJobPriority / photoNowJobPriority place photo work in the queue. A
// plain !photo sits at the top of the build band — after every fix, ahead of
// ordinary build work ("lower than fix, higher than build") — while a
// !photonow sits at the top of the fix band, ahead of ordinary fixes, so it
// is pulled before anything else once the current round is interrupted.
const (
	photoJobPriority    = 999
	photoNowJobPriority = 1000
)

// enqueuePhotoJob stores a queued photo: the brain-expanded prompt goes to a
// sidecar file (the jarvis-photo code executor reads it), and the job
// itself is tagged photo so the swap-window watcher brackets it and the
// runner executes it without a model round. size is the requested frame
// ("16x9", ...) — stored to its own sidecar file — or "" for the service
// default (square). refBytes is the photo of the subject the image should
// keep (a pasted/uploaded image); when non-empty it is stored to the
// reference sidecar and the executor generates with the reference-capable
// model. now=true places the job at the top of the fix band instead of the
// top of the build band.
func enqueuePhotoJob(in chat.Incoming, raw, usedPrompt, size string, now bool, refBytes []byte) (id string, err error) {
	if strings.TrimSpace(usedPrompt) == "" {
		return "", fmt.Errorf("empty prompt")
	}
	dataDir := agentjob.DataDir()
	store, err := agentjob.Open(dataDir)
	if err != nil {
		return "", err
	}
	id = newChatJobID()
	// Store the prompt first so the round can always read it back.
	if err := photo.WritePrompt(dataDir, id, usedPrompt); err != nil {
		return "", err
	}
	if size != "" {
		if err := photo.WriteSize(dataDir, id, size); err != nil {
			return "", err
		}
	}
	if len(refBytes) > 0 {
		if err := photo.WriteRefBytes(dataDir, id, refBytes); err != nil {
			return "", err
		}
	}
	class, prio := agentjob.ClassBuild, photoJobPriority
	if now {
		class, prio = agentjob.ClassFix, photoNowJobPriority
	}
	_, err = store.Ingest(agentjob.Spec{
		ID:               id,
		Owner:            users.Resolve(in.Owner),
		Title:            "photo: " + photoTitle(raw, size),
		Instructions:     photoJobInstructions(id),
		Driver:           "igpu",
		Class:            class,
		Priority:         prio,
		Source:           "discord",
		DiscordChannelID: in.ChannelID,
		DiscordMessageID: in.MessageID,
		Tags:             []string{photo.Tag},
	})
	return id, err
}

// photoJobInstructions is the canonical text of a photo job (shared with
// jarvis-jobs add). Photo work runs as code — the jarvis-photo executor,
// no model round — so the text only documents what the executor does.
func photoJobInstructions(id string) string {
	return photo.StandardInstructions(id)
}

// photoTitle builds a photo job's title: the trimmed raw prompt, with the
// size in front (when set) so a 16x9 photo is recognizable in the queue.
func photoTitle(raw, size string) string {
	t := shortTitle(raw)
	if size != "" {
		t = size + " " + t
	}
	return t
}

// shortTitle trims a photo prompt for use as the job title.
func shortTitle(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 60 {
		s = s[:60]
	}
	return s
}

func applySchedule(answer string, in chat.Incoming) (visible, extra string) {
	block, found, malformed, stripped := parseSchedule(answer)
	if !found {
		return answer, ""
	}
	visible = stripped
	if malformed {
		return visible, "SCHEDULE block is malformed (need title: and instructions:). Did not enqueue."
	}
	id, err := enqueueFromChat(in, agentjob.ClassBuild, block.Title, block.Instructions, chatJobPriority)
	if err != nil {
		return visible, "Could not enqueue the SCHEDULE job: " + err.Error()
	}
	return visible, enqueueConfirm(id, block.Title)
}

// used by tests to assert pause-signal is not created
func pauseSignalPath() string {
	conf := os.Getenv("JARVIS_CONF")
	if conf == "" {
		return ""
	}
	return conf + "/pause-signal"
}
