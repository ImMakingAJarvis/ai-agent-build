package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/msgboard"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugins/messageboard"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// fakePublisher records the board events instead of publishing them.
type fakePublisher struct {
	events []queue.Event
	err    error
}

func (f *fakePublisher) PublishBoardEvent(ctx context.Context, e queue.Event) error {
	f.events = append(f.events, e)
	return f.err
}

// newBoardTestEnv builds a boardEnv on miniredis with a fake publisher:
// everything a board subcommand or the hook needs, without a live stack.
func newBoardTestEnv(t *testing.T, enabled bool) (*boardEnv, *fakePublisher) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	b := msgboard.New(rdb, t.TempDir())
	t.Cleanup(func() {
		b.Close()
		rdb.Close()
	})
	fp := &fakePublisher{}
	e := &boardEnv{
		board:       b,
		pub:         fp,
		settings:    enabledCfg(t),
		out:         &bytes.Buffer{},
		jobID:       "job-x",
		identity:    "brain",
		model:       "qwen4",
		chans:       []string{"task-job-x"},
		chansSet:    true,
		claimIgnore: []string{"notes/"},
	}
	if !enabled {
		e.settings = settings.Default()
	}
	return e, fp
}

func enabledCfg(t *testing.T) settings.Settings {
	t.Helper()
	cfg := settings.Default()
	on := true
	cfg.SetPlugin(messageboard.ID, &on, nil)
	return cfg
}

func seedPost(t *testing.T, e *boardEnv, ch, from, kind, text, job string) {
	t.Helper()
	if _, err := e.board.Append(ch, msgboard.Post{
		From: from, Kind: kind, Text: text, Job: job,
	}); err != nil {
		t.Fatalf("seed post: %v", err)
	}
}

// ------------------------------------------------------------ the gate

