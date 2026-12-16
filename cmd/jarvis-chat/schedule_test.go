package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/models"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/photo"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/voices"
)

func TestParseSchedulePrefix(t *testing.T) {
	raw := "I'll queue that.\n\nSCHEDULE:\ntitle: add /health\ninstructions:\nAdd a tiny /health handler.\nKeep it small.\n"
	b, found, bad, stripped := parseSchedule(raw)
	if !found || bad {
		t.Fatalf("found=%v malformed=%v", found, bad)
	}
	if b.Title != "add /health" {
		t.Fatalf("title %q", b.Title)
	}
	if !strings.Contains(b.Instructions, "/health") {
		t.Fatalf("instructions %q", b.Instructions)
	}
	if strings.Contains(stripped, "SCHEDULE") {
		t.Fatalf("not stripped: %q", stripped)
	}
}

func TestParseScheduleFence(t *testing.T) {
	raw := "ok\n```schedule\ntitle: fix fan\ninstructions: check OpenRGB\n```\n"
	b, found, bad, _ := parseSchedule(raw)
	if !found || bad || b.Title != "fix fan" {
		t.Fatalf("%+v found=%v bad=%v", b, found, bad)
	}
}

func TestParseScheduleMalformed(t *testing.T) {
	_, found, bad, _ := parseSchedule("SCHEDULE:\ntitle: only\n")
	if !found || !bad {
		t.Fatalf("want malformed, found=%v bad=%v", found, bad)
	}
}

func TestParseScheduleNone(t *testing.T) {
	_, found, bad, stripped := parseSchedule("just chatting")
	if found || bad || stripped != "just chatting" {
		t.Fatalf("found=%v bad=%v stripped=%q", found, bad, stripped)
	}
}

func TestEnqueueFromChatAndConfirm(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)
	t.Setenv("JARVIS_CONF", dir)
	in := chat.Incoming{ChannelID: "c1", MessageID: "m1", Content: "!build add /health\nsmall job"}
	title, body := titleAndBody("add /health\nsmall job")
	id, err := enqueueFromChat(in, agentjob.ClassBuild, title, body, chatJobPriority)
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
	if j.Source != "discord" || j.Driver != "local" || j.DiscordMessageID != "m1" {
		t.Fatalf("%+v", j.Spec)
	}
	if j.Class != agentjob.ClassBuild {
		t.Fatalf("!build job class = %q, want build", j.Class)
	}
	if _, err := os.Stat(filepath.Join(dir, "pause-signal")); !os.IsNotExist(err) {
		t.Fatal("pause-signal must not be created")
	}
	confirm := enqueueConfirm(id, title)
	if !strings.Contains(confirm, id) {
		t.Fatalf("confirm %q", confirm)
	}
	if !strings.Contains(confirm, title) {
		t.Fatalf("confirm does not name the job: %q", confirm)
	}
}

// TestLoopJobsSwitchRoutesToLoopDriver: the cutover switch — with
// $JARVIS_CONF/loop-jobs present, chat-queued jobs store driver "loop"
// (loopd claims them) and the confirm says so; without it, driver
// "local" as before (agent-run's fallback path).
func TestLoopJobsSwitchRoutesToLoopDriver(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)
	t.Setenv("JARVIS_CONF", dir)
	in := chat.Incoming{ChannelID: "c1", MessageID: "m1"}
	title, body := titleAndBody("add /health\nsmall job")

	id, err := enqueueFromChat(in, agentjob.ClassBuild, title, body, chatJobPriority)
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
	if j.Driver != "local" {
		t.Fatalf("switch off: driver = %q, want local", j.Driver)
	}
	if strings.Contains(enqueueConfirm(id, title), "loopd") {
		t.Fatal("switch off: confirm must not mention loopd")
	}

	if err := os.WriteFile(filepath.Join(dir, "loop-jobs"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	id2, err := enqueueFromChat(in, agentjob.ClassBuild, title, body, chatJobPriority)
	if err != nil {
		t.Fatal(err)
	}
	j2, err := s.Get(id2)
	if err != nil {
		t.Fatal(err)
	}
	if j2.Driver != agentjob.DriverLoop {
		t.Fatalf("switch on: driver = %q, want loop", j2.Driver)
	}
	if !strings.Contains(enqueueConfirm(id2, title), "loopd") {
		t.Fatalf("switch on: confirm %q must mention loopd", enqueueConfirm(id2, title))
	}
}

func TestEnqueueFromChatFixClass(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)
	// Hermetic against the loop-jobs cutover switch: no marker in the
	// conf dir, so the job stores driver "local" wherever the test runs.
	t.Setenv("JARVIS_CONF", t.TempDir())
	in := chat.Incoming{ChannelID: "c1", MessageID: "m1"}
	id, err := enqueueFromChat(in, agentjob.ClassFix, "fix the fan curve", "body", chatJobPriority)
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
	if j.Class != agentjob.ClassFix {
		t.Fatalf("!fix job class = %q, want fix", j.Class)
	}
}

