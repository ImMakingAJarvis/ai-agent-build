package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghreview"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewstate"
)

// fakeSource is a fake consumer (Job 6a): it delivers the queued messages one
// at a time, recording the delivery and the ack/nack of each. It models
// prefetch 1 — the next message is not delivered until the handler's Delivery
// is settled (acked or nacked); an unsettled first message stops the stream.
type fakeSource struct {
	msgs   []queue.Message
	events []string
}

func (f *fakeSource) Consume(handler func(Delivery)) error {
	for i, m := range f.msgs {
		body, err := json.Marshal(m)
		if err != nil {
			return err
		}
		f.events = append(f.events, fmt.Sprintf("deliver-%d", i))
		settled := false
		d := Delivery{
			Body: body,
			Ack:  func() { f.events = append(f.events, fmt.Sprintf("ack-%d", i)); settled = true },
			Nack: func() { f.events = append(f.events, fmt.Sprintf("nack-%d", i)); settled = true },
		}
		handler(d)
		if !settled {
			// prefetch 1: the broker would not deliver the next message while
			// this one is still pending, so the stream stops here.
			return nil
		}
	}
	return nil
}

// saveRec writes a reviewstate record for pr into dir (held when set).
func saveRec(t *testing.T, dir string, pr int, held bool) {
	t.Helper()
	rec := reviewstate.Record{PR: pr, Branch: "feature-x", PlaneItem: "REV-4"}
	if held {
		rec.Held = true
	}
	if err := reviewstate.Save(dir, rec); err != nil {
		t.Fatalf("save record: %v", err)
	}
}

// newWorker returns a worker whose runners are no-ops that succeed, so the
// consume tests exercise the ack/nack routing without a broker, git, or go.
func newWorker(t *testing.T, dir string) *Worker {
	t.Helper()
	w := &Worker{Queue: queue.ReviewSonnetQueue, Model: "sonnet", ModelID: "sonnet", Dir: dir}
	w.Load = reviewstate.Load
	w.Worktree = func(pr int, branch string) (string, error) { return "/wt", nil }
	w.Gate = func(dir string) GateResult { return GateResult{Pass: true} }
	w.Claude = func(args, env []string) (string, error) { return "reviewed", nil }
	return w
}

func msg(pr int) queue.Message {
	return queue.Message{
		ID:      fmt.Sprintf("mq-%d", pr),
		Payload: map[string]string{"pr": strconv.Itoa(pr), "branch": "feature-x", "reviewer": "sonnet"},
	}
}

// --- 6a. Consume -----------------------------------------------------------

// TestConsumeAcksOneAtATime delivers two messages and asserts both are acked,
// in order, with the first acked before the second is even taken (prefetch 1).
func TestConsumeAcksOneAtATime(t *testing.T) {
	dir := t.TempDir()
	saveRec(t, dir, 268, false)
	saveRec(t, dir, 269, false)
	w := newWorker(t, dir)
	f := &fakeSource{msgs: []queue.Message{msg(268), msg(269)}}
	if err := w.Run(context.Background(), f); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{"deliver-0", "ack-0", "deliver-1", "ack-1"}
	if !reflect.DeepEqual(f.events, want) {
		t.Errorf("events = %v, want %v (second must not be taken until the first is acked)", f.events, want)
	}
}

// TestFakeSourcePrefetchOne asserts the fake itself enforces prefetch 1: a
// handler that never settles a delivery is not offered a second message.
func TestFakeSourcePrefetchOne(t *testing.T) {
	f := &fakeSource{msgs: []queue.Message{msg(268), msg(269)}}
	if err := f.Consume(func(Delivery) {}); err != nil {
		t.Fatalf("Consume: %v", err)
	}
	want := []string{"deliver-0"}
	if !reflect.DeepEqual(f.events, want) {
		t.Errorf("events = %v, want %v (an un-settled first message must stop the stream)", f.events, want)
	}
}

// TestNackOnError asserts a returned error nacks the message without requeue.
func TestNackOnError(t *testing.T) {
	dir := t.TempDir()
	saveRec(t, dir, 268, false)
	w := newWorker(t, dir)
	w.Worktree = func(pr int, branch string) (string, error) { return "", fmt.Errorf("worktree failed") }
	f := &fakeSource{msgs: []queue.Message{msg(268)}}
	if err := w.Run(context.Background(), f); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{"deliver-0", "nack-0"}
	if !reflect.DeepEqual(f.events, want) {
		t.Errorf("events = %v, want %v (a returned error nacks without requeue)", f.events, want)
	}
}

