// Internal test (same package): the fixture table injects the settle
// filter and settler doubles through the plugin's unexported fields.
package reviewsettle

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/githubevent"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewmerge"
)

// fakeSettler is the Settler test double: it records every PR number
// Settle was called with and answers with a canned outcome or error.
type fakeSettler struct {
	calls []int
	out   reviewmerge.Outcome
	err   error
}

func (f *fakeSettler) Settle(pr int) (reviewmerge.Outcome, error) {
	f.calls = append(f.calls, pr)
	return f.out, f.err
}

// countingFilter wraps the real reviewmerge.ShouldSettle and records the
// events it was asked about, so a case asserts both how many times the
// filter ran and what it was given.
type countingFilter struct {
	asked []reviewmerge.Event
}

func (f *countingFilter) apply(e reviewmerge.Event) bool {
	f.asked = append(f.asked, e)
	return reviewmerge.ShouldSettle(e)
}

// fakeEnv is the plugin.Env test double; only Log is used by Handle.
type fakeEnv struct{}

func (fakeEnv) Values() plugin.Values                      { return nil }
func (fakeEnv) Publish(context.Context, queue.Event) error { return nil }
func (fakeEnv) Enqueue(agentjob.Spec) (bool, error)        { return false, nil }
func (fakeEnv) Job(string) (agentjob.Job, error)           { return agentjob.Job{}, nil }
func (fakeEnv) Wake(string, string) error                  { return nil }
func (fakeEnv) BoardComment(string, string) error          { return nil }
func (fakeEnv) Notify(context.Context, string) error       { return nil }
func (fakeEnv) Redis() *redis.Client                       { return nil }
func (fakeEnv) Log() *slog.Logger                          { return slog.New(slog.NewTextHandler(discard{}, nil)) }

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// prPayload builds a minimal GitHub pull_request webhook body for the
// fixture table — the shape internal/githubevent.Parse reads.
func prPayload(action string, number int, merged, draft bool, baseRef string) []byte {
	body, err := json.Marshal(map[string]any{
		"action": action,
		"number": number,
		"pull_request": map[string]any{
			"number": number,
			"title":  "fixture",
			"draft":  draft,
			"merged": merged,
			"user":   map[string]any{"login": "author"},
			"head": map[string]any{
				"ref": "feature", "sha": "abc123",
				"repo": map[string]any{"full_name": "ImMakingAJarvis/ai-agent-build"},
			},
			"base": map[string]any{
				"ref":  baseRef,
				"repo": map[string]any{"full_name": "ImMakingAJarvis/ai-agent-build"},
			},
		},
	})
	if err != nil {
		panic(err)
	}
	return body
}

// labeledPayload is prPayload plus the one label a "labeled" action adds.
func labeledPayload(action string, number int, label string) []byte {
	var m map[string]any
	if err := json.Unmarshal(prPayload(action, number, false, false, "main"), &m); err != nil {
		panic(err)
	}
	m["label"] = map[string]any{"name": label}
	out, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return out
}

// pushPayload is a non-PR webhook body: a valid JSON payload with no
// pull_request object (github-bridge only publishes PR events onto the
// plugin's queue, but a stray one must not be swallowed).
var pushPayload = []byte(`{"ref":"refs/heads/main","repository":{"full_name":"ImMakingAJarvis/ai-agent-build"}}`)

func TestManifest(t *testing.T) {
	m := New().Manifest()
	if err := plugin.ValidateManifest(m); err != nil {
		t.Fatalf("manifest does not validate: %v", err)
	}
	if m.ID != "review-settle" {
		t.Errorf("id = %q, want review-settle", m.ID)
	}
	if len(m.Listens) != 1 || m.Listens[0] != "github.pull_request" {
		t.Errorf("listens = %v, want [github.pull_request]", m.Listens)
	}
	if !m.DefaultEnabled {
		t.Error("defaultEnabled = false, want true (the behaviour runs today)")
	}
	if m.Concurrency != 1 {
		t.Errorf("concurrency = %d, want 1", m.Concurrency)
	}
	if len(m.Settings) != 0 {
		t.Errorf("settings = %v, want none (the old listener had no allow-list)", m.Settings)
	}
}

