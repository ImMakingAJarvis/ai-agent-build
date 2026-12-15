package messageboard_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/msgboard"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planetask"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugins/messageboard"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// fakeBoard is the msgboard store test double: it records every append,
// release and leave, and fails on demand.
type fakeBoard struct {
	appends  map[string][]msgboard.Post
	released []string // "channel/job"
	left     []string // "channel/identity"
	failOn   string   // "append", "release" or "leave": fail the first matching call
}

func newFakeBoard() *fakeBoard {
	return &fakeBoard{appends: map[string][]msgboard.Post{}}
}

func (f *fakeBoard) Append(ch string, post msgboard.Post) (string, error) {
	if f.failOn == "append" {
		f.failOn = ""
		return "", errors.New("append failed")
	}
	if post.ID == "" {
		post.ID = "gen-1"
	}
	f.appends[ch] = append(f.appends[ch], post)
	return "1-1", nil
}

func (f *fakeBoard) Release(ch, job string) error {
	if f.failOn == "release" {
		f.failOn = ""
		return errors.New("release failed")
	}
	f.released = append(f.released, ch+"/"+job)
	return nil
}

func (f *fakeBoard) Leave(ch, identity string) error {
	if f.failOn == "leave" {
		f.failOn = ""
		return errors.New("leave failed")
	}
	f.left = append(f.left, ch+"/"+identity)
	return nil
}

// fakeEnv is the plugin.Env test double: it resolves values exactly as
// the host does, serves jobs from a map, and records the wake and Plane
// comment calls. Redis is nil — the tests inject the board directly.
type fakeEnv struct {
	values   plugin.Values
	jobs     map[string]agentjob.Job
	wakes    []wakeCall
	comments []commentCall
	log      *slog.Logger
}

type wakeCall struct {
	job, ref string
}

type commentCall struct {
	ref, text string
}