// TestNackOnPanic asserts a panic in the handler nacks the message without
// requeue (the worker does not crash the consumer loop).
func TestNackOnPanic(t *testing.T) {
	dir := t.TempDir()
	saveRec(t, dir, 268, false)
	w := newWorker(t, dir)
	w.Gate = func(dir string) GateResult { panic("gate exploded") }
	f := &fakeSource{msgs: []queue.Message{msg(268)}}
	if err := w.Run(context.Background(), f); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{"deliver-0", "nack-0"}
	if !reflect.DeepEqual(f.events, want) {
		t.Errorf("events = %v, want %v (a panic nacks without requeue)", f.events, want)
	}
}

// TestPoisonMessage asserts a body without a PR number is acked and logged,
// not retried — so a poison message cannot loop.
func TestPoisonMessage(t *testing.T) {
	dir := t.TempDir()
	w := newWorker(t, dir)
	// No "pr" key at all.
	f := &fakeSource{msgs: []queue.Message{{ID: "mq-p1", Payload: map[string]string{"branch": "feature-x", "reviewer": "sonnet"}}}}
	if err := w.Run(context.Background(), f); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{"deliver-0", "ack-0"}
	if !reflect.DeepEqual(f.events, want) {
		t.Errorf("events = %v, want %v (a body without a PR number is acked, not retried)", f.events, want)
	}

	// A non-numeric PR number is just as poison.
	f2 := &fakeSource{msgs: []queue.Message{{ID: "mq-p2", Payload: map[string]string{"pr": "abc", "branch": "feature-x", "reviewer": "sonnet"}}}}
	if err := w.Run(context.Background(), f2); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !reflect.DeepEqual(f2.events, want) {
		t.Errorf("events = %v, want %v (a non-numeric PR number is acked, not retried)", f2.events, want)
	}
}

// --- 6b. Worktree and the gate --------------------------------------------