func TestEnqueueFromChatFixNow(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)
	in := chat.Incoming{ChannelID: "c1", MessageID: "m1"}
	id, err := enqueueFromChat(in, agentjob.ClassFix, "fixnow: unblock the build", "body", fixNowJobPriority)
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
	// A !fixnow job lands in the fix band at the top-of-band priority, ahead
	// of ordinary fixes (chatJobPriority) and alongside a !photonow.
	if j.Class != agentjob.ClassFix {
		t.Errorf("class = %q, want fix", j.Class)
	}
	if j.Priority != fixNowJobPriority {
		t.Errorf("priority = %d, want %d", j.Priority, fixNowJobPriority)
	}
	if j.Priority < photoNowJobPriority {
		t.Errorf("fixnow priority %d must not be below photonow %d", j.Priority, photoNowJobPriority)
	}
}

func TestPreemptRoundFixNow(t *testing.T) {
	confDir := t.TempDir()
	preemptRound(confDir, agentjob.FixNowSignal)
	got, err := os.ReadFile(confDir + "/restart-signal")
	if err != nil {
		t.Fatalf("restart-signal not written: %v", err)
	}
	// The signal content is what the runner's signalWatcher captures to decide
	// the round was cut off by a !fixnow (and must save its context).
	if string(got) != agentjob.FixNowSignal {
		t.Errorf("restart-signal = %q, want %q", got, agentjob.FixNowSignal)
	}
	// An empty confDir is a no-op (jarvis-chat may run without a conf dir).
	preemptRound("", agentjob.FixNowSignal)
}

func TestFixNowConfirm(t *testing.T) {
	msg := fixNowConfirm("chat-1-abc")
	for _, want := range []string{"chat-1-abc", "top of the fix band", "interrupt"} {
		if !strings.Contains(msg, want) {
			t.Errorf("fixNowConfirm missing %q: %q", want, msg)
		}
	}
}

func TestApplyScheduleGoodAndMalformed(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)
	in := chat.Incoming{ChannelID: "c", MessageID: "m"}
	vis, extra := applySchedule("Sure.\nSCHEDULE:\ntitle: t\ninstructions: do it\n", in)
	if strings.Contains(vis, "SCHEDULE") {
		t.Fatalf("visible still has block: %q", vis)
	}
	if !strings.Contains(extra, "Queued agent job") {
		t.Fatalf("extra %q", extra)
	}
	vis, extra = applySchedule("SCHEDULE:\nnope\n", in)
	if !strings.Contains(extra, "malformed") {
		t.Fatalf("extra %q", extra)
	}
	if vis == "" && extra == "" {
		t.Fatal("empty")
	}
	vis, extra = applySchedule("hello", in)
	if extra != "" || vis != "hello" {
		t.Fatalf("normal chat: %q %q", vis, extra)
	}
}

func TestCutBuildFix(t *testing.T) {
	cases := []struct {
		in   string
		kind string
		rest string
		ok   bool
	}{
		{"!build add a handler", "build", "add a handler", true},
		{"!FIX the fan curve", "fix", "the fan curve", true},
		{"!fix", "fix", "", true},
		{"!fixnow restart the engine when it wedges", "fixnow", "restart the engine when it wedges", true},
		{"!FIXNOW drop the stale cache", "fixnow", "drop the stale cache", true},
		{"!fixnow", "fixnow", "", true},
		{"!fixnow\ta tab-sep fix", "fixnow", "a tab-sep fix", true},
		{"!fix", "fix", "", true},
		{"!fixnowxyz a fix", "", "", false},     // no word boundary: not a fixnow
		{"!fixx a fix", "fix", "x a fix", true}, // !fix prefix still matches
		{"hello", "", "", false},
	}
	for _, c := range cases {
		kind, rest, ok := cutBuildFix(c.in)
		if ok != c.ok || (ok && (kind != c.kind || rest != c.rest)) {
			t.Errorf("cutBuildFix(%q) = %q %q %v; want %q %q %v", c.in, kind, rest, ok, c.kind, c.rest, c.ok)
		}
	}
}