func newFakeEnv(stored map[string]any, jobs ...agentjob.Job) *fakeEnv {
	f := &fakeEnv{
		values: plugin.Resolve(messageboard.New().Manifest(), stored),
		jobs:   map[string]agentjob.Job{},
		log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	for _, j := range jobs {
		f.jobs[j.ID] = j
	}
	return f
}

func (f *fakeEnv) Values() plugin.Values { return f.values }

func (f *fakeEnv) Publish(context.Context, queue.Event) error { return nil }

func (f *fakeEnv) Enqueue(agentjob.Spec) (bool, error) { return false, nil }

func (f *fakeEnv) Job(id string) (agentjob.Job, error) {
	j, ok := f.jobs[id]
	if !ok {
		return agentjob.Job{}, fmt.Errorf("job %s not found", id)
	}
	return j, nil
}

func (f *fakeEnv) Wake(id, ref string) error {
	f.wakes = append(f.wakes, wakeCall{id, ref})
	return nil
}

func (f *fakeEnv) BoardComment(ref, text string) error {
	f.comments = append(f.comments, commentCall{ref, text})
	return nil
}

func (f *fakeEnv) Notify(context.Context, string) error { return nil }
func (f *fakeEnv) Redis() *redis.Client                 { return nil }
func (f *fakeEnv) Log() *slog.Logger                    { return f.log }

// eventDelivery builds one delivery: a queue.Event with the given
// routing key and data, in the wire format the host hands to Handle.
func eventDelivery(t *testing.T, routingKey string, ev queue.Event) plugin.Delivery {
	t.Helper()
	ev.Kind = kindOf(routingKey)
	if ev.Subject == "" {
		ev.Subject = subjectOf(routingKey)
	}
	if ev.State == "" {
		ev.State = stateOf(routingKey)
	}
	body, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	return plugin.Delivery{RoutingKey: routingKey, Body: body, MessageID: "test-1", Attempt: 1}
}

func kindOf(rk string) string {
	for i := 0; i < len(rk); i++ {
		if rk[i] == '.' {
			return rk[:i]
		}
	}
	return rk
}

func subjectOf(rk string) string {
	parts := split3(rk)
	return parts[1]
}

func stateOf(rk string) string {
	parts := split3(rk)
	return parts[2]
}

func split3(rk string) [3]string {
	var out [3]string
	i := 0
	start := 0
	for i < len(rk) && i < 2 {
		if rk[i] == '.' {
			out[i] = rk[start:i]
			start = i + 1
			i++
			continue
		}
		i++
	}
	out[len(out)-1] = rk[start:]
	return out
}

func handle(t *testing.T, p *messageboard.Plugin, d plugin.Delivery, env *fakeEnv) error {
	t.Helper()
	return p.Handle(context.Background(), d, env)
}

func job(id, title, branch, epic string, status string, waitOn ...string) agentjob.Job {
	return agentjob.Job{
		Spec:  agentjob.Spec{ID: id, Title: title, Branch: branch, Epic: epic, WaitOn: waitOn},
		State: agentjob.State{Status: status},
	}
}

func TestManifest(t *testing.T) {
	m := messageboard.New().Manifest()
	if err := plugin.ValidateManifest(m); err != nil {
		t.Fatalf("manifest does not validate: %v", err)
	}
	if m.ID != "message-board" {
		t.Errorf("id = %q, want message-board", m.ID)
	}
	if m.DefaultEnabled {
		t.Error("defaultEnabled = true, want false (switched on at the plg-19 live run)")
	}
	want := []string{"board.#", "agent.*.done", "agent.*.failed", "github.pull_request", "plane.*.update"}
	if len(m.Listens) != len(want) {
		t.Fatalf("listens = %v, want %v", m.Listens, want)
	}
	for i, w := range want {
		if m.Listens[i] != w {
			t.Errorf("listens[%d] = %q, want %q", i, m.Listens[i], w)
		}
	}
}

// TestQuestionAppendsAndMirrors: a question on a job's task channel is
// appended to the board and mirrored to the job's Plane item with the
// planetask.CommentPrefix and the "board · " echo marker.
func TestQuestionAppendsAndMirrors(t *testing.T) {
	env := newFakeEnv(nil, job("plg-3", "PLG-7 round three", "", "", agentjob.Running))
	st := newFakeBoard()
	p := pluginWithStore(st)

	d := eventDelivery(t, "board.task-plg-3.question", queue.Event{
		Data: map[string]any{
			"id":   "p1",
			"from": "brain",
			"job":  "plg-3",
			"text": "can I touch cmd/worker/?",
			"to":   "all",
		},
	})
	if err := handle(t, p, d, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	posts := st.appends["task-plg-3"]
	if len(posts) != 1 {
		t.Fatalf("appended %d posts to task-plg-3, want 1 (%v)", len(posts), st.appends)
	}
	got := posts[0]
	if got.ID != "p1" || got.From != "brain" || got.Kind != "question" || got.Text != "can I touch cmd/worker/?" || got.Job != "plg-3" {
		t.Errorf("appended post = %+v", got)
	}
	if len(env.comments) != 1 {
		t.Fatalf("comments = %v, want one", env.comments)
	}
	want := planetask.CommentPrefix + "board · brain (plg-3): can I touch cmd/worker/?"
	if env.comments[0].ref != "PLG-7" || env.comments[0].text != want {
		t.Errorf("comment = {%q, %q}, want {PLG-7, %q}", env.comments[0].ref, env.comments[0].text, want)
	}
}

// TestPlainPostNoMirror: a plain post appends but is not mirrored by
// default (mirror_kinds is question,answer,result).
func TestPlainPostNoMirror(t *testing.T) {
	env := newFakeEnv(nil, job("plg-3", "PLG-7 round three", "", "", agentjob.Running))
	st := newFakeBoard()
	p := pluginWithStore(st)

	d := eventDelivery(t, "board.task-plg-3.post", queue.Event{
		Data: map[string]any{"id": "p2", "from": "brain", "job": "plg-3", "text": "fyi"},
	})
	if err := handle(t, p, d, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(st.appends["task-plg-3"]) != 1 {
		t.Errorf("appends = %v, want one post", st.appends)
	}
	if len(env.comments) != 0 {
		t.Errorf("comments = %v, want none for a plain post", env.comments)
	}
}

// TestMirrorOffAndNoRef: mirror_to_plane=false suppresses the comment,
// and a job without a Plane ref (no Epic, no ref in the title) gets no
// comment even for a mirrored kind.
func TestMirrorOffAndNoRef(t *testing.T) {
	env := newFakeEnv(map[string]any{"mirror_to_plane": false},
		job("plg-3", "PLG-7 round three", "", "", agentjob.Running))
	st := newFakeBoard()
	p := pluginWithStore(st)
	d := eventDelivery(t, "board.task-plg-3.question", queue.Event{
		Data: map[string]any{"id": "p3", "from": "brain", "job": "plg-3", "text": "hi"},
	})
	if err := handle(t, p, d, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(env.comments) != 0 {
		t.Errorf("comments = %v, want none with mirror off", env.comments)
	}

	env2 := newFakeEnv(nil, job("plg-9", "no board ref here", "", "", agentjob.Running))
	st2 := newFakeBoard()
	p2 := pluginWithStore(st2)
	d2 := eventDelivery(t, "board.task-plg-9.question", queue.Event{
		Data: map[string]any{"id": "p4", "from": "brain", "job": "plg-9", "text": "hi"},
	})
	if err := handle(t, p2, d2, env2); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(env2.comments) != 0 {
		t.Errorf("comments = %v, want none without a Plane ref", env2.comments)
	}
}

// TestWakeWaitingAddressee: a post addressed to a job in status waiting
// whose wait list includes "board" wakes it with board:<post id>. Jobs
// waiting on something else, or not waiting at all, are not woken.
func TestWakeWaitingAddressee(t *testing.T) {
	waiting := job("plg-4", "waiting job", "", "", agentjob.Waiting, "board")
	otherWait := job("plg-6", "other wait", "", "", agentjob.Waiting, "img1")
	running := job("plg-7", "running job", "", "", agentjob.Running, "board")
	env := newFakeEnv(nil, waiting, otherWait, running)
	st := newFakeBoard()
	p := pluginWithStore(st)

	d := eventDelivery(t, "board.task-plg-4.post", queue.Event{
		Data: map[string]any{"id": "p5", "from": "nathan", "text": "answer this", "to": "plg-4"},
	})
	if err := handle(t, p, d, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(env.wakes) != 1 || env.wakes[0].job != "plg-4" || env.wakes[0].ref != "board:p5" {
		t.Errorf("wakes = %v, want [{plg-4 board:p5}]", env.wakes)
	}

	d2 := eventDelivery(t, "board.task-plg-6.post", queue.Event{
		Data: map[string]any{"id": "p6", "from": "nathan", "text": "x", "to": "plg-6"},
	})
	if err := handle(t, p, d2, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	d3 := eventDelivery(t, "board.task-plg-7.post", queue.Event{
		Data: map[string]any{"id": "p7", "from": "nathan", "text": "x", "to": "plg-7"},
	})
	if err := handle(t, p, d3, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(env.wakes) != 1 {
		t.Errorf("wakes = %v, want only plg-4 woken", env.wakes)
	}
}

// TestAgentEndReleasesClaims: agent.<job>.done and agent.<job>.failed
// both release the job's claims in its channels (task + epic) and leave
// those channels.
func TestAgentEndReleasesClaims(t *testing.T) {
	for _, state := range []string{agentjob.Done, agentjob.Failed} {
		j := job("plg-5", "PLG-9 the job", "", "", agentjob.Running)
		env := newFakeEnv(nil, j)
		st := newFakeBoard()
		p := pluginWithStore(st)

		d := eventDelivery(t, "agent.plg-5."+state, queue.Event{JobID: "plg-5"})
		if err := handle(t, p, d, env); err != nil {
			t.Fatalf("Handle %s: %v", state, err)
		}
		wantRelease := []string{"task-plg-5/plg-5", "epic-plg/plg-5"}
		if len(st.released) != len(wantRelease) {
			t.Fatalf("%s: released = %v, want %v", state, st.released, wantRelease)
		}
		for i, w := range wantRelease {
			if st.released[i] != w {
				t.Errorf("%s: released[%d] = %q, want %q", state, i, st.released[i], w)
			}
		}
		if len(st.left) != len(wantRelease) {
			t.Errorf("%s: left = %v, want the same channels", state, st.left)
		}
	}
}

// TestAgentEndSoloGroup: a job in a solo group (chat) is only in its
// task channel — no epic channel to release or leave.
func TestAgentEndSoloGroup(t *testing.T) {
	j := job("chat-1", "chat job", "", "chat", agentjob.Running)
	env := newFakeEnv(nil, j)
	st := newFakeBoard()
	p := pluginWithStore(st)

	d := eventDelivery(t, "agent.chat-1.done", queue.Event{JobID: "chat-1"})
	if err := handle(t, p, d, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(st.released) != 1 || st.released[0] != "task-chat-1/chat-1" {
		t.Errorf("released = %v, want only the task channel", st.released)
	}
}

// prBody is a minimal GitHub pull_request webhook payload.
func prBody(action, headRef string) []byte {
	body := fmt.Sprintf(`{"action":%q,"number":5,"pull_request":{"number":5,"title":"t","html_url":"u","head":{"ref":%q},"base":{"ref":"main"}}}`,
		action, headRef)
	return []byte(body)
}

// TestPullRequestClosedReleasesClaims: a closed PR releases the claims
// of the job whose Branch equals the head ref.
func TestPullRequestClosedReleasesClaims(t *testing.T) {
	j := job("plg-10", "PLG-11 pr job", "jarvis/plg-10-x", "", agentjob.Running)
	env := newFakeEnv(nil)
	st := newFakeBoard()
	p := pluginWithStore(st)
	p.ScanJobs = func() ([]agentjob.Job, error) { return []agentjob.Job{j}, nil }

	d := plugin.Delivery{
		RoutingKey: "github.pull_request",
		Body:       prBody("closed", "jarvis/plg-10-x"),
	}
	if err := handle(t, p, d, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(st.released) == 0 {
		t.Fatalf("released = %v, want the job's channels", st.released)
	}
	for _, r := range st.released {
		if r != "task-plg-10/plg-10" && r != "epic-plg/plg-10" {
			t.Errorf("released %q, want the job's channels", r)
		}
	}

	// An open PR releases nothing.
	st2 := newFakeBoard()
	p2 := pluginWithStore(st2)
	p2.ScanJobs = func() ([]agentjob.Job, error) { return []agentjob.Job{j}, nil }
	d2 := plugin.Delivery{RoutingKey: "github.pull_request", Body: prBody("opened", "jarvis/plg-10-x")}
	if err := handle(t, p2, d2, env); err != nil {
		t.Fatalf("Handle opened: %v", err)
	}
	if len(st2.released) != 0 {
		t.Errorf("released on open = %v, want none", st2.released)
	}
}

// planeUpdateDelivery builds a plane.<item>.update delivery carrying
// the planetask event's data (plus an optional author key).
func planeUpdateDelivery(t *testing.T, item string, data map[string]any) plugin.Delivery {
	t.Helper()
	ev := queue.Event{
		Kind:    "plane",
		Subject: item,
		State:   "update",
		Data:    data,
	}
	body, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal plane event: %v", err)
	}
	return plugin.Delivery{RoutingKey: "plane." + item + ".update", Body: body}
}

// TestPlaneUpdatePostsFromNathan: an update carrying both a comment
// text and an author for the job's epic item appends a post from
// nathan to the epic channel.
func TestPlaneUpdatePostsFromNathan(t *testing.T) {
	j := job("plg-12", "epic job", "", "PLG-12", agentjob.Running)
	env := newFakeEnv(nil)
	st := newFakeBoard()
	p := pluginWithStore(st)
	p.ScanJobs = func() ([]agentjob.Job, error) { return []agentjob.Job{j}, nil }

	d := planeUpdateDelivery(t, "PLG-12", map[string]any{
		"action":   "update",
		"item_id":  "PLG-12",
		"author":   "nathan-ui",
		"comments": []any{"any update on this?"},
	})
	if err := handle(t, p, d, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	posts := st.appends["epic-plg-12"]
	if len(posts) != 1 {
		t.Fatalf("appends = %v, want one post on epic-plg-12", st.appends)
	}
	got := posts[0]
	if got.From != "nathan" || got.Kind != "note" || got.Text != "any update on this?" || got.Job != "plg-12" {
		t.Errorf("appended post = %+v", got)
	}
}

// TestPlaneUpdateEchoGuard: an update whose text contains "board · " —
// our own mirror coming back — is dropped, with or without an author.
func TestPlaneUpdateEchoGuard(t *testing.T) {
	j := job("plg-12", "epic job", "", "PLG-12", agentjob.Running)
	for _, withAuthor := range []bool{true, false} {
		env := newFakeEnv(nil)
		st := newFakeBoard()
		p := pluginWithStore(st)
		p.ScanJobs = func() ([]agentjob.Job, error) { return []agentjob.Job{j}, nil }

		data := map[string]any{
			"action":   "update",
			"item_id":  "PLG-12",
			"comments": []any{planetask.CommentPrefix + "board · brain (plg-3): mirrored"},
		}
		if withAuthor {
			data["author"] = "plane-bridge"
		}
		d := planeUpdateDelivery(t, "PLG-12", data)
		if err := handle(t, p, d, env); err != nil {
			t.Fatalf("Handle (withAuthor=%v): %v", withAuthor, err)
		}
		if len(st.appends) != 0 {
			t.Errorf("withAuthor=%v: appends = %v, want the mirror dropped", withAuthor, st.appends)
		}
	}
}

// TestPlaneUpdateNoAuthorSkips: the production payload — planetask
// carries the comment text but no author — skips the reaction and logs
// instead of appending. This is the live path today (see the PR).
func TestPlaneUpdateNoAuthorSkips(t *testing.T) {
	j := job("plg-12", "epic job", "", "PLG-12", agentjob.Running)
	env := newFakeEnv(nil)
	st := newFakeBoard()
	p := pluginWithStore(st)
	p.ScanJobs = func() ([]agentjob.Job, error) { return []agentjob.Job{j}, nil }

	d := planeUpdateDelivery(t, "PLG-12", map[string]any{
		"action":   "update",
		"item_id":  "PLG-12",
		"comments": []any{"hello from the other side"},
	})
	if err := handle(t, p, d, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(st.appends) != 0 {
		t.Errorf("appends = %v, want none: planetask carries no author, reaction skipped", st.appends)
	}
}

// TestAgentEndUnknownJobStillReleases: an agent end for a job the env
// does not know still releases in the task channel its id names.
func TestAgentEndUnknownJobStillReleases(t *testing.T) {
	env := newFakeEnv(nil)
	st := newFakeBoard()
	p := pluginWithStore(st)

	d := eventDelivery(t, "agent.gone-1.done", queue.Event{JobID: "gone-1"})
	if err := handle(t, p, d, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	want := []string{"task-gone-1/gone-1", "epic-gone/gone-1"}
	if len(st.released) != len(want) {
		t.Fatalf("released = %v, want %v", st.released, want)
	}
	for i, w := range want {
		if st.released[i] != w {
			t.Errorf("released[%d] = %q, want %q", i, st.released[i], w)
		}
	}
}

// pluginWithStore returns a plugin whose board writer is st.
func pluginWithStore(st *fakeBoard) *messageboard.Plugin {
	p := messageboard.New()
	p.Store = st
	return p
}
