package agentjob

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// contMD is a continuation.md the test writes the way a yielding round
// would — the canonical section names, real content under "In flight" and
// "Next steps" (the invariant-8 sections).
const contMD = `# Continuation — w1

## Goal
make the photos

## Done so far
- queued two photo jobs

## In flight (corr ids)
- w1-img-1: photo generation on the 4090

## What to do with each result
- w1-img-1: check the file, keep or requeue

## Next steps
- verify the photos, post the PR

## Gotchas
- none
`

// parkJob stores a job, writes its continuation, and parks it waiting on
// the two corrs the continuation names — the state a yielding round leaves.
func parkJob(t *testing.T, s *Store, id string) {
	t.Helper()
	ingest(t, s, Spec{ID: id, Title: "w", Instructions: "do the thing", Priority: 5, CreatedAt: time.Now().UTC()})
	setRunning(t, s, id)
	// Through the store's write path, not os.WriteFile: the prompt builder
	// reads the continuation with ReadFile, which in db mode answers from
	// job_files, where a hand-written file never lands.
	if err := s.WriteFile(id, "continuation.md", []byte(contMD)); err != nil {
		t.Fatal(err)
	}
	if err := s.Yield(id, []string{"w1-img-1", "w1-img-2"}, time.Now().Add(time.Hour), "parked"); err != nil {
		t.Fatal(err)
	}
}

// wakeJob records the given results and wakes the parked job.
func wakeJob(t *testing.T, s *Store, id string, results map[string]string) {
	t.Helper()
	for corr, ref := range results {
		if err := s.RecordResult(id, corr, ref); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Wake(id, "manual"); err != nil {
		t.Fatalf("wake: %v", err)
	}
}

// TestPromptContinuation: a woken job's next round prompt carries its
// continuation.md, the result refs, and the marker lines — before the job
// instructions (acceptance 1, EVB-16).
func TestPromptContinuation(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir()) // don't drain the real inbox
	s := newStore(t)
	parkJob(t, s, "w1")
	wakeJob(t, s, "w1", map[string]string{
		"w1-img-1": "/tmp/photos/img1.png",
		"w1-img-2": "a landscape, 1024x1024",
	})
	j, err := s.Get("w1")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: s, Brief: func(string) string { return "RULES" }, StackStatus: func() string { return "" }, Capabilities: func() string { return "" }}
	p := r.Prompt(j, "local", "")

	for _, w := range []string{
		"=== CONTINUATION — you yielded earlier",
		"verify the photos, post the PR", // the "Next steps" section text
		"w1-img-1: photo generation on the 4090", // the "In flight" section text
		"RESULTS — what came back while the job waited:",
		"- w1-img-1: /tmp/photos/img1.png",
		"- w1-img-2: a landscape, 1024x1024",
		"jarvis-mq results flow.w1",
		"=== END CONTINUATION ===",
	} {
		if !strings.Contains(p, w) {
			t.Errorf("prompt lacks %q:\n%s", w, p)
		}
	}
	// The continuation lands between the job line and the instructions:
	// the round sees what it was doing BEFORE re-reading the job text.
	ji, ci, ti := strings.Index(p, "=== YOUR JOB THIS ROUND"), strings.Index(p, "=== CONTINUATION"), strings.Index(p, "do the thing")
	if !(ji < ci && ci < ti) {
		t.Errorf("bad ordering: job=%d continuation=%d instructions=%d", ji, ci, ti)
	}
}

// TestPromptContinuationTimeout: a deadline wake marks the results partial
// and lists the missing corr as not arrived.
func TestPromptContinuationTimeout(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	parkJob(t, s, "w2")
	if err := s.RecordResult("w2", "w1-img-1", "/tmp/photos/img1.png"); err != nil {
		t.Fatal(err)
	}
	pastDeadline(t, s, "w2")
	if _, err := s.Wake("w2", ""); err != nil {
		t.Fatalf("timeout wake: %v", err)
	}
	j, err := s.Get("w2")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: s, Brief: func(string) string { return "" }, StackStatus: func() string { return "" }, Capabilities: func() string { return "" }}
	p := r.Prompt(j, "local", "")
	for _, w := range []string{
		"- w1-img-1: /tmp/photos/img1.png",
		"- w1-img-2: (not arrived yet)",
		"may be PARTIAL",
	} {
		if !strings.Contains(p, w) {
			t.Errorf("timeout prompt lacks %q:\n%s", w, p)
		}
	}
}