// TestWorktreeFakeGit puts a stub `git` on PATH and asserts it was called with
// `worktree add` (and that the worktree path lands under BaseDir).
func TestWorktreeFakeGit(t *testing.T) {
	bin := t.TempDir()
	gitArgs := filepath.Join(bin, "git-args.txt")
	stub := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" > %s\nexit 0\n", gitArgs)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(stub), 0o755); err != nil {
		t.Fatalf("write git stub: %v", err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	repo := t.TempDir()
	base := t.TempDir()
	w := &Worker{RepoDir: repo, BaseDir: base}
	path, err := w.makeWorktree(268, "feature-x")
	if err != nil {
		t.Fatalf("makeWorktree: %v", err)
	}
	data, _ := os.ReadFile(gitArgs)
	s := string(data)
	if !strings.Contains(s, "worktree add") {
		t.Errorf("git not called with 'worktree add': %q", s)
	}
	if !strings.Contains(s, "feature-x") {
		t.Errorf("git worktree add missing the branch: %q", s)
	}
	if !strings.HasPrefix(path, base) {
		t.Errorf("worktree path %q is not under BaseDir %q", path, base)
	}
}

// TestGateCommands puts a stub `go` on PATH and asserts the gate runs
// `go test ./...` then `go vet ./...`, reporting the failing step.
func TestGateCommands(t *testing.T) {
	bin := t.TempDir()
	goArgs := filepath.Join(bin, "go-args.txt")
	// `go test` passes, `go vet` fails, so both run and the gate says "vet".
	stub := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %s\nif [ \"$1\" = vet ]; then exit 1; fi\nexit 0\n", goArgs)
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(stub), 0o755); err != nil {
		t.Fatalf("write go stub: %v", err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	w := &Worker{}
	res := w.defaultGate(t.TempDir()) // an existing dir, so the stub actually runs
	if res.Pass {
		t.Error("expected the gate to fail (stub go vet exits 1)")
	}
	if res.Step != "vet" {
		t.Errorf("failing step = %q, want vet", res.Step)
	}
	data, _ := os.ReadFile(goArgs)
	s := string(data)
	if !strings.Contains(s, "test ./...") {
		t.Errorf("go not called with 'test ./...': %q", s)
	}
	if !strings.Contains(s, "vet ./...") {
		t.Errorf("go not called with 'vet ./...': %q", s)
	}
}

// TestGateRunsInWorktree asserts the gate runs in the worktree, not the live
// checkout.
func TestGateRunsInWorktree(t *testing.T) {
	dir := t.TempDir()
	base := t.TempDir()
	repo := t.TempDir()
	saveRec(t, dir, 268, false)
	w := &Worker{Queue: queue.ReviewSonnetQueue, Model: "sonnet", ModelID: "sonnet", Dir: dir, BaseDir: base, RepoDir: repo}
	w.Load = reviewstate.Load
	w.Worktree = func(pr int, branch string) (string, error) { return filepath.Join(base, fmt.Sprintf("pr-%d", pr)), nil }
	var gateDir string
	w.Gate = func(d string) GateResult { gateDir = d; return GateResult{Pass: true} }
	w.Claude = func(args, env []string) (string, error) { return "ok", nil }

	body, _ := json.Marshal(msg(268))
	if _, err := w.handle(body); err != nil {
		t.Fatalf("handle: %v", err)
	}
	want := filepath.Join(base, "pr-268")
	if gateDir != want {
		t.Errorf("gate ran in %q, want %q (the worktree)", gateDir, want)
	}
	if gateDir == repo {
		t.Error("gate ran in the live checkout, not the worktree")
	}
}

// TestGateFailedIsAcked asserts a non-zero gate is a failed review, not a
// crash: the message is acked.
func TestGateFailedIsAcked(t *testing.T) {
	dir := t.TempDir()
	saveRec(t, dir, 268, false)
	w := newWorker(t, dir)
	w.Gate = func(dir string) GateResult { return GateResult{Pass: false, Step: "test", Out: "boom"} }
	f := &fakeSource{msgs: []queue.Message{msg(268)}}
	if err := w.Run(context.Background(), f); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{"deliver-0", "ack-0"}
	if !reflect.DeepEqual(f.events, want) {
		t.Errorf("events = %v, want %v (a failed gate is a failed review, acked)", f.events, want)
	}
}

// TestGateTrim asserts the gate's combined output is trimmed to 4000 bytes and
// the result says the gate failed (tested with a 5000-byte fake output).
func TestGateTrim(t *testing.T) {
	dir := t.TempDir()
	saveRec(t, dir, 268, false)
	w := newWorker(t, dir)
	w.Gate = func(dir string) GateResult {
		return GateResult{Pass: false, Step: "test", Out: strings.Repeat("x", 5000)}
	}
	body, _ := json.Marshal(msg(268))
	res, err := w.handle(body)
	if err != nil {
		t.Fatalf("a failed gate must ack (nil error), got %v", err)
	}
	if !res.GateFailed {
		t.Error("result.GateFailed not set")
	}
	if res.GateStep != "test" {
		t.Errorf("result.GateStep = %q, want test", res.GateStep)
	}
	if len(res.GateOutput) != gateOutputLimit {
		t.Errorf("gate output not trimmed to %d bytes: got %d", gateOutputLimit, len(res.GateOutput))
	}
}

// --- 6c. Claude, and no GPU ------------------------------------------------

// TestNoGPU asserts the cloud command's environment does not carry
// CUDA_VISIBLE_DEVICES (empty or unset) and the args contain no GPU index, and
// that the command shape matches defaultCommand's sonnet/opus path.
func TestNoGPU(t *testing.T) {
	t.Setenv("CUDA_VISIBLE_DEVICES", "0")
	w := &Worker{Model: "sonnet", ModelID: agentjob.ModelFor("sonnet")}
	args, env := w.claudeArgs(268, "feature-x", "REV-4")
	for _, e := range env {
		if strings.HasPrefix(e, "CUDA_VISIBLE_DEVICES=") {
			if v := strings.TrimPrefix(e, "CUDA_VISIBLE_DEVICES="); v != "" {
				t.Errorf("CUDA_VISIBLE_DEVICES not cleared: %q", e)
			}
		}
	}
	for _, a := range args {
		if isGPUIndexArg(a) {
			t.Errorf("args contain a GPU index: %q", a)
		}
	}
	wantPrefix := []string{"--model", w.ModelID, "--dangerously-skip-permissions", "-p"}
	if len(args) < len(wantPrefix) {
		t.Fatalf("args too short: %v", args)
	}
	for i, x := range wantPrefix {
		if args[i] != x {
			t.Errorf("args[%d] = %q, want %q", i, args[i], x)
		}
	}
}

// isGPUIndexArg reports whether a command arg looks like a GPU index: a known
// gpu flag, or a bare small non-negative integer.
func isGPUIndexArg(a string) bool {
	switch strings.ToLower(a) {
	case "--gpu", "-g", "--gpus", "--device", "--gpu-index":
		return true
	}
	if n, err := strconv.Atoi(a); err == nil && n >= 0 && n < 32 {
		return true
	}
	return false
}

// TestPrompt asserts the prompt is assembled from the PR number, the branch,
// and the Plane item id; it says to commit on the branch and not open a new
// pull request, and it does not say to merge.
func TestPrompt(t *testing.T) {
	w := &Worker{ModelID: "sonnet"}
	p := w.prompt(268, "feature-x", "REV-4")
	for _, want := range []string{"268", "feature-x", "REV-4"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt missing %q: %q", want, p)
		}
	}
	lower := strings.ToLower(p)
	if !strings.Contains(lower, "commit") {
		t.Errorf("prompt does not say to commit: %q", p)
	}
	if !strings.Contains(lower, "do not open a new pull request") {
		t.Errorf("prompt does not say not to open a new pull request: %q", p)
	}
	if strings.Contains(lower, "merge") {
		t.Errorf("prompt must not mention merge: %q", p)
	}
}

// TestLocalSetup checks the local queue's served model name and the refused
// shorthand alias, while cloud queues still require a known reviewer.
func TestLocalSetup(t *testing.T) {
	for _, w := range []*Worker{
		{Queue: "review.sonnet", Model: "local"},
		{Queue: queue.ReviewLocalQueue, Model: "local"},
	} {
		if err := w.Setup(); err == nil || !strings.Contains(err.Error(), "local") {
			t.Errorf("Setup(%+v) error = %v, want an error naming local", w, err)
		}
	}

	w := &Worker{Queue: queue.ReviewLocalQueue, Model: "local-reviewer"}
	if err := w.Setup(); err != nil {
		t.Fatalf("local queue Setup: %v", err)
	}
	if w.ModelID != "local-reviewer" {
		t.Errorf("ModelID = %q, want the served model name", w.ModelID)
	}

	w = &Worker{Queue: "review.sonnet", Model: "local-reviewer"}
	if err := w.Setup(); err == nil || !strings.Contains(err.Error(), "unknown reviewer") {
		t.Errorf("cloud queue with a local registry id: error = %v, want unknown reviewer", err)
	}
}

// TestHeldFable asserts a held Fable record is acked without calling claude
// (no worktree, no gate, no reviewer).
func TestHeldFable(t *testing.T) {
	dir := t.TempDir()
	saveRec(t, dir, 268, true)
	w := &Worker{Queue: queue.ReviewFableQueue, Model: "fable", ModelID: "claude-fable-5-1", Dir: dir}
	w.Load = reviewstate.Load
	var worktreeCalled, gateCalled, claudeCalled bool
	w.Worktree = func(pr int, branch string) (string, error) { worktreeCalled = true; return "", nil }
	w.Gate = func(d string) GateResult { gateCalled = true; return GateResult{} }
	w.Claude = func(args, env []string) (string, error) { claudeCalled = true; return "", nil }

	body, _ := json.Marshal(queue.Message{ID: "mq-1", Payload: map[string]string{"pr": "268", "branch": "feature-x", "reviewer": "fable"}})
	res, err := w.handle(body)
	if err != nil {
		t.Fatalf("a held review must ack (nil error), got %v", err)
	}
	if !res.Held {
		t.Error("result.Held not set")
	}
	if worktreeCalled || gateCalled || claudeCalled {
		t.Errorf("held review must not run the worktree/gate/claude (worktree=%v gate=%v claude=%v)",
			worktreeCalled, gateCalled, claudeCalled)
	}
}

// TestReviewModelFable asserts Fable resolves to claude-fable-5-1 unless
// AGENT_FABLE_MODEL overrides it, and that sonnet/opus reuse ModelFor.
func TestReviewModelFable(t *testing.T) {
	if got, err := reviewModel("fable"); err != nil || got != "claude-fable-5-1" {
		t.Errorf("reviewModel(fable) = %q, %v; want claude-fable-5-1", got, err)
	}
	t.Setenv("AGENT_FABLE_MODEL", "some-fable")
	if got, err := reviewModel("fable"); err != nil || got != "some-fable" {
		t.Errorf("reviewModel(fable) with AGENT_FABLE_MODEL = %q, %v; want some-fable", got, err)
	}
	if got, err := reviewModel("sonnet"); err != nil || got != agentjob.ModelFor("sonnet") {
		t.Errorf("reviewModel(sonnet) = %q, %v; want ModelFor(sonnet)", got, err)
	}
	if _, err := reviewModel("nope"); err == nil {
		t.Error("reviewModel(noop) should error on an unknown id")
	}
}

// --- bot mode (rvb-4) -------------------------------------------------------

// verdictBlock renders the fenced review-verdict block the reviewer writes.
func verdictBlock(verdict, summary string) string {
	return "Here is my review.\n\n```review-verdict\n" +
		`{"verdict": "` + verdict + `", "summary": "` + summary + `"}` +
		"\n```\n"
}

// fakeGit is a fake git: it answers rev-parse and status from its fields and
// records every call, so a test can see that the push URL was disabled and
// that a dirty worktree was reset to the recorded head.
type fakeGit struct {
	calls [][]string
	head  string
	moved bool // HEAD has moved off head and the worktree is dirty
}

func (f *fakeGit) run(dir string, args ...string) (string, error) {
	f.calls = append(f.calls, args)
	switch args[0] {
	case "rev-parse":
		if f.moved {
			return strings.Repeat("f", 40) + "\n", nil
		}
		return f.head + "\n", nil
	case "status":
		if f.moved {
			return " M internal/x/y.go\n", nil
		}
		return "", nil
	}
	return "", nil
}

// called reports whether the recorded calls contain the given args.
func (f *fakeGit) called(args ...string) bool {
	for _, c := range f.calls {
		if reflect.DeepEqual(c, args) {
			return true
		}
	}
	return false
}

// postedReview is one review the fake GitHub was asked to post.
type postedReview struct {
	Event string
	Body  string
	Head  string
}

// githubFake is an httptest server standing in for api.github.com. The
// worker's Post seam goes through a real ghreview.Client, so the test checks
// the real request, not a hand-rolled one.
type githubFake struct {
	srv   *httptest.Server
	posts []postedReview
}

func newGitHubFake(t *testing.T) *githubFake {
	t.Helper()
	g := &githubFake{}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("github fake: unexpected %s", r.Method)
		}
		var body struct {
			CommitID string `json:"commit_id"`
			Event    string `json:"event"`
			Body     string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("github fake: decode: %v", err)
		}
		g.posts = append(g.posts, postedReview{Event: body.Event, Body: body.Body, Head: body.CommitID})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":4242}`))
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *githubFake) post(pr int, headSHA, event, body string, comments []ghreview.Comment) (int64, error) {
	c := ghreview.Client{Token: "ghs_test", APIBase: g.srv.URL, Repo: "ImMakingAJarvis/ai-agent-build"}
	return c.PostReview(context.Background(), pr, headSHA, event, body, comments)
}