func TestBoardGateOffMessageAndExitZero(t *testing.T) {
	// settings.Default() has no stored value for message-board, and the
	// manifest's DefaultEnabled is false — the plugin is off.
	var out bytes.Buffer
	if err := runBoardCfg([]string{"post", "hello"}, settings.Default(), &out); err != nil {
		t.Fatalf("gated post should exit 0, got err: %v", err)
	}
	if !strings.Contains(out.String(), boardOffMessage) {
		t.Fatalf("gated post should print the one-line message, got %q", out.String())
	}
	// brief and hook stay completely silent when the plugin is off.
	out.Reset()
	if err := runBoardCfg([]string{"brief"}, settings.Default(), &out); err != nil {
		t.Fatalf("gated brief should exit 0, got err: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("gated brief should print nothing, got %q", out.String())
	}
	out.Reset()
	if err := runBoardCfg([]string{"hook"}, settings.Default(), &out); err != nil {
		t.Fatalf("gated hook should exit 0, got err: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("gated hook should print nothing, got %q", out.String())
	}
}

// ---------------------------------------------------------------- the hook

func hookInput(t *testing.T, event, tool, path string) string {
	t.Helper()
	in := map[string]any{"hook_event_name": event}
	if tool != "" {
		in["tool_name"] = tool
	}
	if path != "" {
		in["tool_input"] = map[string]any{"file_path": path}
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHookPluginOffSilent(t *testing.T) {
	e, _ := newBoardTestEnv(t, false)
	var out, errb bytes.Buffer
	code := runBoardHook(strings.NewReader(hookInput(t, "PreToolUse", "Edit", "/repo/cmd/x.go")), &out, &errb, e)
	if code != 0 || out.Len() != 0 || errb.Len() != 0 {
		t.Fatalf("hook with plugin off must be silent: code=%d out=%q err=%q", code, out.String(), errb.String())
	}
}

func TestHookNoJobIDSilent(t *testing.T) {
	e, _ := newBoardTestEnv(t, true)
	e.jobID = "" // no JARVIS_JOB_ID
	var out, errb bytes.Buffer
	code := runBoardHook(strings.NewReader(hookInput(t, "PreToolUse", "Edit", "/repo/cmd/x.go")), &out, &errb, e)
	if code != 0 || out.Len() != 0 || errb.Len() != 0 {
		t.Fatalf("hook without a job id must be silent: code=%d out=%q err=%q", code, out.String(), errb.String())
	}
	// And a nil env (hookBoardEnv could not build one) is also silent.
	code = runBoardHook(strings.NewReader(hookInput(t, "Stop", "", "")), &out, &errb, nil)
	if code != 0 || out.Len() != 0 {
		t.Fatalf("hook with nil env must be silent: code=%d out=%q", code, out.String())
	}
	// A malformed stdin document fails open too.
	e.jobID = "job-x"
	code = runBoardHook(strings.NewReader("{not json"), &out, &errb, e)
	if code != 0 || out.Len() != 0 {
		t.Fatalf("hook with bad stdin must be silent: code=%d out=%q", code, out.String())
	}
}

func TestHookUnreadPresentThenCursorAdvances(t *testing.T) {
	e, _ := newBoardTestEnv(t, true)
	seedPost(t, e, "task-job-x", "sonnet", "post", "the deploy is done", "job-y")
	seedPost(t, e, "task-job-x", "brain", "post", "my own note", "job-x") // own posts are skipped
	var out, errb bytes.Buffer
	code := runBoardHook(strings.NewReader(hookInput(t, "PreToolUse", "Bash", "")), &out, &errb, e)
	if code != 0 {
		t.Fatalf("unread hook must not block: code=%d err=%q", code, errb.String())
	}
	var doc struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("hook output is not a PreToolUse envelope: %v (%q)", err, out.String())
	}
	if doc.HookSpecificOutput.HookEventName != "PreToolUse" {
		t.Fatalf("wrong hookEventName: %q", doc.HookSpecificOutput.HookEventName)
	}
	if !strings.Contains(doc.HookSpecificOutput.AdditionalContext, "the deploy is done") {
		t.Fatalf("unread post missing from context: %q", doc.HookSpecificOutput.AdditionalContext)
	}
	if strings.Contains(doc.HookSpecificOutput.AdditionalContext, "my own note") {
		t.Fatalf("own post leaked into context: %q", doc.HookSpecificOutput.AdditionalContext)
	}
	// Second call: the cursor advanced, so nothing is unread — silence.
	out.Reset()
	if code := runBoardHook(strings.NewReader(hookInput(t, "PreToolUse", "Bash", "")), &out, &errb, e); code != 0 || out.Len() != 0 {
		t.Fatalf("second hook call should be silent: code=%d out=%q", code, out.String())
	}
}

func TestHookEditConflictBlocks(t *testing.T) {
	e, _ := newBoardTestEnv(t, true)
	e.repo = "/repo"
	// Another job claims the file first.
	if err := e.board.Claim("task-job-x", "job-other", []string{"cmd/x.go"}); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := runBoardHook(strings.NewReader(hookInput(t, "PreToolUse", "Edit", "/repo/cmd/x.go")), &out, &errb, e)
	if code != 2 {
		t.Fatalf("conflicting edit must block (exit 2), got code=%d out=%q", code, out.String())
	}
	if !strings.Contains(errb.String(), "job-other") || !strings.Contains(errb.String(), "cmd/x.go") {
		t.Fatalf("block reason must name the holder and path, got %q", errb.String())
	}
}

func TestHookEditCleanClaims(t *testing.T) {
	e, _ := newBoardTestEnv(t, true)
	e.repo = "/repo"
	var out, errb bytes.Buffer
	code := runBoardHook(strings.NewReader(hookInput(t, "PreToolUse", "Write", "/repo/cmd/y.go")), &out, &errb, e)
	if code != 0 {
		t.Fatalf("clean edit must not block: code=%d err=%q", code, errb.String())
	}
	var doc struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("hook output is not an envelope: %v", err)
	}
	if !strings.Contains(doc.HookSpecificOutput.AdditionalContext, "CLAIM:") || !strings.Contains(doc.HookSpecificOutput.AdditionalContext, "cmd/y.go") {
		t.Fatalf("clean edit context should carry the claim result, got %q", doc.HookSpecificOutput.AdditionalContext)
	}
	// The path is now claimed for job-x: another job sees a conflict.
	conf, err := e.board.Check("task-job-x", "job-other", []string{"cmd/y.go"})
	if err != nil {
		t.Fatal(err)
	}
	if len(conf) != 1 || conf[0].ByJob != "job-x" {
		t.Fatalf("path should be claimed for job-x, got %+v", conf)
	}
	// notes/ is never claimed (claim_ignore).
	out.Reset()
	if code := runBoardHook(strings.NewReader(hookInput(t, "PreToolUse", "Edit", "/repo/notes/agent/done.md")), &out, &errb, e); code != 0 {
		t.Fatalf("notes edit must not block: code=%d", code)
	}
	conf, err = e.board.Check("task-job-x", "job-other", []string{"notes/agent/done.md"})
	if err != nil {
		t.Fatal(err)
	}
	if len(conf) != 0 {
		t.Fatalf("notes/ must stay unclaimed: %+v", conf)
	}
}

func TestHookStopQuestionBlockedThenAnswered(t *testing.T) {
	e, _ := newBoardTestEnv(t, true)
	seedPost(t, e, "task-job-x", "sonnet", "question", "which branch do you want?", "job-x")

	var out, errb bytes.Buffer
	code := runBoardHook(strings.NewReader(`{"hook_event_name":"Stop"}`), &out, &errb, e)
	if code != 2 {
		t.Fatalf("unanswered question must block the stop, got code=%d", code)
	}
	if !strings.Contains(errb.String(), "which branch do you want?") {
		t.Fatalf("block reason must quote the question, got %q", errb.String())
	}

	// stop_hook_active: the block already fired once — never loop.
	errb.Reset()
	if code := runBoardHook(strings.NewReader(`{"hook_event_name":"Stop","stop_hook_active":true}`), &out, &errb, e); code != 0 {
		t.Fatalf("stop_hook_active must not loop, got code=%d", code)
	}

	// A question aimed at another job never blocks.
	e2, _ := newBoardTestEnv(t, true)
	seedPost(t, e2, "task-job-x", "sonnet", "question", "for someone else?", "job-zzz")
	if code := runBoardHook(strings.NewReader(`{"hook_event_name":"Stop"}`), &out, &errb, e2); code != 0 {
		t.Fatalf("question for another job must not block, got code=%d", code)
	}

	// Answered: a later answer post for this job unblocks the stop.
	seedPost(t, e, "task-job-x", "brain", "answer", "the t18 branch, thanks", "job-x")
	errb.Reset()
	if code := runBoardHook(strings.NewReader(`{"hook_event_name":"Stop"}`), &out, &errb, e); code != 0 {
		t.Fatalf("answered question must not block, got code=%d err=%q", code, errb.String())
	}
}

// ------------------------------------------------------------------ post

func TestBoardPostPublishesQuestionWithToAsJob(t *testing.T) {
	e, fp := newBoardTestEnv(t, true)
	if err := boardPost(e, "task-job-x", "question", "all", "", "who owns the deploy?"); err != nil {
		t.Fatal(err)
	}
	if len(fp.events) != 1 {
		t.Fatalf("want 1 event, got %d", len(fp.events))
	}
	ev := fp.events[0]
	if ev.Kind != queue.BoardKind || ev.Subject != "task-job-x" || ev.State != "question" {
		t.Fatalf("wrong event: %+v", ev)
	}
	if ev.Data["job"] != "all" {
		t.Fatalf("question --to all must carry job=all, got %v", ev.Data["job"])
	}
	if ev.Data["from"] != "brain" {
		t.Fatalf("wrong from: %v", ev.Data["from"])
	}
	if id, _ := ev.Data["id"].(string); !strings.HasPrefix(id, "p") {
		t.Fatalf("wrong id shape: %v", ev.Data["id"])
	}
	if !strings.Contains(e.out.(*bytes.Buffer).String(), "posted") {
		t.Fatalf("post should confirm on stdout")
	}
	// A plain post records the posting job.
	if err := boardPost(e, "task-job-x", "post", "", "", "fyi"); err != nil {
		t.Fatal(err)
	}
	if fp.events[1].Data["job"] != "job-x" {
		t.Fatalf("plain post must record the posting job, got %v", fp.events[1].Data["job"])
	}
	// Empty text and unknown kinds are errors.
	if err := boardPost(e, "task-job-x", "post", "", "", "   "); err == nil {
		t.Fatal("empty text must fail")
	}
	if err := boardPost(e, "task-job-x", "shout", "", "", "loud"); err == nil {
		t.Fatal("unknown kind must fail")
	}
}

// ------------------------------------------- read / unread / who / membership / brief

func TestBoardReadAndUnread(t *testing.T) {
	e, _ := newBoardTestEnv(t, true)
	seedPost(t, e, "task-job-x", "sonnet", "post", "one", "job-y")
	seedPost(t, e, "task-job-x", "planner", "post", "two", "job-z")

	if err := boardRead(e, "task-job-x", "", 50); err != nil {
		t.Fatal(err)
	}
	s := e.out.(*bytes.Buffer).String()
	if !strings.Contains(s, "one") || !strings.Contains(s, "two") || !strings.Contains(s, "cursor:") {
		t.Fatalf("read output wrong: %q", s)
	}

	// unread skips own posts and advances the cursor.
	seedPost(t, e, "task-job-x", "brain", "post", "mine", "job-x")
	e.out.(*bytes.Buffer).Reset()
	if err := boardUnread(e, false); err != nil {
		t.Fatal(err)
	}
	s = e.out.(*bytes.Buffer).String()
	if strings.Contains(s, "mine") {
		t.Fatalf("unread leaked own post: %q", s)
	}
	e.out.(*bytes.Buffer).Reset()
	if err := boardUnread(e, false); err != nil {
		t.Fatal(err)
	}
	if e.out.(*bytes.Buffer).Len() != 0 {
		t.Fatalf("second unread should be empty: %q", boardOut(e))
	}
}

func TestBoardWhoJoinLeaveBrief(t *testing.T) {
	e, _ := newBoardTestEnv(t, true)
	// Brief on an empty board prints nothing.
	if err := boardBrief(e); err != nil {
		t.Fatal(err)
	}
	if e.out.(*bytes.Buffer).Len() != 0 {
		t.Fatalf("brief on empty board must be silent, got %q", boardOut(e))
	}

	if err := e.board.Touch("task-job-x", "job-x"); err != nil {
		t.Fatal(err)
	}
	if err := boardWho(e); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.out.(*bytes.Buffer).String(), "job-x") {
		t.Fatalf("who should list the touched job: %q", boardOut(e))
	}
	e.out.(*bytes.Buffer).Reset()

	// join/leave normalize the channel name and move the membership set.
	// (Append first so the channel is in the activity index Channels() reads.)
	seedPost(t, e, "epic-test", "planner", "post", "epic hello", "job-z")
	if err := boardMembership(e, true, []string{"Epic Test!!"}); err != nil {
		t.Fatal(err)
	}
	chs, err := e.board.Channels()
	if err != nil {
		t.Fatal(err)
	}
	var found *msgboard.ChannelInfo
	for i := range chs {
		if chs[i].Name == "epic-test" {
			found = &chs[i]
		}
	}
	if found == nil || found.Members != 1 {
		t.Fatalf("join did not register epic-test: %+v", chs)
	}
	e.out.(*bytes.Buffer).Reset()
	if err := boardMembership(e, false, []string{"epic-test"}); err != nil {
		t.Fatal(err)
	}
	e.out.(*bytes.Buffer).Reset()

	// Brief now prints the channel, the post and the usage lines.
	seedPost(t, e, "task-job-x", "sonnet", "post", "hello round", "job-y")
	if err := boardBrief(e); err != nil {
		t.Fatal(err)
	}
	s := e.out.(*bytes.Buffer).String()
	for _, want := range []string{"channel task-job-x:", "hello round", "jarvis-mq board post", "jarvis-mq board claim"} {
		if !strings.Contains(s, want) {
			t.Fatalf("brief missing %q: %q", want, s)
		}
	}
}

// ------------------------------------------------------------ claims and paths

func TestBoardClaimReleaseAndConflicts(t *testing.T) {
	e, fp := newBoardTestEnv(t, true)
	e.repo = "/repo"
	if err := boardClaim(e, "refactoring the dispatcher", []string{"/repo/cmd/main.go"}); err != nil {
		t.Fatalf("clean claim failed: %v", boardOut(e))
	}
	if len(fp.events) != 1 || fp.events[0].State != "claim" {
		t.Fatalf("claim should publish a claim event, got %+v", fp.events)
	}
	if !strings.Contains(e.out.(*bytes.Buffer).String(), "claimed cmd/main.go") {
		t.Fatalf("claim output wrong: %q", boardOut(e))
	}
	// Another job conflicts.
	other := &boardEnv{board: e.board, pub: fp, out: &bytes.Buffer{}, jobID: "job-other", identity: "sonnet", repo: "/repo", chans: e.chans, chansSet: true, claimIgnore: e.claimIgnore}
	err := boardClaim(other, "mine", []string{"/repo/cmd/main.go"})
	if err == nil {
		t.Fatal("second claim must conflict")
	}
	if !strings.Contains(other.out.(*bytes.Buffer).String(), "job-x") {
		t.Fatalf("conflict output must name the holder: %q", boardOut(other))
	}
	// Same job may re-claim its own path (self-conflicts allowed).
	if err := boardClaim(e, "again", []string{"/repo/cmd/main.go"}); err != nil {
		t.Fatalf("self re-claim failed: %v", err)
	}
	// Release clears the claims and publishes the release event.
	if err := boardRelease(e); err != nil {
		t.Fatal(err)
	}
	last := fp.events[len(fp.events)-1]
	if last.State != "release" {
		t.Fatalf("release should publish a release event, got %+v", last)
	}
	conf, err := e.board.Check("task-job-x", "job-other", []string{"cmd/main.go"})
	if err != nil {
		t.Fatal(err)
	}
	if len(conf) != 0 {
		t.Fatalf("release left claims behind: %+v", conf)
	}
}

func TestBoardPublisherErrorFailsLoudly(t *testing.T) {
	e, fp := newBoardTestEnv(t, true)
	fp.err = errors.New("broker down")
	if err := boardPost(e, "task-job-x", "post", "", "", "hi"); err == nil {
		t.Fatal("post must fail when the publisher fails")
	}
}

func TestBoardRepoRelAndNormalize(t *testing.T) {
	e, _ := newBoardTestEnv(t, true)
	e.repo = "/repo"
	cases := []struct{ in, want string }{
		{"/repo/cmd/main.go", "cmd/main.go"},
		{"cmd/rel.go", "cmd/rel.go"},
		{"/elsewhere/x.go", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := e.repoRel(c.in); got != c.want {
			t.Errorf("repoRel(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if !e.claimIgnored("notes/agent/done.md") || e.claimIgnored("cmd/main.go") {
		t.Error("claim_ignore prefixes wrong")
	}
	if got := boardNormalizeChannel("My Job!! (part 2)"); got != "my-job-part-2" {
		t.Errorf("normalizeChannel = %q", got)
	}
}

func TestBoardCheckStagedOnRealGitRepo(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	if err := os.MkdirAll(dir+"/cmd", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/cmd/z.go", []byte("package cmd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "cmd/z.go")

	e, _ := newBoardTestEnv(t, true)
	e.repo = dir
	e.out.(*bytes.Buffer).Reset()
	if err := boardCheckStaged(e); err != nil {
		t.Fatalf("clean staged check failed: %v (%q)", err, boardOut(e))
	}
	// Another job claims the staged file: the check now fails.
	if err := e.board.Claim("task-job-x", "job-other", []string{"cmd/z.go"}); err != nil {
		t.Fatal(err)
	}
	if err := boardCheckStaged(e); err == nil {
		t.Fatal("staged conflict must fail the check")
	}
}

// boardOut renders the test env's captured stdout.
func boardOut(e *boardEnv) string {
	return e.out.(*bytes.Buffer).String()
}