// TestPromptFreshNoContinuation: an ordinary round is prompt-identical to
// before EVB-16 — no continuation block for a job that never yielded.
func TestPromptFreshNoContinuation(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "f1", Title: "f", Instructions: "do the thing", Priority: 5, CreatedAt: time.Now().UTC()})
	j, err := s.Get("f1")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: s, Brief: func(string) string { return "RULES" }, StackStatus: func() string { return "" }, Capabilities: func() string { return "" }}
	p := r.Prompt(j, "local", "")
	if strings.Contains(p, "CONTINUATION") {
		t.Errorf("fresh prompt must not carry a continuation block:\n%s", p)
	}
}

// TestPromptCapabilities: the round preamble carries the event toolbox
// (acceptance 2, EVB-31) — the catalog lines from the Capabilities hook
// under the CAPABILITIES header, followed by the cost-model heuristic, and
// the block sits before the job text. An empty catalog omits the block.
func TestPromptCapabilities(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "c1", Title: "c", Instructions: "do the thing", Priority: 5, CreatedAt: time.Now().UTC()})
	j, err := s.Get("c1")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: s, Brief: func(string) string { return "" },
		StackStatus: func() string { return "" },
		Capabilities: func() string { return "image.generate\twhere=gpu\tcost=needs brain out\tdepth=0\ttypical~45s" }}
	p := r.Prompt(j, "local", "")
	for _, w := range []string{
		"CAPABILITIES (jarvis-mq caps",
		"image.generate",
		"needs brain out",
		"Cost model:",
		"submit them all before yielding",
	} {
		if !strings.Contains(p, w) {
			t.Errorf("prompt missing %q:\n%s", w, p)
		}
	}
	capsIdx, jobIdx := strings.Index(p, "CAPABILITIES"), strings.Index(p, "YOUR JOB THIS ROUND")
	if capsIdx < 0 || jobIdx < 0 || capsIdx > jobIdx {
		t.Errorf("catalog block must precede the job text (caps=%d job=%d):\n%s", capsIdx, jobIdx, p)
	}
	r.Capabilities = func() string { return "" }
	if p := r.Prompt(j, "local", ""); strings.Contains(p, "CAPABILITIES") {
		t.Errorf("empty catalog must omit the block:\n%s", p)
	}
}

// TestRunRoundEnv: the round command's env carries the job id and the
// reply queue (acceptance 2, EVB-16) — JARVIS_JOB_ID=<id>,
// JARVIS_REPLY_QUEUE=flow.<id> — with no duplicate from the process env.
func TestRunRoundEnv(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	t.Setenv("JARVIS_REDIS", "off") // no live streaming in the test
	s := newStore(t)
	ingest(t, s, Spec{ID: "e1", Title: "e", Instructions: "x", Priority: 5, CreatedAt: time.Now().UTC()})

	// Run appends the round env to the command after Command returns, so
	// capture the *exec.Cmd and inspect it once Run is done.
	var captured *exec.Cmd
	r := &Runner{
		Store: s,
		Command: func(driver, prompt, effort string) *exec.Cmd {
			captured = exec.Command("true")
			return captured
		},
	}
	if _, err := r.Run(context.Background(), "e1", "r1", "local", ""); err != nil {
		t.Fatalf("run: %v", err)
	}
	var jobN, qN int
	for _, kv := range captured.Env {
		switch kv {
		case "JARVIS_JOB_ID=e1":
			jobN++
		case "JARVIS_REPLY_QUEUE=flow.e1":
			qN++
		}
	}
	if jobN != 1 {
		t.Errorf("JARVIS_JOB_ID=e1 present %d times, want 1", jobN)
	}
	if qN != 1 {
		t.Errorf("JARVIS_REPLY_QUEUE=flow.e1 present %d times, want 1", qN)
	}
}

