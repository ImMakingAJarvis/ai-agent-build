package planesync

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// fakePlane answers the one call this card makes — POST
// /work-items/ — and records every create's request body.
type fakePlane struct {
	mu      sync.Mutex
	created []map[string]any
	nextSeq int
}

func (f *fakePlane) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/work-items/") {
			http.NotFound(w, r)
			return
		}
		var raw map[string]any
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.nextSeq++
		seq := f.nextSeq
		f.created = append(f.created, raw)
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{
			"id":          fmt.Sprintf("wi-%d", seq),
			"name":        raw["name"],
			"parent":      raw["parent"],
			"sequence_id": seq,
		})
	})
}

// newTestSyncer builds a Syncer against a fake plane server and a map
// file in a temp dir.
func newTestSyncer(t *testing.T) (*Syncer, *fakePlane) {
	t.Helper()
	fake := &fakePlane{}
	srv := httptest.NewServer(fake.handler())
	t.Cleanup(srv.Close)
	c, err := plane.New(plane.Config{BaseURL: srv.URL, APIKey: "testkey", Workspace: "testws"})
	if err != nil {
		t.Fatalf("plane.New: %v", err)
	}
	return New(Config{
		Plane:    c,
		Project:  "proj-1",
		EpicItem: "epic-1",
		MapPath:  filepath.Join(t.TempDir(), "map.json"),
	}), fake
}

// submittedEvent builds a task.submitted loop event with a string-map
// payload, the shape the publishers send (runtime/api/write.go).
func submittedEvent(t *testing.T, jobID string, payload map[string]string) queue.LoopEvent {
	t.Helper()
	ev := queue.NewLoopEvent(queue.EvTaskSubmitted, jobID)
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		ev.Payload = b
	}
	return ev
}

func (f *fakePlane) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.created)
}

func (f *fakePlane) first() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.created) == 0 {
		return nil
	}
	return f.created[0]
}

func TestApplyTaskSubmittedCreatesItem(t *testing.T) {
	s, fake := newTestSyncer(t)

	ev := submittedEvent(t, "job-1", map[string]string{"title": "Do the thing", "summary": "because the card says so"})
	if err := s.Apply(ev); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if fake.count() != 1 {
		t.Fatalf("creates = %d, want 1", fake.count())
	}
	created := fake.first()
	if created["name"] != "Do the thing" {
		t.Errorf("name = %v, want %q", created["name"], "Do the thing")
	}
	if created["parent"] != "epic-1" {
		t.Errorf("parent = %v, want Config.EpicItem %q", created["parent"], "epic-1")
	}
	if created["description_html"] != "because the card says so" {
		t.Errorf("description_html = %v, want the payload summary", created["description_html"])
	}

	// The mapping is recorded in the map on disk, not only in memory.
	m, err := LoadMap(s.cfg.MapPath)
	if err != nil {
		t.Fatalf("LoadMap: %v", err)
	}
	if item, ok := m.Get("job-1"); !ok || item != "wi-1" {
		t.Errorf("map[\"job-1\"] = %q (ok=%v), want \"wi-1\"", item, ok)
	}

	// No title in the payload: the name falls back to "job <id>", and
	// a payload epic overrides Config.EpicItem.
	ev2 := submittedEvent(t, "job-2", map[string]string{"epic": "custom-epic"})
	if err := s.Apply(ev2); err != nil {
		t.Fatalf("Apply second: %v", err)
	}
	if fake.count() != 2 {
		t.Fatalf("creates = %d, want 2", fake.count())
	}
	fake.mu.Lock()
	second := fake.created[1]
	fake.mu.Unlock()
	if second["name"] != "job job-2" {
		t.Errorf("second name = %v, want %q", second["name"], "job job-2")
	}
	if second["parent"] != "custom-epic" {
		t.Errorf("second parent = %v, want %q", second["parent"], "custom-epic")
	}
}

func TestApplyDuplicateTaskSubmittedDoesNotCreateSecondItem(t *testing.T) {
	s, fake := newTestSyncer(t)

	ev := submittedEvent(t, "job-1", map[string]string{"title": "Do the thing"})
	if err := s.Apply(ev); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	// A re-queue publishes a fresh task.submitted for the same job.
	evDup := submittedEvent(t, "job-1", map[string]string{"title": "Do the thing"})
	if err := s.Apply(evDup); err != nil {
		t.Fatalf("Apply duplicate: %v", err)
	}
	if fake.count() != 1 {
		t.Errorf("creates = %d, want 1 (the duplicate must not create a second item)", fake.count())
	}
}

func TestApplyUnknownEventIsNoOp(t *testing.T) {
	s, fake := newTestSyncer(t)

	for _, typ := range []string{queue.EvTaskDone, queue.EvTaskReady, "frobnicate.whatever"} {
		ev := queue.NewLoopEvent(typ, "job-1")
		if err := s.Apply(ev); err != nil {
			t.Fatalf("Apply(%s): %v", typ, err)
		}
	}
	if fake.count() != 0 {
		t.Errorf("creates = %d, want 0 (no item for a job that was never submitted)", fake.count())
	}
}

func TestMapSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "map.json") // Save must create the dir
	in := &Map{
		Items:   map[string]string{"job-1": "wi-1", "job-2": "wi-2"},
		Applied: map[string][]string{"job-1": {"ev-1", "ev-2"}, "job-2": {"ev-3"}},
	}
	if err := in.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if st.Mode().Perm() != 0600 {
		t.Errorf("file mode = %o, want 0600", st.Mode().Perm())
	}
	got, err := LoadMap(path)
	if err != nil {
		t.Fatalf("LoadMap: %v", err)
	}
	if !reflect.DeepEqual(in, got) {
		t.Errorf("round trip = %+v, want %+v", got, in)
	}
}

func TestLoadMapMissingFileIsEmpty(t *testing.T) {
	m, err := LoadMap(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil {
		t.Fatalf("LoadMap: %v", err)
	}
	if len(m.Items) != 0 || len(m.Applied) != 0 {
		t.Errorf("missing file = %+v, want an empty map", m)
	}
}