func TestHandleFixtures(t *testing.T) {
	cases := []struct {
		name       string
		routingKey string
		body       []byte
		wantErr    bool // Handle must return an error (host retries)
		wantSettle []int
	}{
		{
			name: "opened does not settle", routingKey: githubevent.KeyPullRequest,
			body: prPayload("opened", 42, false, false, "main"),
		},
		{
			name: "synchronize does not settle", routingKey: githubevent.KeyPullRequest,
			body: prPayload("synchronize", 42, false, false, "main"),
		},
		{
			name: "closed unmerged does not settle", routingKey: githubevent.KeyPullRequest,
			body: prPayload("closed", 42, false, false, "main"),
		},
		{
			name: "labeled does not settle", routingKey: githubevent.KeyPullRequest,
			body: labeledPayload("labeled", 42, "review:sonnet"),
		},
		{
			name: "draft does not settle", routingKey: githubevent.KeyPullRequest,
			body: prPayload("opened", 42, false, true, "main"),
		},
		{
			name: "merged into a non-main base does not settle", routingKey: githubevent.KeyPullRequest,
			body: prPayload("closed", 42, true, false, "release"),
		},
		{
			name: "merged into main settles", routingKey: githubevent.KeyPullRequest,
			body:       prPayload("closed", 42, true, false, "main"),
			wantSettle: []int{42},
		},
		{
			name:       "merged into main with a different PR number settles that number",
			routingKey: githubevent.KeyPullRequest,
			body:       prPayload("closed", 7, true, false, "main"),
			wantSettle: []int{7},
		},
		{
			name: "non-PR payload is an error, not swallowed", routingKey: githubevent.KeyPullRequest,
			body:    pushPayload,
			wantErr: true,
		},
		{
			name: "malformed body is an error, not swallowed", routingKey: githubevent.KeyPullRequest,
			body:    []byte(`{"action":`),
			wantErr: true,
		},
		{
			name: "routing key outside the family is an error", routingKey: "github.push",
			body:    prPayload("closed", 42, true, false, "main"),
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			filter := &countingFilter{}
			settle := &fakeSettler{out: reviewmerge.Outcome{RecordSettled: true}}
			p := New()
			p.filter = filter.apply
			p.settle = settle

			err := p.Handle(context.Background(), plugin.Delivery{
				RoutingKey: tc.routingKey,
				Body:       tc.body,
				MessageID:  "test-1",
				Attempt:    1,
			}, fakeEnv{})

			if tc.wantErr {
				if err == nil {
					t.Fatal("Handle = nil, want an error for the host to retry")
				}
				if len(filter.asked) != 0 || len(settle.calls) != 0 {
					t.Errorf("unparseable event reached the filter (%d) or settler (%d)", len(filter.asked), len(settle.calls))
				}
				return
			}
			if err != nil {
				t.Fatalf("Handle = %v, want nil", err)
			}
			// The filter ran exactly once per parseable delivery, on the
			// event converted from the parsed PR.
			if len(filter.asked) != 1 {
				t.Fatalf("filter called %d times, want 1", len(filter.asked))
			}
			if len(settle.calls) != len(tc.wantSettle) {
				t.Fatalf("Settle called %d times (%v), want %v", len(settle.calls), settle.calls, tc.wantSettle)
			}
			for i, want := range tc.wantSettle {
				if settle.calls[i] != want {
					t.Errorf("Settle call %d = %d, want %d", i, settle.calls[i], want)
				}
			}
		})
	}
}

func TestHandleFilterSeesConvertedEvent(t *testing.T) {
	// The event handed to the filter must carry the parsed PR's action,
	// number, merged flag and base ref — ShouldSettle reads those.
	var got reviewmerge.Event
	p := New()
	p.filter = func(e reviewmerge.Event) bool { got = e; return false }
	p.settle = &fakeSettler{}
	err := p.Handle(context.Background(), plugin.Delivery{
		RoutingKey: githubevent.KeyPullRequest,
		Body:       prPayload("closed", 99, true, false, "main"),
	}, fakeEnv{})
	if err != nil {
		t.Fatalf("Handle = %v, want nil", err)
	}
	if got.Action != "closed" || got.Number != 99 || !got.PullRequest.Merged || got.PullRequest.Base.Ref != "main" {
		t.Errorf("filter got %+v, want closed/99/merged/main", got)
	}
}

func TestHandleSettleErrorReturnedForRetry(t *testing.T) {
	p := New()
	p.settle = &fakeSettler{err: errors.New("store is read-only")}
	err := p.Handle(context.Background(), plugin.Delivery{
		RoutingKey: githubevent.KeyPullRequest,
		Body:       prPayload("closed", 5, true, false, "main"),
	}, fakeEnv{})
	if err == nil {
		t.Fatal("Handle = nil, want the settle error for the host to retry")
	}
}

func TestHandleDefaultSettlerSettlesAgainstEmptyStore(t *testing.T) {
	// No injected settler: the default one is built from the data dirs
	// (JARVIS_DATA_DIR keeps it inside the temp dir) and a merged PR with
	// no review record and no parked job settles nothing and is not an
	// error — the plan's "no review record, skip" case.
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	p := New()
	err := p.Handle(context.Background(), plugin.Delivery{
		RoutingKey: githubevent.KeyPullRequest,
		Body:       prPayload("closed", 1234, true, false, "main"),
	}, fakeEnv{})
	if err != nil {
		t.Fatalf("Handle = %v, want nil", err)
	}
	if p.settle == nil {
		t.Error("default settler was not built")
	}
}