func TestStreamSessionID(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want string
	}{
		{"empty", "", ""},
		{"plain output", "hello world\nfinal answer\n", ""},
		{"init only", `{"type":"system","subtype":"init","session_id":"s-init"}`, "s-init"},
		{"init and result", `{"type":"system","subtype":"init","session_id":"s-init"}
{"type":"assistant","message":{"content":[]}}
{"type":"result","subtype":"success","session_id":"s-res","result":"done"}`, "s-res"},
		{"result without sid falls back to init", `{"type":"system","subtype":"init","session_id":"s-init"}
{"type":"result","subtype":"error_max_turns"}`, "s-init"},
		{"garbage lines skipped", `not json
{"type":"system","subtype":"init","session_id":"s-init"}
{broken`, "s-init"},
	}
	for _, tc := range cases {
		if got := streamSessionID(tc.out); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestRecordSessionID: a yielding round leaves its Claude Code session id
// in continuation.json (plan tasks 16/18) so a resume can re-attach it.
func TestRecordSessionID(t *testing.T) {
	s := newStore(t)
	parkJob(t, s, "w1")
	if err := s.WriteContinuation(&Continuation{JobID: "w1", WaitOn: []string{"w1-img-1"}, At: time.Now().UTC().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: s}
	r.recordSessionID("w1", "sess-123")
	c, err := s.ReadContinuation("w1")
	if err != nil {
		t.Fatal(err)
	}
	if c.SessionID != "sess-123" {
		t.Errorf("session id %q, want sess-123", c.SessionID)
	}
	// A second record with the same id is a no-op; a different one replaces it.
	r.recordSessionID("w1", "sess-123")
	r.recordSessionID("w1", "sess-456")
	c, _ = s.ReadContinuation("w1")
	if c.SessionID != "sess-456" {
		t.Errorf("session id %q, want sess-456", c.SessionID)
	}
	// No continuation (a round that never yielded): silently a no-op.
	ingest(t, s, Spec{ID: "w2", Title: "w", Instructions: "x", Priority: 5, CreatedAt: time.Now().UTC()})
	r.recordSessionID("w2", "sess-789")
	if _, err := s.ReadContinuation("w2"); !os.IsNotExist(err) {
		t.Errorf("ReadContinuation(w2) err %v, want ErrNotExist", err)
	}
}

// TestResumeSessionID: a woken round re-attaches its yielding session only
// when the continuation records a session id AND the session file is still
// on disk; anything less is the ordinary fresh round (EVB-18).
func TestResumeSessionID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := t.TempDir()
	t.Chdir(cwd)
	s := newStore(t)
	parkJob(t, s, "w1")
	if err := s.WriteContinuation(&Continuation{JobID: "w1", WaitOn: []string{"w1-img-1", "w1-img-2"}, At: time.Now().UTC().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: s}
	ingest(t, s, Spec{ID: "w2", Title: "w", Instructions: "x", Priority: 5, CreatedAt: time.Now().UTC()})

	// Never yielded (no continuation): fresh round.
	if got := r.resumeSessionID("w2", "", "local"); got != "" {
		t.Errorf("w2: resumeSessionID %q, want empty", got)
	}
	// Yielded, but the session id was never recorded: fresh round.
	if got := r.resumeSessionID("w1", "", "local"); got != "" {
		t.Errorf("w1 no-sid: got %q, want empty", got)
	}
	// Session id recorded, but the session file is gone: fresh round.
	sid := "sess-123"
	c, err := s.ReadContinuation("w1")
	if err != nil {
		t.Fatal(err)
	}
	c.SessionID = sid
	if err := s.WriteContinuation(c); err != nil {
		t.Fatal(err)
	}
	if got := r.resumeSessionID("w1", "", "local"); got != "" {
		t.Errorf("w1 no-file: got %q, want empty", got)
	}
	// Session file present: resume.
	sf := claudeSessionFile(cwd, sid)
	if err := os.MkdirAll(filepath.Dir(sf), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sf, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := r.resumeSessionID("w1", "", "local"); got != sid {
		t.Errorf("w1: resumeSessionID %q, want %q", got, sid)
	}
}

// TestResumeSessionIDWindowFit: a session that outgrew the CURRENT driver's
// context window is not re-attached — the resumed request (and its
// auto-compaction, which re-sends the whole history) would exceed the
// engine's --ctx-size and die on the first API call. The driver can differ
// from the one that created the session (a spec-driver job whose earlier
// wakes ran on the brain lane). A fresh round is the fallback.
func TestResumeSessionIDWindowFit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := t.TempDir()
	t.Chdir(cwd)
	s := newStore(t)
	parkJob(t, s, "w1")
	c := &Continuation{JobID: "w1", WaitOn: []string{"w1-x"}, At: time.Now().UTC().Format(time.RFC3339)}
	c.SessionID = "sess-big"
	if err := s.WriteContinuation(c); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: s}
	// A ~200K-token session transcript: one usage line near the end.
	sf := claudeSessionFile(cwd, "sess-big")
	if err := os.MkdirAll(filepath.Dir(sf), 0o755); err != nil {
		t.Fatal(err)
	}
	usage := `{"usage":{"input_tokens":1,"cache_creation_input_tokens":60,"cache_read_input_tokens":202000,"output_tokens":400}}` + "\n"
	if err := os.WriteFile(sf, []byte("{}\n"+usage), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := sessionPromptTokens(sf); got != 202461 {
		t.Fatalf("sessionPromptTokens = %d, want 202461", got)
	}
	// igpu driver (64K window): the 202K session does not fit → fresh round.
	if got := r.resumeSessionID("w1", "", "igpu"); got != "" {
		t.Errorf("igpu: resumeSessionID %q, want empty (session too big)", got)
	}
	// local driver (256K window): the same session fits → resume.
	if got := r.resumeSessionID("w1", "", "local"); got != "sess-big" {
		t.Errorf("local: resumeSessionID %q, want sess-big", got)
	}
	// A paid driver has no fixed local window → never refused on size.
	if got := r.resumeSessionID("w1", "", "sonnet"); got != "sess-big" {
		t.Errorf("sonnet: resumeSessionID %q, want sess-big", got)
	}
}

// TestSessionPromptTokensSkipsSyntheticErrors: a session whose last round
// died with "Prompt is too long" ends its transcript with a synthetic
// zero-usage error record (the real xolotl-dsv41-serve-1 shape,
// 2026-12-22). The measurement must skip it and read the last REAL usage
// record — otherwise the session that just died on size measures 0, the
// guard stays blind and every wake re-attaches what the engine rejected.
func TestSessionPromptTokensSkipsSyntheticErrors(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := t.TempDir()
	t.Chdir(cwd)
	s := newStore(t)
	parkJob(t, s, "w1")
	c := &Continuation{JobID: "w1", WaitOn: []string{"w1-x"}, At: time.Now().UTC().Format(time.RFC3339)}
	c.SessionID = "sess-died"
	if err := s.WriteContinuation(c); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: s}
	sf := claudeSessionFile(cwd, "sess-died")
	if err := os.MkdirAll(filepath.Dir(sf), 0o755); err != nil {
		t.Fatal(err)
	}
	// The last real assistant record: 1 + 14 + 202507 + 762 = 203284 tokens.
	real := `{"type":"assistant","message":{"model":"test-model","usage":{"input_tokens":1,"cache_creation_input_tokens":14,"cache_read_input_tokens":202507,"output_tokens":762}}}` + "\n"
	// The record the failed round wrote last: synthetic, zeroed usage.
	errRec := `{"type":"assistant","message":{"model":"<synthetic>","usage":{"output_tokens_details":null,"input_tokens":0,"output_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"server_tool_use":{"web_search_requests":0,"web_fetch_requests":0}},"content":[{"type":"text","text":"Prompt is too long · automatic compaction failed: API Error: 400 request (159488 tokens) exceeds the available context size (65536 tokens)"}]},"error":"invalid_request","isApiErrorMessage":true}` + "\n"
	if err := os.WriteFile(sf, []byte(real+errRec), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := sessionPromptTokens(sf); got != 203284 {
		t.Fatalf("sessionPromptTokens = %d, want 203284 (last real usage, error record skipped)", got)
	}
	// The guard fires for the igpu driver on the session that died on size.
	if got := r.resumeSessionID("w1", "", "igpu"); got != "" {
		t.Errorf("igpu: resumeSessionID %q, want empty (session that died on size)", got)
	}
	// ...and still re-attaches it on the driver whose window it fits.
	if got := r.resumeSessionID("w1", "", "local"); got != "sess-died" {
		t.Errorf("local: resumeSessionID %q, want sess-died", got)
	}
}

// TestContextWindowFor: the driver's fixed context window, mirroring what
// agent-local exports. 0 = no fixed local window (paid drivers).
func TestContextWindowFor(t *testing.T) {
	t.Setenv("IGPU_CONTEXT_TOKENS", "")
	t.Setenv("LOCAL_CONTEXT_TOKENS", "")
	if got := contextWindowFor("igpu"); got != 65536 {
		t.Errorf("igpu default = %d, want 65536", got)
	}
	if got := contextWindowFor("local"); got != 262144 {
		t.Errorf("local default = %d, want 262144", got)
	}
	if got := contextWindowFor("sonnet"); got != 0 {
		t.Errorf("sonnet = %d, want 0 (no fixed local window)", got)
	}
	if got := contextWindowFor("opus"); got != 0 {
		t.Errorf("opus = %d, want 0", got)
	}
	t.Setenv("IGPU_CONTEXT_TOKENS", "32768")
	if got := contextWindowFor("igpu"); got != 32768 {
		t.Errorf("igpu override = %d, want 32768", got)
	}
	t.Setenv("LOCAL_CONTEXT_TOKENS", "131072")
	if got := contextWindowFor("local"); got != 131072 {
		t.Errorf("local override = %d, want 131072", got)
	}
}

// TestSessionPromptTokens: the estimate reads the LAST usage record and
// sums the four token counts, ignoring the decoy keys that contain
// "input_tokens" as a substring.
func TestSessionPromptTokens(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	body := strings.Join([]string{
		`{"x":"nope"}`,
		`{"usage":{"input_tokens":10,"cache_creation_input_tokens":5,"cache_read_input_tokens":100,"output_tokens":2,` +
			`"cache_creation":{"ephemeral_5m_input_tokens":999},"output_tokens_details":{"thinking_tokens":7}}}}`,
		`{"x":"more"}`,
		`{"usage":{"input_tokens":1,"cache_creation_input_tokens":60,"cache_read_input_tokens":200,"output_tokens":400}}`,
	}, "\n")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	// Last usage wins: 1+60+200+400 = 661. The 999 and 7 decoys ignored.
	if got := sessionPromptTokens(path); got != 661 {
		t.Errorf("sessionPromptTokens = %d, want 661", got)
	}
	// Missing file → 0 (never blocks a resume on an unreadable transcript).
	if got := sessionPromptTokens(filepath.Join(dir, "missing.jsonl")); got != 0 {
		t.Errorf("missing file = %d, want 0", got)
	}
}

// TestClaudeSessionFile: the session transcript lives under
// $HOME/.claude/projects/<slug>/<sid>.jsonl, the slug being the working
// directory with every non-alphanumeric replaced by "-".
func TestClaudeSessionFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	want := filepath.Join(home, ".claude", "projects", "-home-agent-ai-agent-build", "abc.jsonl")
	if got := claudeSessionFile("/home/agent/ai-agent-build", "abc"); got != want {
		t.Errorf("claudeSessionFile = %q, want %q", got, want)
	}
}

// ---------------------------------------------------------------------------
// plg-8 — agent.<job>.<state> lifecycle events from the round runner.
// ---------------------------------------------------------------------------

// eventRecorder is the fake publisher Runner.Events takes: it records every
// event in the order they were published (interleaved with "work" marks the
// agent command leaves in the same log) and fails every publish when err is
// set.
type eventRecorder struct {
	mu     sync.Mutex
	order  []string
	events []queue.Event
	err    error
}

func (f *eventRecorder) publish(_ context.Context, e queue.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.order = append(f.order, "event:"+e.State)
	f.events = append(f.events, e)
	return f.err
}

// mark records a non-event step (the agent command starting) in the same
// ordered log, so a test can prove started came before the work.
func (f *eventRecorder) mark(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.order = append(f.order, s)
}

// states returns the published event states, in order.
func (f *eventRecorder) states() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, e := range f.events {
		out = append(out, e.State)
	}
	return out
}