// botRecord writes the review record a bot review starts from.
func botRecord(t *testing.T, dir string) reviewstate.Record {
	t.Helper()
	rec := reviewstate.Record{PR: 268, Branch: "feature-x", Head: "abc123def456", PlaneItem: "REV-4"}
	if err := reviewstate.Save(dir, rec); err != nil {
		t.Fatalf("save record: %v", err)
	}
	return rec
}

// newBotWorker wires a worker for one bot-mode review: a real record in dir,
// a fake worktree, a fake gate, a fake claude answering out, the fake git and
// the fake GitHub. moved makes the reviewer's run look like it committed.
func newBotWorker(t *testing.T, dir, out string, moved bool) (*Worker, *fakeGit, *githubFake) {
	t.Helper()
	botRecord(t, dir)
	gh := newGitHubFake(t)
	git := &fakeGit{head: "abc123def456", moved: moved}
	w := &Worker{Queue: queue.ReviewSonnetQueue, Model: "sonnet", ModelID: "sonnet", Dir: dir}
	w.Load = reviewstate.Load
	w.Save = reviewstate.Save
	w.Worktree = func(pr int, branch string) (string, error) { return "/wt", nil }
	w.Gate = func(dir string) GateResult { return GateResult{Pass: true, Out: "ok"} }
	w.Claude = func(args, env []string) (string, error) { return out, nil }
	w.Git = git.run
	w.Post = gh.post
	return w, git, gh
}

