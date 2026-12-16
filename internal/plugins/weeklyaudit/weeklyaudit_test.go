package weeklyaudit

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/sched"
)

// fakeEnv is a plugin.Env over a real agentjob.Store: Enqueue is the
// store's Ingest, so the idempotency the plugin relies on (a redelivery
// finds the job already enqueued) is the real behaviour, not a stub's.
type fakeEnv struct {
	values   plugin.Values
	store    *agentjob.Store
	log      *slog.Logger
	enqueued []agentjob.Spec
	added    []bool
}

func newFakeEnv(t *testing.T, stored map[string]any) *fakeEnv {
	t.Helper()
	store, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return &fakeEnv{
		values: plugin.Resolve(Plugin{}.Manifest(), stored),
		store:  store,
		log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func (f *fakeEnv) Values() plugin.Values { return f.values }
func (f *fakeEnv) Log() *slog.Logger     { return f.log }
func (f *fakeEnv) Redis() *redis.Client  { return nil }

func (f *fakeEnv) Enqueue(sp agentjob.Spec) (bool, error) {
	f.enqueued = append(f.enqueued, sp)
	added, err := f.store.Ingest(sp)
	f.added = append(f.added, added)
	return added, err
}

func (f *fakeEnv) Publish(context.Context, queue.Event) error { return nil }
func (f *fakeEnv) Job(string) (agentjob.Job, error)           { return agentjob.Job{}, nil }
func (f *fakeEnv) Wake(string, string) error                  { return nil }
func (f *fakeEnv) BoardComment(string, string) error          { return nil }
func (f *fakeEnv) Notify(context.Context, string) error       { return nil }

var _ plugin.Env = (*fakeEnv)(nil)

// tickBody marshals one sched.weekly tick event at the given instant.
func tickBody(t *testing.T, at time.Time) []byte {
	t.Helper()
	e := queue.Event{Kind: queue.SchedKind, Subject: string(sched.Weekly), State: sched.State, At: at}
	body, err := json.Marshal(e)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	return body
}

// TestJobIDFormatFixedDate: the moved auditJobSpec keeps its id format —
// audit-weekly-<anchor-day date of the tick's week>. 2026-11-15 03:00 UTC
// is Sunday 2026-11-14 in America/Los_Angeles, so with anchor Monday the
// week key is 2026-11-09. Asserted against the same local conversion the
// code uses, so the test is zone-independent.
func TestJobIDFormatFixedDate(t *testing.T) {
	at := time.Date(2026, 11, 15, 3, 0, 0, 0, time.UTC)
	anchor := time.Monday
	sp := auditJobSpec(at, anchor)

	wantWeekKey := sched.WeekKey(at.In(time.Local), anchor)
	if sp.ID != "audit-weekly-"+wantWeekKey {
		t.Errorf("ID = %q, want audit-weekly-%s", sp.ID, wantWeekKey)
	}
	if !strings.HasPrefix(sp.ID, "audit-weekly-") {
		t.Errorf("ID %q does not carry the audit-weekly- prefix", sp.ID)
	}
	if filepath.Base(sp.ID) != sp.ID {
		t.Errorf("ID %q is not a single path component", sp.ID)
	}
	if !strings.Contains(sp.Title, wantWeekKey) {
		t.Errorf("Title %q does not name the week %s", sp.Title, wantWeekKey)
	}
}

// TestHandleIdempotentSkipOnRedelivery: the first delivery of a week's
// tick enqueues (added=true); a redelivery of the same tick is a no-op
// that returns nil — the store reports added=false and the plugin must
// not error (the host would otherwise burn attempts on a duplicate).
func TestHandleIdempotentSkipOnRedelivery(t *testing.T) {
	env := newFakeEnv(t, nil)
	body := tickBody(t, time.Date(2026, 11, 15, 3, 0, 0, 0, time.UTC))

	if err := (Plugin{}).Handle(context.Background(), plugin.Delivery{Body: body}, env); err != nil {
		t.Fatalf("first Handle: %v", err)
	}
	if len(env.enqueued) != 1 || !env.added[0] {
		t.Fatalf("first delivery: enqueued=%d added=%v, want 1/true", len(env.enqueued), env.added)
	}

	if err := (Plugin{}).Handle(context.Background(), plugin.Delivery{Body: body}, env); err != nil {
		t.Fatalf("second Handle: %v", err)
	}
	if len(env.added) != 2 || env.added[1] {
		t.Errorf("redelivery: added=%v, want false (skip)", env.added)
	}
	// Exactly one job on disk for the week.
	jobs, err := env.store.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(jobs) != 1 {
		t.Errorf("store holds %d jobs, want 1 (redelivery must not double-book)", len(jobs))
	}
}

// TestAnchorEnumValidation: the anchor field is an enum of weekday
// names; plugin.ValidateValues accepts a listed weekday and rejects
// anything else, so a bad stored value never reaches Handle.
func TestAnchorEnumValidation(t *testing.T) {
	m := Plugin{}.Manifest()
	anchor := plugin.Field{}
	for _, f := range m.Settings {
		if f.Key == "anchor" {
			anchor = f
		}
	}
	if anchor.Type != plugin.TypeEnum {
		t.Fatalf("anchor type = %q, want enum", anchor.Type)
	}
	if anchor.Default != "monday" {
		t.Errorf("anchor default = %v, want monday (the day cmd/sched-audit uses)", anchor.Default)
	}
	if err := plugin.ValidateValues(m.Settings, map[string]any{"anchor": "wednesday"}, nil); err != nil {
		t.Errorf("ValidateValues(wednesday): %v", err)
	}
	if err := plugin.ValidateValues(m.Settings, map[string]any{"anchor": "sundayday"}, nil); err == nil {
		t.Error("ValidateValues(sundayday) = nil, want an error")
	}
	// Every option must parse through the same weekday parser Handle uses.
	for _, opt := range anchor.Options {
		if _, err := sched.AnchorWeekday(opt); err != nil {
			t.Errorf("option %q does not parse: %v", opt, err)
		}
	}
}

// TestEnqueuedSpecMatchesAuditJobSpec: what Handle enqueues for a tick
// is exactly the moved auditJobSpec's output — same id, title, class,
// driver, priority, source and instructions.
func TestEnqueuedSpecMatchesAuditJobSpec(t *testing.T) {
	env := newFakeEnv(t, nil)
	at := time.Date(2026, 11, 15, 3, 0, 0, 0, time.UTC)
	body := tickBody(t, at)

	if err := (Plugin{}).Handle(context.Background(), plugin.Delivery{Body: body}, env); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(env.enqueued) != 1 {
		t.Fatalf("enqueued %d specs, want 1", len(env.enqueued))
	}
	want := auditJobSpec(at, time.Monday)
	got := env.enqueued[0]
	if !reflect.DeepEqual(got, want) {
		t.Errorf("enqueued spec != auditJobSpec:\n got %+v\nwant %+v", got, want)
	}
	if got.Class != agentjob.ClassBackground || got.Driver != "local" {
		t.Errorf("class/driver = %q/%q, want background/local", got.Class, got.Driver)
	}
	if got.Source != "sched-audit" {
		t.Errorf("source = %q, want sched-audit (the moved spec is unchanged)", got.Source)
	}
}

// TestHandleRejectsForeignAndMalformed: the moved handleTick rules
// survive the move — an event of another kind and a malformed body are
// errors (the host dead-letters them), and an anchor setting Handle
// cannot parse is an error too.
func TestHandleRejectsForeignAndMalformed(t *testing.T) {
	env := newFakeEnv(t, nil)
	ctx := context.Background()

	foreign, _ := json.Marshal(queue.Event{Kind: queue.JobKind, Subject: "background", State: "done", At: time.Now().UTC()})
	if err := (Plugin{}).Handle(ctx, plugin.Delivery{Body: foreign}, env); err == nil {
		t.Error("Handle(job.* event) = nil, want an error")
	}
	if err := (Plugin{}).Handle(ctx, plugin.Delivery{Body: []byte("not json")}, env); err == nil {
		t.Error("Handle(malformed) = nil, want an error")
	}
	bad := newFakeEnv(t, map[string]any{"anchor": "funday"})
	if err := (Plugin{}).Handle(ctx, plugin.Delivery{Body: tickBody(t, time.Now().UTC())}, bad); err == nil {
		t.Error("Handle(anchor=funday) = nil, want an error")
	}
	if len(env.enqueued) != 0 {
		t.Errorf("rejected deliveries enqueued %d specs, want 0", len(env.enqueued))
	}
}

// TestManifestValid: the declaration passes the plg-1 rules — kebab id,
// one well-formed listen pattern, the anchor enum with its default
// inside Options, enabled by default, concurrency 1.
func TestManifestValid(t *testing.T) {
	m := Plugin{}.Manifest()
	if err := plugin.ValidateManifest(m); err != nil {
		t.Fatalf("ValidateManifest: %v", err)
	}
	if m.ID != "weekly-audit" {
		t.Errorf("ID = %q, want weekly-audit", m.ID)
	}
	if len(m.Listens) != 1 || m.Listens[0] != "sched.weekly.tick" {
		t.Errorf("Listens = %v, want [sched.weekly.tick]", m.Listens)
	}
	if !m.DefaultEnabled {
		t.Error("DefaultEnabled = false, want true (it runs today)")
	}
	if m.Concurrency != 1 {
		t.Errorf("Concurrency = %d, want 1", m.Concurrency)
	}
}