// eventRunner is runner() with the event seam wired: the agent command marks
// the log before it starts, so the order of started/work/terminal is one
// slice.
func eventRunner(t *testing.T, s *Store, f *eventRecorder, script string) *Runner {
	t.Helper()
	h, err := queue.NewHistory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return &Runner{
		Store: s, History: h, Events: f.publish,
		Command:     func(string, string, string) *exec.Cmd { f.mark("work"); return exec.Command("sh", "-c", script) },
		PRLookup:    func(string) string { return "" },
		Brief:       func(string) string { return "RULES" },
		StackStatus: func() string { return "" },
	}
}

// TestRoundPublishesAgentEvents: a round publishes agent.<job>.started
// before the agent command runs and the state it settles on after it —
// done, failed or yielded — every one of them an agent event whose subject
// is the job id sanitised for the routing key while JobID and the payload
// keep the real id (the id under test contains dots).
func TestRoundPublishesAgentEvents(t *testing.T) {
	for _, tc := range []struct {
		name     string
		script   string
		terminal string
		runErr   bool
	}{
		{"done", `echo working`, "done", false},
		{"failed", `echo broken; exit 3`, "failed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("JARVIS_DATA_DIR", t.TempDir())
			s := newStore(t)
			const id = "chat-1797.287.312" // dots: illegal in a routing-key segment
			ingest(t, s, Spec{ID: id, Title: "T", Instructions: "do it", Branch: "phase-1-x"})
			f := &eventRecorder{}
			r := eventRunner(t, s, f, tc.script)
			_, err := r.Run(context.Background(), id, "r1", "local", "")
			if (err != nil) != tc.runErr {
				t.Fatalf("Run err = %v, want error: %v", err, tc.runErr)
			}

			if got, want := f.order, []string{"event:started", "work", "event:" + tc.terminal}; !reflect.DeepEqual(got, want) {
				t.Errorf("order = %v, want %v", got, want)
			}
			for _, e := range f.events {
				if e.Kind != queue.AgentKind {
					t.Errorf("event kind = %q, want %q", e.Kind, queue.AgentKind)
				}
				if e.Subject != "chat-1797_287_312" {
					t.Errorf("subject = %q, want the dots replaced", e.Subject)
				}
				if e.JobID != id {
					t.Errorf("JobID = %q, want the real id %q", e.JobID, id)
				}
				if got := e.Data["job_id"]; got != id {
					t.Errorf("Data[job_id] = %v, want the real id %q", got, id)
				}
				if got := e.Data["branch"]; got != "phase-1-x" {
					t.Errorf("Data[branch] = %v, want phase-1-x", got)
				}
				if e.Data["driver"] != "local" {
					t.Errorf("Data[driver] = %v, want local", e.Data["driver"])
				}
				if e.Data["model"] == nil || e.Data["model"] == "" {
					t.Error("Data[model] is empty")
				}
			}
			if got := f.events[1].RoutingKey(); got != "agent.chat-1797_287_312."+tc.terminal {
				t.Errorf("routing key = %q", got)
			}
		})
	}
}

