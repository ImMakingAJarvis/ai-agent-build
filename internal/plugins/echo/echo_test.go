package echo_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugins/echo"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// fakeEnv is the plugin.Env test double: it resolves values from the
// stored settings exactly as the host does and records what was
// published. Everything else is inert.
type fakeEnv struct {
	values    plugin.Values
	published []queue.Event
}

func (f *fakeEnv) Values() plugin.Values { return f.values }

func (f *fakeEnv) Publish(_ context.Context, e queue.Event) error {
	f.published = append(f.published, e)
	return nil
}

func (f *fakeEnv) Enqueue(agentjob.Spec) (bool, error)  { return false, nil }
func (f *fakeEnv) Job(string) (agentjob.Job, error)     { return agentjob.Job{}, nil }
func (f *fakeEnv) Wake(string, string) error            { return nil }
func (f *fakeEnv) BoardComment(string, string) error    { return nil }
func (f *fakeEnv) Notify(context.Context, string) error { return nil }
func (f *fakeEnv) Redis() *redis.Client                 { return nil }
func (f *fakeEnv) Log() *slog.Logger {
	return slog.New(slog.NewTextHandler(testWriter{}, nil))
}

type testWriter struct{}

func (testWriter) Write(p []byte) (int, error) { return len(p), nil }

// delivery builds one plugin.echo.ping delivery carrying the ping's
// data, in the wire format the host hands to Handle.
func delivery(t *testing.T, data map[string]any) plugin.Delivery {
	t.Helper()
	body, err := json.Marshal(queue.PluginEvent(echo.ID, "ping", data))
	if err != nil {
		t.Fatalf("marshal ping: %v", err)
	}
	return plugin.Delivery{
		RoutingKey: "plugin.echo.ping",
		Body:       body,
		MessageID:  "test-1",
		Attempt:    1,
	}
}

func TestManifest(t *testing.T) {
	m := echo.New().Manifest()
	if err := plugin.ValidateManifest(m); err != nil {
		t.Fatalf("manifest does not validate: %v", err)
	}
	if m.ID != "echo" {
		t.Errorf("id = %q, want echo", m.ID)
	}
	if len(m.Listens) != 1 || m.Listens[0] != "plugin.echo.ping" {
		t.Errorf("listens = %v, want [plugin.echo.ping]", m.Listens)
	}
	if !m.DefaultEnabled {
		t.Error("defaultEnabled = false, want true")
	}
	if m.Concurrency != 1 {
		t.Errorf("concurrency = %d, want 1", m.Concurrency)
	}
	if m.Timeout != 30*time.Second {
		t.Errorf("timeout = %s, want 30s", m.Timeout)
	}
	if len(m.Settings) != 1 {
		t.Fatalf("settings = %d fields, want 1", len(m.Settings))
	}
	f := m.Settings[0]
	if f.Key != "prefix" || f.Type != plugin.TypeString || f.Default != "pong" {
		t.Errorf("field = %+v, want prefix string default pong", f)
	}
}

func TestHandleDefaultPrefix(t *testing.T) {
	// No stored values: the resolved prefix is the manifest default.
	env := &fakeEnv{values: plugin.Resolve(echo.New().Manifest(), nil)}
	d := delivery(t, map[string]any{"id": "plg6"})

	if err := (echo.New()).Handle(context.Background(), d, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(env.published) != 1 {
		t.Fatalf("published %d events, want 1", len(env.published))
	}
	got := env.published[0]
	if got.Kind != queue.PluginKind {
		t.Errorf("kind = %q, want %q", got.Kind, queue.PluginKind)
	}
	if got.Subject != "echo" {
		t.Errorf("subject = %q, want echo", got.Subject)
	}
	if rk := got.RoutingKey(); rk != "plugin.echo.pong" {
		t.Errorf("routing key = %q, want plugin.echo.pong", rk)
	}
	if got.Data["prefix"] != "pong" {
		t.Errorf("prefix = %v, want pong", got.Data["prefix"])
	}
	if got.Data["ping_id"] != "plg6" {
		t.Errorf("ping_id = %v, want plg6", got.Data["ping_id"])
	}
}

func TestHandleConfiguredPrefix(t *testing.T) {
	// Stored values win over the default.
	env := &fakeEnv{values: plugin.Resolve(echo.New().Manifest(), map[string]any{"prefix": "plg7"})}
	d := delivery(t, map[string]any{"id": "x1"})

	if err := (echo.New()).Handle(context.Background(), d, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(env.published) != 1 {
		t.Fatalf("published %d events, want 1", len(env.published))
	}
	if got := env.published[0].Data["prefix"]; got != "plg7" {
		t.Errorf("prefix = %v, want plg7", got)
	}
}

func TestHandleBadBodyIsAnError(t *testing.T) {
	env := &fakeEnv{values: plugin.Resolve(echo.New().Manifest(), nil)}
	d := plugin.Delivery{RoutingKey: "plugin.echo.ping", Body: []byte("not json")}
	if err := (echo.New()).Handle(context.Background(), d, env); err == nil {
		t.Error("Handle with a non-event body returned nil, want an error")
	}
	if len(env.published) != 0 {
		t.Errorf("published %d events for a bad body, want 0", len(env.published))
	}
}