func TestHandleMessageScheduleEnqueues(t *testing.T) {
	oldBusy := busyTimeout
	oldMax := maxTimeout
	busyTimeout = 500 * time.Millisecond
	maxTimeout = 2 * time.Second
	defer func() {
		busyTimeout = oldBusy
		maxTimeout = oldMax
	}()

	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)
	t.Setenv("JARVIS_CONF", dir)

	// "add a health endpoint" is fast-classified as chat, so the
	// classify LLM call is skipped. The server only receives the
	// Chat call, which should return the SCHEDULE response.
	scheduleReply := "On it.\nSCHEDULE:\ntitle: tiny health\ninstructions: add /health\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string               `json:"model"`
			Messages []models.ChatMessage `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&req)

		time.Sleep(50 * time.Millisecond)

		// Return the SCHEDULE response.
		resp := models.ChatResponse{
			Choices: []struct {
				Message models.ChatMessage `json:"message"`
			}{
				{Message: models.ChatMessage{Role: "assistant", Content: scheduleReply}},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	t.Setenv("OLLAMA_URL", server.URL)
	client := models.NewClient()
	hAgent := newTestHermesAgent(client)

	d := &testDiscord{}
	hs := newHistoryStore()
	handleMessage(d, hAgent, voices.Get(""), deadMemory, chat.Incoming{
		ChannelID: "ch", MessageID: "msg", Content: "add a health endpoint",
	}, hs)

	if n := d.notifyCount(); n != 1 {
		t.Fatalf("notifies %d %v", n, d.notifyMsgs)
	}
	got := d.lastNotify()
	if strings.Contains(got, "SCHEDULE:") {
		t.Fatalf("reply still has SCHEDULE: %q", got)
	}
	if !strings.Contains(got, "Queued agent job") {
		t.Fatalf("reply %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "pause-signal")); !os.IsNotExist(err) {
		t.Fatal("pause-signal after SCHEDULE")
	}
	s, _ := agentjob.Open(dir)
	jobs, _ := s.List()
	if len(jobs) != 1 || jobs[0].Title != "tiny health" || jobs[0].DiscordMessageID != "msg" {
		t.Fatalf("jobs %+v", jobs)
	}
}

func TestPauseStillWritesSignal(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_CONF", dir)
	if err := os.WriteFile(dir+"/pause-signal", []byte("!pause"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pauseSignalPath()); err != nil {
		t.Fatal(err)
	}
}

func TestEnqueuePhotoJob(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)

	in := chat.Incoming{ChannelID: "chan1", MessageID: "msg1"}
	expanded := "A photo of a red panda in fresh snow, soft light."
	id, err := enqueuePhotoJob(in, "a red panda", expanded, "", false, nil)
	if err != nil {
		t.Fatalf("enqueuePhotoJob: %v", err)
	}
	if id == "" {
		t.Fatal("empty id")
	}

	// The prompt file must be written for the iGPU round to read back.
	if got, err := photo.ReadPrompt(dir, id); err != nil || got != expanded {
		t.Fatalf("prompt file = %q (err %v), want %q", got, err, expanded)
	}

	store, _ := agentjob.Open(dir)
	j, err := store.Get(id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if j.Class != agentjob.ClassBuild {
		t.Errorf("class = %q, want %q", j.Class, agentjob.ClassBuild)
	}
	if j.Priority != photoJobPriority {
		t.Errorf("priority = %d, want %d", j.Priority, photoJobPriority)
	}
	if j.Driver != "igpu" {
		t.Errorf("driver = %q, want igpu", j.Driver)
	}
	if !j.HasTag(photo.Tag) {
		t.Errorf("missing %q tag", photo.Tag)
	}
	if j.DiscordChannelID != "chan1" || j.DiscordMessageID != "msg1" {
		t.Errorf("discord fields = %q %q", j.DiscordChannelID, j.DiscordMessageID)
	}
	if j.Title != "photo: a red panda" {
		t.Errorf("title = %q", j.Title)
	}
}

func TestEnqueuePhotoJobNow(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)

	in := chat.Incoming{ChannelID: "chan1", MessageID: "msg1"}
	id, err := enqueuePhotoJob(in, "sunset", "a sunset", "", true, nil)
	if err != nil {
		t.Fatalf("enqueuePhotoJob: %v", err)
	}
	store, _ := agentjob.Open(dir)
	j, err := store.Get(id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if j.Class != agentjob.ClassFix {
		t.Errorf("class = %q, want %q", j.Class, agentjob.ClassFix)
	}
	if j.Priority != photoNowJobPriority {
		t.Errorf("priority = %d, want %d", j.Priority, photoNowJobPriority)
	}
	if !j.HasTag(photo.Tag) {
		t.Errorf("missing %q tag", photo.Tag)
	}
}

func TestEnqueuePhotoJobRejectsEmpty(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)
	if _, err := enqueuePhotoJob(chat.Incoming{}, "sunset", "   ", "", false, nil); err == nil {
		t.Fatal("expected error for empty prompt")
	}
}

func TestEnqueuePhotoJobWritesRef(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)

	in := chat.Incoming{ChannelID: "chan1", MessageID: "msg1"}
	ref := []byte{0x89, 'P', 'N', 'G', 1, 2, 3}
	id, err := enqueuePhotoJob(in, "me at the beach", "a photo of the owner at the beach", "", false, ref)
	if err != nil {
		t.Fatalf("enqueuePhotoJob: %v", err)
	}
	// The reference bytes must be stored to the sidecar so the iGPU round
	// can stage it and generate with the reference model.
	if got, err := os.ReadFile(photo.RefPath(dir, id)); err != nil || !bytes.Equal(got, ref) {
		t.Fatalf("ref sidecar = %v (err %v), want the uploaded bytes", got, err)
	}
}

// TestParseScheduleBareBlock pins the leak from job
// chat-1796889014-fec6: the brain answered a lookup with the SCHEDULE
// fields and no header, and the daemon pasted "title: … / instructions: …"
// straight back at the owner. The bare form is a schedule attempt now —
// recognised, stripped, enqueued — and never posted as scaffolding.
func TestParseScheduleBareBlock(t *testing.T) {
	leaked := "title: SpaceX News\ninstructions: Use Brave search to look up today's SpaceX news.\n"
	block, found, malformed, stripped := parseSchedule(leaked)
	if !found || malformed {
		t.Fatalf("found=%v malformed=%v, want a well-formed bare block", found, malformed)
	}
	if block.Title != "SpaceX News" {
		t.Errorf("title = %q", block.Title)
	}
	if strings.TrimSpace(stripped) != "" {
		t.Errorf("the whole reply was the block, so nothing should be left visible: %q", stripped)
	}

	// Prose in front of a bare block stays visible; the block does not.
	vis, extra := applySchedule("Sure, I will get that for you.\ntitle: fix login\ninstructions: debug the auth flow\n",
		chat.Incoming{ChannelID: "c", MessageID: "m"})
	if !strings.Contains(vis, "Sure,") || strings.Contains(vis, "title:") {
		t.Errorf("visible = %q", vis)
	}
	if !strings.Contains(extra, "fix login") {
		t.Errorf("confirm should name the job: %q", extra)
	}
}

// TestParseScheduleLeavesProseAlone keeps the bare form from eating an
// ordinary reply: a line mentioning a title, without an instructions line,
// is not a schedule block.
func TestParseScheduleLeavesProseAlone(t *testing.T) {
	text := "The config key is:\ntitle: the window title\nand that is all it does.\n"
	if _, found, _, _ := parseSchedule(text); found {
		t.Fatalf("prose was read as a schedule block: %q", text)
	}
}

// TestNoTestTouchesRealStoreOrLog: with JARVIS_DATA_DIR and
// JARVIS_NOTES_DIR unset (as TestParseScheduleBareBlock ran), scheduling
// and logging must leave $HOME alone. On 2026-12-12 they did not, and
// every `go test ./...` on the box queued a real "fix login" job.
func TestNoTestTouchesRealStoreOrLog(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("JARVIS_DATA_DIR", "") // registers the restore
	t.Setenv("JARVIS_NOTES_DIR", "")
	os.Unsetenv("JARVIS_DATA_DIR")
	os.Unsetenv("JARVIS_NOTES_DIR")
	applySchedule("Sure.\ntitle: leak probe\ninstructions: nothing\n", chat.Incoming{ChannelID: "c", MessageID: "m"})
	logConversation(users.DefaultOwner, "leak probe", "ok")
	var hits []string
	filepath.Walk(home, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			hits = append(hits, p)
		}
		return nil
	})
	if len(hits) != 0 {
		t.Fatalf("test wrote into $HOME: %v", hits)
	}
}

// mu-5: a job enqueued from a user's bot carries that user as owner
// (docs/multi-user.md §2). An empty incoming owner enqueues with no owner
// on the spec; the store resolves it lazily to the default owner.
func TestEnqueueFromChatStampsOwner(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)
	t.Setenv("JARVIS_CONF", dir)

	in := chat.Incoming{ChannelID: "c1", MessageID: "m1", Owner: "alice", OwnerRole: "member"}
	id, err := enqueueFromChat(in, agentjob.ClassBuild, "alice's job", "body", chatJobPriority)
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
	if j.Owner != "alice" {
		t.Fatalf("owner = %q, want alice", j.Owner)
	}

	in2 := chat.Incoming{ChannelID: "c1", MessageID: "m2"}
	id2, err := enqueueFromChat(in2, agentjob.ClassBuild, "legacy job", "body", chatJobPriority)
	if err != nil {
		t.Fatal(err)
	}
	j2, err := s.Get(id2)
	if err != nil {
		t.Fatal(err)
	}
	if j2.Owner != "" && j2.Owner != users.DefaultOwner {
		t.Fatalf("owner = %q, want empty or the default owner", j2.Owner)
	}
}