// TestRoundPublishesYielded: a round that yields leaves the job waiting, so
// its terminal event is yielded, not done — even though the command exited 0.
func TestRoundPublishesYielded(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	const id = "y1"
	ingest(t, s, Spec{ID: id, Title: "Y", Instructions: "wait for results"})
	f := &eventRecorder{}
	r := eventRunner(t, s, f, `echo ok`)
	r.Command = func(string, string, string) *exec.Cmd {
		f.mark("work")
		if err := s.Yield(id, []string{"w1"}, time.Now().Add(time.Hour), "parked"); err != nil {
			t.Errorf("yield: %v", err)
		}
		return exec.Command("sh", "-c", `echo ok`)
	}
	j, err := r.Run(context.Background(), id, "r1", "local", "")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if j.Status != Waiting {
		t.Fatalf("status = %q, want waiting", j.Status)
	}
	if got, want := f.states(), []string{"started", "yielded"}; !reflect.DeepEqual(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}
}

// TestPublishErrorDoesNotChangeTheRound: a publisher that fails (broker down,
// confirm never acked) logs and carries on — the round's error and its
// settled status are exactly what they would have been.
func TestPublishErrorDoesNotChangeTheRound(t *testing.T) {
	for _, tc := range []struct {
		name    string
		script  string
		wantErr bool
		status  string
	}{
		{"done", `echo working`, false, Done},
		{"failed", `exit 3`, true, Failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("JARVIS_DATA_DIR", t.TempDir())
			s := newStore(t)
			ingest(t, s, Spec{ID: "e1", Title: "E", Instructions: "do it"})
			f := &eventRecorder{err: errors.New("broker down")}
			r := eventRunner(t, s, f, tc.script)
			j, err := r.Run(context.Background(), "e1", "r1", "local", "")
			if (err != nil) != tc.wantErr {
				t.Fatalf("Run err = %v, want error: %v", err, tc.wantErr)
			}
			if j.Status != tc.status {
				t.Errorf("status = %q, want %q", j.Status, tc.status)
			}
			// Both publishes were still attempted, and the round's own work
			// (the transcript) landed either way.
			if got, want := f.states(), []string{"started", agentEventState(tc.status)}; !reflect.DeepEqual(got, want) {
				t.Errorf("states = %v, want %v", got, want)
			}
			if _, err := os.Stat(filepath.Join(s.JobDir("e1"), "transcript.txt")); err != nil {
				t.Errorf("transcript: %v", err)
			}
		})
	}
}