// botMessage is a review-queue message asking for the bot path.
func botMessage(pr int) []byte {
	body, err := json.Marshal(queue.Message{
		ID:      fmt.Sprintf("mq-%d", pr),
		Payload: map[string]string{"pr": strconv.Itoa(pr), "branch": "feature-x", "reviewer": "sonnet", "mode": botMode},
	})
	if err != nil {
		panic(err)
	}
	return body
}

// TestBotModePostsVerdict is the card's first check: a good verdict means one
// POST with REQUEST_CHANGES and a record that counts the round.
func TestBotModePostsVerdict(t *testing.T) {
	dir := t.TempDir()
	w, git, gh := newBotWorker(t, dir, verdictBlock("changes_requested", "The new path is untested."), false)
	var planeItems []string
	var planeTexts []string
	w.PostPlane = func(item, summary string) error {
		planeItems = append(planeItems, item)
		planeTexts = append(planeTexts, summary)
		return nil
	}

	r, err := w.handle(botMessage(268))
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	if !r.Posted || r.ReviewID != 4242 || r.Verdict != "changes_requested" {
		t.Fatalf("result = %+v, want a posted changes_requested review 4242", r)
	}
	if len(gh.posts) != 1 {
		t.Fatalf("posted %d reviews, want 1", len(gh.posts))
	}
	if gh.posts[0].Event != "REQUEST_CHANGES" {
		t.Errorf("event = %q, want REQUEST_CHANGES", gh.posts[0].Event)
	}
	if gh.posts[0].Head != "abc123def456" {
		t.Errorf("head = %q, want the record's head", gh.posts[0].Head)
	}
	if !strings.Contains(gh.posts[0].Body, "The new path is untested.") {
		t.Errorf("body does not carry the summary: %q", gh.posts[0].Body)
	}
	if !strings.Contains(gh.posts[0].Body, "— review bot (sonnet), round 1") {
		t.Errorf("body has no footer: %q", gh.posts[0].Body)
	}
	// Read-only is enforced before the reviewer runs.
	if !git.called("remote", "set-url", "--push", "origin", disabledPushURL) {
		t.Errorf("the push URL was not disabled; calls = %v", git.calls)
	}
	rec, err := reviewstate.Load(dir, 268)
	if err != nil {
		t.Fatalf("load record: %v", err)
	}
	if rec.Rounds != 1 || rec.LastVerdict != "changes_requested" || rec.LastReviewedSHA != "abc123def456" {
		t.Errorf("record = %+v, want Rounds 1, changes_requested at abc123def456", rec)
	}
	if rec.LastReviewID != 4242 || rec.ReviewerModel != "sonnet" || rec.Mode != botMode {
		t.Errorf("record = %+v, want review 4242 by sonnet in bot mode", rec)
	}
	// The board keeps the history.
	if len(planeItems) != 1 || planeItems[0] != "REV-4" {
		t.Errorf("plane items = %v, want [REV-4]", planeItems)
	}
	if len(planeTexts) != 1 || !strings.Contains(planeTexts[0], "untested") {
		t.Errorf("plane texts = %v, want the summary", planeTexts)
	}
}

