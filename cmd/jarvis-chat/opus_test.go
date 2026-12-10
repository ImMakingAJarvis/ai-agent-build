package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
)

func TestCutOpus(t *testing.T) {
	cases := []struct {
		in    string
		task  string
		isFix bool
		ok    bool
	}{
		{"!opus fix the hard thing", "fix the hard thing", false, true},
		{"!opusfix the dashboard 500s", "the dashboard 500s", true, true},
		{"!opus   multi\nline task", "multi\nline task", false, true},
		{"!opus\tjarvis-jobs next", "jarvis-jobs next", false, true},
		{"!OPUS caps", "caps", false, true},          // case-insensitive
		{"!OpusFix caps", "caps", true, true},        // ...and for the fix form
		{"!opus", "", false, true},                   // the command, but no task
		{"!opus   ", "", false, true},               // ...even with only spaces
		{"!opusfix", "", true, true},                // the fix command, no task
		{"!opusify this", "", false, false},         // word boundary required
		{"!opusx y", "", false, false},              // ...also for the fix form
		{"!opus-fix the fan", "", false, false},     // not a spelling we claim
		{"hello !opus x", "", false, false},         // must start the message
		{"opus x", "", false, false},                //
		{"!op", "", false, false},                   //
		{"", "", false, false},                      //
		// The other commands are different: !opus must not claim them.
		{"!igpu restart the brain", "", false, false},
		{"!fix the fan curve", "", false, false},
		{"!build x", "", false, false},
		{"!photo a red panda", "", false, false},
	}
	for _, c := range cases {
		task, isFix, ok := cutOpus(c.in)
		if ok != c.ok || task != c.task || isFix != c.isFix {
			t.Errorf("cutOpus(%q) = %q %v %v; want %q %v %v", c.in, task, isFix, ok, c.task, c.isFix, c.ok)
		}
	}
	// And the reverse: the other cutters must not claim !opus / !opusfix.
	if _, ok := cutIGPU("!opus fix the hard thing"); ok {
		t.Error("cutIGPU claimed !opus")
	}
	if _, _, ok := cutBuildFix("!opusfix the dashboard 500s"); ok {
		t.Error("cutBuildFix claimed !opusfix")
	}
	if _, _, _, ok := cutPhotoCmd("!opus x"); ok {
		t.Error("cutPhotoCmd claimed !opus")
	}
}

func TestOpusTitle(t *testing.T) {
	if got := opusTitle("  fix the fan curve \nthen verify", false); got != "opus: fix the fan curve" {
		t.Errorf("title = %q", got)
	}
	if got := opusTitle("fix the fan curve", true); got != "opusfix: fix the fan curve" {
		t.Errorf("title = %q", got)
	}
	// A long first line is cut to 80 bytes without splitting a rune.
	long := strings.Repeat("é", 100) // 2 bytes each
	got := opusTitle(long, false)
	body := strings.TrimPrefix(got, "opus: ")
	if len(body) > 80 || !utf8.ValidString(body) || body == "" {
		t.Errorf("long title body = %d bytes, valid=%v", len(body), utf8.ValidString(body))
	}
}

func TestEnqueueOpusJob(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)
	in := chat.Incoming{ChannelID: "c1", MessageID: "m1"}
	task := "the dashboard /logs page 500s after a swap window\nfind the cause and fix it"
	id, err := enqueueOpusJob(in, task, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(id, "chat-") {
		t.Fatalf("id %q", id)
	}
	s, err := agentjob.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	j, err := s.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	// Routed explicitly to the Opus worker: the spec driver is what
	// agent-run runs the round on (the claude binary pinned to Opus).
	if j.Driver != "opus" {
		t.Errorf("driver = %q, want opus", j.Driver)
	}
	if !j.HasTag(agentjob.TagOpusDirect) {
		t.Errorf("tags = %v, want %q", j.Tags, agentjob.TagOpusDirect)
	}
	if j.HasTag(agentjob.TagIGPUDirect) || j.HasTag(agentjob.TagPhoto) || j.HasTag(agentjob.TagNightly) {
		t.Errorf("tags = %v: an !opus job is none of igpu/photo/nightly", j.Tags)
	}
	if j.Status != agentjob.Ready {
		t.Errorf("status = %q, want ready", j.Status)
	}
	if j.Class != agentjob.ClassBuild || j.Priority != chatJobPriority {
		t.Errorf("class/priority = %q/%d, want build/%d", j.Class, j.Priority, chatJobPriority)
	}
	if j.Source != "discord" || j.DiscordChannelID != "c1" || j.DiscordMessageID != "m1" {
		t.Errorf("source/discord ids = %q %q %q", j.Source, j.DiscordChannelID, j.DiscordMessageID)
	}
	if j.Title != "opus: the dashboard /logs page 500s after a swap window" {
		t.Errorf("title = %q", j.Title)
	}
	// The whole task — every line, not just the title line — reaches the
	// round verbatim: the opus driver runs the full harness, so the task
	// is the instructions.
	if j.Instructions != task {
		t.Errorf("instructions = %q, want the task verbatim", j.Instructions)
	}
	// Queueing must never touch the running round.
	for _, sig := range []string{"pause-signal", "restart-signal"} {
		if _, err := os.Stat(filepath.Join(dir, sig)); !os.IsNotExist(err) {
			t.Errorf("%s must not be created", sig)
		}
	}
}

// !opusfix is the owner's "top of the queue" form: fix band, fixnow
// priority — level with !fixnow / !photonow / !igpu, no queue of its own.
func TestEnqueueOpusFixJobGoesToTop(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)
	id, err := enqueueOpusJob(chat.Incoming{}, "the voice service drops calls; fix it", true)
	if err != nil {
		t.Fatal(err)
	}
	s, err := agentjob.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	j, err := s.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if j.Driver != "opus" {
		t.Errorf("driver = %q, want opus", j.Driver)
	}
	if j.Class != agentjob.ClassFix {
		t.Errorf("class = %q, want fix", j.Class)
	}
	if j.Priority != fixNowJobPriority {
		t.Errorf("priority = %d, want %d (top of the fix band)", j.Priority, fixNowJobPriority)
	}
	if !j.HasTag(agentjob.TagOpusDirect) {
		t.Errorf("tags = %v, want %q", j.Tags, agentjob.TagOpusDirect)
	}
	if j.Title != "opusfix: the voice service drops calls; fix it" {
		t.Errorf("title = %q", j.Title)
	}
}

func TestEnqueueOpusJobRejectsEmpty(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	if _, err := enqueueOpusJob(chat.Incoming{}, "  \n ", false); err == nil {
		t.Error("empty task must be rejected")
	}
	if _, err := enqueueOpusJob(chat.Incoming{}, "  \n ", true); err == nil {
		t.Error("empty fix task must be rejected")
	}
}

func TestOpusConfirm(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	got := opusConfirm("chat-9", true, true)
	for _, want := range []string{"chat-9", "top of the fix band", "Opus", "after the current round"} {
		if !strings.Contains(got, want) {
			t.Errorf("confirm missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "ANTHROPIC_API_KEY is not set") {
		t.Errorf("confirm must not warn about the key when it is set:\n%s", got)
	}
	os.Unsetenv("ANTHROPIC_API_KEY")
	got = opusConfirm("chat-9", false, false)
	if !strings.Contains(got, "ANTHROPIC_API_KEY is not set") {
		t.Errorf("confirm must warn when the key is missing:\n%s", got)
	}
	if !strings.Contains(got, "build band") {
		t.Errorf("plain !opus confirm must say where the job went:\n%s", got)
	}
}