// TestAgentEventState: only the three round outcomes name an event.
func TestAgentEventState(t *testing.T) {
	for status, want := range map[string]string{
		Done: "done", Failed: "failed", Waiting: "yielded",
		Running: "", Ready: "", Paused: "", Parked: "", Claimed: "",
	} {
		if got := agentEventState(status); got != want {
			t.Errorf("agentEventState(%q) = %q, want %q", status, got, want)
		}
	}
}

// TestPublishAgentEventWithoutEvents: an unwired runner (Events nil) is a
// no-op, not a panic — the default for every caller that has not wired a
// broker yet.
func TestPublishAgentEventWithoutEvents(t *testing.T) {
	r := &Runner{}
	r.publishAgentEvent(Job{Spec: Spec{ID: "a.b"}}, "done", "")
}

// TestPromptBoardBrief: when the board has posts, the BOARD block appears
// in the round prompt directly after the MAILBOX section (plg-20).
func TestPromptBoardBrief(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "b1", Title: "b", Instructions: "do the thing", Priority: 5, CreatedAt: time.Now().UTC()})
	j, err := s.Get("b1")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{
		Store:        s,
		Brief:        func(string) string { return "RULES" },
		StackStatus:  func() string { return "" },
		Capabilities: func() string { return "" },
		Mailbox:      func(string) string { return "review_request from sonnet: PR #1" },
		BoardBrief:   func() string { return "- [plg-19] state events live\n- [plg-15] board mirroring to Plane" },
	}
	p := r.Prompt(j, "local", "")
	for _, w := range []string{
		"BOARD — message board brief",
		"- [plg-19] state events live",
		"- [plg-15] board mirroring to Plane",
	} {
		if !strings.Contains(p, w) {
			t.Errorf("prompt lacks %q:\n%s", w, p)
		}
	}
	// Ordering: MAILBOX, then BOARD, then the job — the brief is injected
	// directly after the mailbox section, before the round's work.
	mi, bi, ji := strings.Index(p, "MAILBOX"), strings.Index(p, "BOARD — message board brief"), strings.Index(p, "=== YOUR JOB THIS ROUND")
	if !(mi >= 0 && mi < bi && bi < ji) {
		t.Errorf("bad ordering: mailbox=%d board=%d job=%d", mi, bi, ji)
	}
}