// TestBotModeDiscardsReviewerChanges is the card's second check: a reviewer
// that moved HEAD or left files behind is reset, and the review says so.
func TestBotModeDiscardsReviewerChanges(t *testing.T) {
	dir := t.TempDir()
	w, git, gh := newBotWorker(t, dir, verdictBlock("approve", "Everything checks out."), true)
	w.PostPlane = func(item, summary string) error { return nil }

	if _, err := w.handle(botMessage(268)); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if !git.called("reset", "--hard", "abc123def456") {
		t.Fatalf("the worktree was not reset to the head; calls = %v", git.calls)
	}
	if len(gh.posts) != 1 {
		t.Fatalf("posted %d reviews, want 1", len(gh.posts))
	}
	if !strings.HasPrefix(gh.posts[0].Body, "(The reviewer tried to change files; those changes were discarded.) ") {
		t.Errorf("body does not start with the discarded note: %q", gh.posts[0].Body)
	}
}

// TestBotModeNoVerdictBlock is the card's third check: no verdict block means
// one COMMENT review and a failed result.
func TestBotModeNoVerdictBlock(t *testing.T) {
	dir := t.TempDir()
	w, _, gh := newBotWorker(t, dir, "I looked at the diff and felt unsure.", false)
	w.PostPlane = func(item, summary string) error { return nil }

	r, err := w.handle(botMessage(268))
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	if !r.Failed {
		t.Errorf("result = %+v, want Failed", r)
	}
	if len(gh.posts) != 1 {
		t.Fatalf("posted %d reviews, want 1", len(gh.posts))
	}
	if gh.posts[0].Event != "COMMENT" {
		t.Errorf("event = %q, want COMMENT", gh.posts[0].Event)
	}
	if !strings.Contains(gh.posts[0].Body, "The review bot could not produce a verdict:") {
		t.Errorf("body does not say the verdict is missing: %q", gh.posts[0].Body)
	}
}

// TestBotModeGateFailure posts the failed gate as a changes_requested verdict
// with the gate output as evidence, without running the reviewer at all.
func TestBotModeGateFailure(t *testing.T) {
	dir := t.TempDir()
	botRecord(t, dir)
	gh := newGitHubFake(t)
	git := &fakeGit{head: "abc123def456"}
	w := &Worker{Queue: queue.ReviewSonnetQueue, Model: "sonnet", ModelID: "sonnet", Dir: dir}
	w.Load = reviewstate.Load
	w.Save = reviewstate.Save
	w.Worktree = func(pr int, branch string) (string, error) { return "/wt", nil }
	w.Gate = func(dir string) GateResult {
		return GateResult{Pass: false, Step: "test", Out: "--- FAIL: TestThing\n"}
	}
	w.Claude = func(args, env []string) (string, error) {
		t.Error("the reviewer must not run when the gate failed")
		return "", nil
	}
	w.Git = git.run
	w.Post = gh.post
	w.PostPlane = func(item, summary string) error { return nil }

	r, err := w.handle(botMessage(268))
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	if !r.GateFailed || r.GateStep != "test" {
		t.Fatalf("result = %+v, want a failed test gate", r)
	}
	if len(gh.posts) != 1 || gh.posts[0].Event != "REQUEST_CHANGES" {
		t.Fatalf("posts = %+v, want one REQUEST_CHANGES", gh.posts)
	}
	if !strings.Contains(gh.posts[0].Body, "The gate failed at step test") {
		t.Errorf("body does not name the step: %q", gh.posts[0].Body)
	}
	if !strings.Contains(gh.posts[0].Body, "```") || !strings.Contains(gh.posts[0].Body, "FAIL: TestThing") {
		t.Errorf("body has no fenced gate output: %q", gh.posts[0].Body)
	}
	rec, _ := reviewstate.Load(dir, 268)
	if rec.Rounds != 1 || rec.LastVerdict != "changes_requested" {
		t.Errorf("record = %+v, want Rounds 1 changes_requested", rec)
	}
}

// TestBotModeNoPlaneItem posts without a Plane comment when the record has no
// item, and does not fail.
func TestBotModeNoPlaneItem(t *testing.T) {
	dir := t.TempDir()
	rec := reviewstate.Record{PR: 268, Branch: "feature-x", Head: "abc123def456"}
	if err := reviewstate.Save(dir, rec); err != nil {
		t.Fatalf("save record: %v", err)
	}
	gh := newGitHubFake(t)
	w := &Worker{Queue: queue.ReviewSonnetQueue, Model: "sonnet", ModelID: "sonnet", Dir: dir}
	w.Load = reviewstate.Load
	w.Save = reviewstate.Save
	w.Worktree = func(pr int, branch string) (string, error) { return "/wt", nil }
	w.Gate = func(dir string) GateResult { return GateResult{Pass: true} }
	w.Claude = func(args, env []string) (string, error) {
		return verdictBlock("approve", "Nothing to fix."), nil
	}
	w.Git = (&fakeGit{head: "abc123def456"}).run
	w.Post = gh.post
	w.PostPlane = func(item, summary string) error {
		t.Errorf("PostPlane called with item %q, want no Plane item", item)
		return nil
	}
	if _, err := w.handle(botMessage(268)); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(gh.posts) != 1 || gh.posts[0].Event != "APPROVE" {
		t.Fatalf("posts = %+v, want one APPROVE", gh.posts)
	}
}

// TestOldPathKeptWithoutMode is the card's fourth check: a message without a
// mode keeps the old prompt and posts nothing to GitHub.
func TestOldPathKeptWithoutMode(t *testing.T) {
	dir := t.TempDir()
	saveRec(t, dir, 268, false)
	var prompt string
	w := &Worker{Queue: queue.ReviewSonnetQueue, Model: "sonnet", ModelID: "sonnet", Dir: dir}
	w.Load = reviewstate.Load
	w.Save = reviewstate.Save
	w.Worktree = func(pr int, branch string) (string, error) { return "/wt", nil }
	w.Gate = func(dir string) GateResult { return GateResult{Pass: true} }
	w.Claude = func(args, env []string) (string, error) {
		for i, a := range args {
			if a == "-p" && i+1 < len(args) {
				prompt = args[i+1]
			}
		}
		return "reviewed", nil
	}
	w.Git = func(dir string, args ...string) (string, error) {
		t.Errorf("git %v ran on the old path; the old path never touches git", args)
		return "", nil
	}
	gh := newGitHubFake(t)
	w.Post = gh.post
	w.PostPlane = func(item, summary string) error { return nil }

	r, err := w.handle(mustMsg(t, 268))
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	if r.Mode != "" {
		t.Errorf("mode = %q, want the old path", r.Mode)
	}
	if !strings.Contains(prompt, "Plane item") {
		t.Errorf("the old prompt changed: %q", prompt)
	}
	if strings.Contains(prompt, "review-verdict") {
		t.Errorf("the old prompt asks for a verdict block: %q", prompt)
	}
	if len(gh.posts) != 0 {
		t.Errorf("posted %d reviews on the old path, want 0", len(gh.posts))
	}
}