// TestPromptBoardBriefPluginOff: the message-board plugin off (fetch
// prints nothing) → the section is absent; an idle-board round is
// prompt-identical to before plg-20.
func TestPromptBoardBriefPluginOff(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "b2", Title: "b", Instructions: "do the thing", Priority: 5, CreatedAt: time.Now().UTC()})
	j, err := s.Get("b2")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{
		Store:        s,
		Brief:        func(string) string { return "" },
		StackStatus:  func() string { return "" },
		Capabilities: func() string { return "" },
		Mailbox:      func(string) string { return "" },
		BoardBrief:   func() string { return "" },
	}
	p := r.Prompt(j, "local", "")
	if strings.Contains(p, "BOARD —") {
		t.Errorf("plugin-off prompt must not carry a board section:\n%s", p)
	}
	if !strings.Contains(p, "do the thing") {
		t.Errorf("plugin-off prompt lost the job text:\n%s", p)
	}
}

// TestBoardBriefTimeoutDoesNotFailRound: a wedged `jarvis-mq board brief`
// (a script that sleeps, under a short timeout) yields no brief and the
// round proceeds — round start is never stalled by the board (plg-20).
func TestBoardBriefTimeoutDoesNotFailRound(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-jarvis-mq")
	// exec: the sleep replaces the shell, so the context kill ends the
	// only process holding the output pipe (a bare `sleep 30` child would
	// keep the pipe open and Wait would block past the deadline).
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldBin, oldTo := boardBriefBin, boardBriefTimeout
	boardBriefBin, boardBriefTimeout = bin, 150*time.Millisecond
	t.Cleanup(func() { boardBriefBin, boardBriefTimeout = oldBin, oldTo })

	s := newStore(t)
	ingest(t, s, Spec{ID: "b3", Title: "b", Instructions: "do the thing", Priority: 5, CreatedAt: time.Now().UTC()})
	j, err := s.Get("b3")
	if err != nil {
		t.Fatal(err)
	}
	// No BoardBrief stub: the default fetch runs, times out, and returns "".
	r := &Runner{
		Store:        s,
		Brief:        func(string) string { return "" },
		StackStatus:  func() string { return "" },
		Capabilities: func() string { return "" },
		Mailbox:      func(string) string { return "" },
	}
	start := time.Now()
	p := r.Prompt(j, "local", "")
	if el := time.Since(start); el > 10*time.Second {
		t.Errorf("round start waited %s on the board (timeout must be short)", el)
	}
	if strings.Contains(p, "BOARD —") {
		t.Errorf("timed-out brief leaked into the prompt:\n%s", p)
	}
	if !strings.Contains(p, "do the thing") {
		t.Errorf("timeout lost the job text:\n%s", p)
	}
}
// TestFinishMidRoundKeepsTheRoundsLastWords: `jarvis-jobs finish <id> 1`
// runs while the round is still streaming its transcript, and the CLI passes
// no output. Finish must read the live transcript back so the settled job
// keeps a summary and the OnEnd (errq) report carries the round's last words
// instead of a context-free "agent exited with status 1" with an empty log
// tail (2026-12-15: a blocked jmc-8 round's honest finish 1 filed a fix job
// the fixer had to reconstruct from the state files alone).
func TestFinishMidRoundKeepsTheRoundsLastWords(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "ctx", Title: "T", Instructions: "do", Priority: 5, CreatedAt: time.Now().UTC()})
	setRunning(t, s, "ctx")
	tr := `{"type":"assistant","message":{"content":[{"type":"text","text":"blocked on the JMC chain merge — eight PRs open, nothing live to check"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(s.JobDir("ctx"), "transcript.txt"), []byte(tr), 0o644); err != nil {
		t.Fatal(err)
	}
	r := runner(t, s, "true")
	var endJob Job
	var endOut string
	r.OnEnd = func(j Job, out string) { endJob, endOut = j, out }
	j, err := r.Finish("ctx", 1, "")
	if err == nil || err.Error() != "agent exited with status 1" {
		t.Fatalf("Finish err = %v, want the exit-status error", err)
	}
	if j.Status != Failed {
		t.Fatalf("status = %s, want failed", j.Status)
	}
	if !strings.Contains(j.Summary, "blocked on the JMC chain merge") {
		t.Fatalf("summary lost the round's last words: %q", j.Summary)
	}
	if endOut != tr {
		t.Fatalf("OnEnd log tail = %q, want the transcript", endOut)
	}
	if endJob.Status != Failed {
		t.Fatalf("OnEnd saw status %s, want failed", endJob.Status)
	}
	b, rerr := os.ReadFile(filepath.Join(s.JobDir("ctx"), "output.txt"))
	if rerr != nil || !strings.Contains(string(b), "blocked") {
		t.Fatalf("output.txt = %q (err %v), want the summary", b, rerr)
	}
}

// TestFinishZeroKeepsAFailedVerdict: the round's own `finish <id> 1` settled
// the job failed and the error queue did not park it on a fix (queue
// disabled, billing failure, error-fix-tagged source); the agent process then
// exits 0. The settle must keep the failed verdict and its error instead of
// flipping the job to Done.
func TestFinishZeroKeepsAFailedVerdict(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "verdict", Title: "T", Instructions: "do", Priority: 5, CreatedAt: time.Now().UTC()})
	setRunning(t, s, "verdict")
	if err := s.SetStatus("verdict", State{Status: Failed, Error: "agent exited with status 1"}); err != nil {
		t.Fatal(err)
	}
	r := runner(t, s, "true")
	j, err := r.Finish("verdict", 0, "round output")
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if j.Status != Failed {
		t.Fatalf("status = %s, want the failed verdict kept", j.Status)
	}
	if j.Error != "agent exited with status 1" {
		t.Fatalf("error = %q, want the settled verdict's error", j.Error)
	}
}

// TestKillChildTakesWholeProcessGroup: a driver child started with
// setChildSysProcAttr owns its process group, so killChild's SIGKILL to
// -pgid takes the driver AND its spawned grandchild down together. This is
// the orphan fix: Pdeathsig alone would only ever kill the direct child.
func TestKillChildTakesWholeProcessGroup(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("process-group kill is Linux-only (run_linux.go)")
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	cmd := exec.Command("sh", "-c",
		fmt.Sprintf("sleep 300 & echo $! > %s; wait", pidFile))
	attr := &syscall.SysProcAttr{}
	setChildSysProcAttr(attr)
	cmd.SysProcAttr = attr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	driverPid := cmd.Process.Pid
	// Wait for the grandchild to publish its pid.
	var gpid int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && gpid == 0 {
		if b, err := os.ReadFile(pidFile); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				gpid = n
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if gpid == 0 {
		t.Fatal("grandchild pid never appeared")
	}
	killChild(cmd)
	_ = cmd.Wait()
	// Both the driver and the group's grandchild must be gone; poll briefly
	// because the orphan is reaped by init, not by this process.
	for _, pid := range []int{driverPid, gpid} {
		gone := false
		deadline = time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) && !gone {
			if err := syscall.Kill(pid, 0); err != nil {
				gone = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !gone {
			t.Errorf("pid %d still alive after killChild (group kill leaked)", pid)
		}
	}
}