// mustMsg marshals a plain (no mode) review message.
func mustMsg(t *testing.T, pr int) []byte {
	t.Helper()
	b, err := json.Marshal(msg(pr))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

// TestLocalWaitsForWindow proves the local review waits for the window and
// then uses the read-only bot path to post the local reviewer's verdict.
func TestLocalWaitsForWindow(t *testing.T) {
	rec := reviewstate.Record{PR: 12, Branch: "feat/x", Head: "abc123", PlaneItem: "REV-12"}
	git := &fakeGit{head: rec.Head}
	var posts []postedReview
	w := &Worker{Queue: queue.ReviewLocalQueue, Model: "local-reviewer", ModelID: "local-reviewer"}
	w.Load = func(string, int) (reviewstate.Record, error) { return rec, nil }
	w.Save = func(string, reviewstate.Record) error { return nil }
	w.Worktree = func(int, string) (string, error) { return "/wt", nil }
	w.Gate = func(string) GateResult { return GateResult{Pass: true} }
	w.Git = git.run
	w.Post = func(_ int, headSHA, event, body string, _ []ghreview.Comment) (int64, error) {
		posts = append(posts, postedReview{Event: event, Body: body, Head: headSHA})
		return 4242, nil
	}
	w.PostPlane = func(string, string) error { return nil }
	w.Local = func(context.Context, string, int, string) (string, error) {
		return verdictBlock("approve", "Local review."), nil
	}
	windowCalls := 0
	w.Window = func(context.Context) bool {
		windowCalls++
		return windowCalls > 2
	}
	w.Wait = time.Millisecond

	body, err := json.Marshal(queue.Message{ID: "mq-12", Payload: map[string]string{"pr": "12"}})
	if err != nil {
		t.Fatalf("marshal message: %v", err)
	}
	res, err := w.handleCtx(context.Background(), body)
	if err != nil {
		t.Fatalf("handleCtx: %v", err)
	}
	if !res.Reviewed || !res.Posted {
		t.Errorf("result = %+v, want reviewed and posted", res)
	}
	if windowCalls != 3 {
		t.Errorf("window calls = %d, want false twice then true", windowCalls)
	}
	if len(posts) != 1 || !strings.Contains(posts[0].Body, "Local review.") {
		t.Errorf("posted reviews = %+v, want the local verdict", posts)
	}
	wantFirst := []string{"remote", "set-url", "--push", "origin", disabledPushURL}
	if len(git.calls) == 0 || !reflect.DeepEqual(git.calls[0], wantFirst) {
		t.Errorf("first git command = %v, want %v", git.calls, wantFirst)
	}
}

// TestLocalParksWhenStopped leaves a closed-window delivery unsettled.
func TestLocalParksWhenStopped(t *testing.T) {
	rec := reviewstate.Record{PR: 12, Branch: "feat/x", Head: "abc123"}
	w := &Worker{Queue: queue.ReviewLocalQueue, Model: "local-reviewer", ModelID: "local-reviewer"}
	w.Load = func(string, int) (reviewstate.Record, error) { return rec, nil }
	w.Worktree = func(int, string) (string, error) {
		t.Error("worktree must not be created while the window is closed")
		return "", nil
	}
	w.Window = func(context.Context) bool { return false }
	w.Wait = time.Millisecond
	body, err := json.Marshal(queue.Message{ID: "mq-12", Payload: map[string]string{"pr": "12"}})
	if err != nil {
		t.Fatalf("marshal message: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(5*time.Millisecond, cancel)
	res, err := w.handleCtx(ctx, body)
	if err != nil {
		t.Fatalf("handleCtx: %v", err)
	}
	if !res.Parked {
		t.Errorf("result = %+v, want Parked", res)
	}

	var acked, nacked bool
	d := Delivery{
		Body: body,
		Ack:  func() { acked = true },
		Nack: func() { nacked = true },
	}
	w.deliveryHandlerCtx(ctx, d)
	if acked || nacked {
		t.Errorf("parked delivery was settled: ack=%v nack=%v", acked, nacked)
	}
}

// TestLocalReviewPostsVerdict checks that an empty mode still takes the local
// bot path and persists the posted review on the record.
func TestLocalReviewPostsVerdict(t *testing.T) {
	dir := t.TempDir()
	rec := reviewstate.Record{PR: 12, Branch: "feat/x", Head: "abc123"}
	if err := reviewstate.Save(dir, rec); err != nil {
		t.Fatalf("save record: %v", err)
	}
	git := &fakeGit{head: rec.Head}
	posts := 0
	w := &Worker{Queue: queue.ReviewLocalQueue, Model: "local-reviewer", ModelID: "local-reviewer", Dir: dir}
	w.Load = reviewstate.Load
	w.Save = reviewstate.Save
	w.Worktree = func(int, string) (string, error) { return "/wt", nil }
	w.Gate = func(string) GateResult { return GateResult{Pass: true} }
	w.Git = git.run
	w.Post = func(int, string, string, string, []ghreview.Comment) (int64, error) {
		posts++
		return 4242, nil
	}
	w.PostPlane = func(string, string) error { return nil }
	w.Local = func(context.Context, string, int, string) (string, error) {
		return verdictBlock("changes_requested", "Local changes requested."), nil
	}
	w.Window = func(context.Context) bool { return true }

	res, err := w.handleCtx(context.Background(), mustMsg(t, 12))
	if err != nil {
		t.Fatalf("handleCtx: %v", err)
	}
	if res.Mode != "" {
		t.Errorf("mode = %q, want the message's empty mode", res.Mode)
	}
	if posts != 1 || !res.Posted {
		t.Errorf("posts = %d, result = %+v; want one posted verdict", posts, res)
	}
	saved, err := reviewstate.Load(dir, 12)
	if err != nil {
		t.Fatalf("load saved record: %v", err)
	}
	if saved.Mode != botMode || saved.Rounds != 1 || saved.LastReviewedSHA != rec.Head {
		t.Errorf("saved record = %+v, want bot mode, one round, head %s", saved, rec.Head)
	}
}
