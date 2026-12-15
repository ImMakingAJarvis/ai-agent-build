package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/resources"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// loadResFixture reads the live-shaped resourced /state fixture.
func loadResFixture(t *testing.T) resources.State {
	t.Helper()
	b, err := os.ReadFile("testdata/resources-state.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var st resources.State
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	return st
}

// bucketByKind finds a bucket in a machine by its kind.
func bucketByKind(m ResMachine, kind string) (ResBucket, bool) {
	for _, b := range m.Buckets {
		if b.Kind == kind {
			return b, true
		}
	}
	return ResBucket{}, false
}

func sliceByLease(b ResBucket, id string) (ResSlice, bool) {
	for _, s := range b.Slices {
		if s.LeaseID == id {
			return s, true
		}
	}
	return ResSlice{}, false
}

func TestResourcesFixtureShape(t *testing.T) {
	st := loadResFixture(t)
	// One running local round, plus a non-local job that must be ignored.
	running := []agentjob.Job{
		{Spec: agentjob.Spec{ID: "job-brain", Title: "the round", Owner: "nathan"},
			State: agentjob.State{Status: agentjob.Running, RanWith: "local"}},
		{Spec: agentjob.Spec{ID: "job-loop", Title: "a loopd job", Owner: "nathan"},
			State: agentjob.State{Status: agentjob.Running, RanWith: "loop"}},
	}
	us := []users.User{{ID: "nathan", DisplayName: "Nathan", Role: "owner"}}
	gpu := &machineVRAM{UsedMB: 26000}

	view := buildResources(st, gpu, "qwen4-35b", running, us)

	if len(view.Machines) != 1 {
		t.Fatalf("want 1 machine, got %d", len(view.Machines))
	}
	home := view.Machines[0]
	if home.ID != "homeai" {
		t.Errorf("machine id = %q, want homeai", home.ID)
	}
	if len(home.Buckets) != 2 {
		t.Fatalf("want 2 buckets on homeai, got %d", len(home.Buckets))
	}

	// GPU bucket: vram kind, brain slice named with the model.
	gpub, ok := bucketByKind(home, "vram")
	if !ok {
		t.Fatal("no vram bucket on homeai")
	}
	if gpub.TotalMB != 24576 {
		t.Errorf("gpu total_mb = %d, want 24576", gpub.TotalMB)
	}
	if gpub.MeasuredMB != 26000 {
		t.Errorf("gpu measured_mb = %d, want 26000", gpub.MeasuredMB)
	}
	brain, ok := sliceByLease(gpub, "lease-brain")
	if !ok {
		t.Fatal("no brain slice in gpu bucket")
	}
	if brain.Kind != "brain" {
		t.Errorf("brain kind = %q, want brain", brain.Kind)
	}
	if brain.What != "Brain: qwen4-35b" {
		t.Errorf("brain what = %q, want %q", brain.What, "Brain: qwen4-35b")
	}
	if brain.MB != 24176 {
		t.Errorf("brain mb = %d, want 24176", brain.MB)
	}
	// The single running local job names the brain slice.
	if brain.JobID != "job-brain" || brain.JobTitle != "the round" {
		t.Errorf("brain job attribution = %q/%q, want job-brain/the round", brain.JobID, brain.JobTitle)
	}
	if brain.Owner != "nathan" || brain.OwnerName != "Nathan" {
		t.Errorf("brain owner = %q/%q, want nathan/Nathan", brain.Owner, brain.OwnerName)
	}

	// Untracked slice: measured 26000 - leased 24176 = 1824, above threshold.
	var untracked []ResSlice
	for _, s := range gpub.Slices {
		if s.Kind == "untracked" {
			untracked = append(untracked, s)
		}
	}
	if len(untracked) != 1 {
		t.Fatalf("want 1 untracked slice, got %d", len(untracked))
	}
	if untracked[0].MB != 1824 {
		t.Errorf("untracked mb = %d, want 1824", untracked[0].MB)
	}
	if untracked[0].What != "Not in the ledger" {
		t.Errorf("untracked what = %q, want %q", untracked[0].What, "Not in the ledger")
	}
	// Slices sorted MB largest first: brain (24176) before untracked (1824).
	if gpub.Slices[0].MB < gpub.Slices[len(gpub.Slices)-1].MB {
		t.Errorf("gpu slices not sorted MB-descending: %+v", gpub.Slices)
	}

	// Queued GPU workers land on the gpu bucket's queued.
	if len(gpub.Queued) != 2 {
		t.Fatalf("want 2 queued gpu slices, got %d", len(gpub.Queued))
	}

	// RAM bucket: one unified pool, echo/audio/bench slices present, alex resolved.
	ram, ok := bucketByKind(home, "unified")
	if !ok {
		t.Fatal("no unified ram bucket on homeai")
	}
	if ram.TotalMB != 131072 {
		t.Errorf("ram total_mb = %d, want 131072", ram.TotalMB)
	}
	for _, want := range []string{"cap-echo", "audio-transcribe-worker", "bench-worker"} {
		found := false
		for _, s := range ram.Slices {
			if s.What == want {
				found = true
			}
		}
		if !found {
			t.Errorf("ram bucket missing slice %q", want)
		}
	}
	alex, ok := sliceByLease(ram, "lease-alex")
	if !ok {
		t.Fatal("no alex slice in ram bucket")
	}
	if alex.Owner != "alex" {
		t.Errorf("alex owner = %q, want alex", alex.Owner)
	}
	if alex.OwnerName != "alex" {
		t.Errorf("alex owner_name = %q, want fallback alex", alex.OwnerName)
	}
}

// TestResourcesResourcedDown: an empty state yields homeai with no buckets
// (the handler then appends the "resourced down" error).
func TestResourcesResourcedDown(t *testing.T) {
	view := buildResources(resources.State{}, &machineVRAM{UsedMB: 1000}, "", nil, nil)
	if len(view.Machines) != 1 {
		t.Fatalf("want 1 machine, got %d", len(view.Machines))
	}
	if len(view.Machines[0].Buckets) != 0 {
		t.Errorf("want 0 buckets with empty state, got %d", len(view.Machines[0].Buckets))
	}
}

// TestResourcesHistoryTwoPoints (uix-10): a fake Prometheus answering with
// two samples makes GET /api/resources/history return those two points;
// total_mb comes from the fake resourced /state's gpu device.
func TestResourcesHistoryTwoPoints(t *testing.T) {
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query_range" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if got := q.Get("query"); got != "nvidia_gpu_mem_used_mb" {
			t.Errorf("query = %q, want nvidia_gpu_mem_used_mb", got)
		}
		if got := q.Get("step"); got != "60" {
			t.Errorf("step = %q, want 60", got)
		}
		start, _ := parseUnix(q.Get("start"))
		end, _ := parseUnix(q.Get("end"))
		if end-start != 3600 {
			t.Errorf("range = %d s, want 3600", end-start)
		}
		w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"gpu":"0"},"values":[["1734217200","22000.4"],["1734217260","22600"]]}]}}`))
	}))
	defer prom.Close()
	res := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/state" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"devices":[{"name":"gpu","present":true,"vram_total_mb":24576},{"name":"cpu","ram_total_mb":131072}]}`))
	}))
	defer res.Close()

	s := &Server{prometheusURL: prom.URL, resourcedURL: res.URL, httpClient: &http.Client{}}
	rec := httptest.NewRecorder()
	s.handleResourcesHistory(rec, httptest.NewRequest("GET", "/api/resources/history?device=gpu", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var h ResourcesHistory
	if err := json.Unmarshal(rec.Body.Bytes(), &h); err != nil {
		t.Fatalf("decode body: %v (%s)", err, rec.Body.String())
	}
	if len(h.Points) != 2 {
		t.Fatalf("points = %d, want 2 (%v)", len(h.Points), h.Points)
	}
	if h.Points[0][0] != 1734217200 || h.Points[0][1] != 22000 {
		t.Errorf("point 0 = %v, want [1734217200 22000]", h.Points[0])
	}
	if h.Points[1][0] != 1734217260 || h.Points[1][1] != 22600 {
		t.Errorf("point 1 = %v, want [1734217260 22600]", h.Points[1])
	}
	if h.TotalMB != 24576 {
		t.Errorf("total_mb = %d, want 24576 (from /state)", h.TotalMB)
	}
}

// TestResourcesHistoryPrometheusDown (uix-10): an unreachable Prometheus is
// 502 with {"error":"prometheus down"}, not an empty 200.
func TestResourcesHistoryPrometheusDown(t *testing.T) {
	s := &Server{prometheusURL: "http://127.0.0.1:1", resourcedURL: "http://127.0.0.1:1", httpClient: &http.Client{}}
	rec := httptest.NewRecorder()
	s.handleResourcesHistory(rec, httptest.NewRequest("GET", "/api/resources/history?device=gpu", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v (%s)", err, rec.Body.String())
	}
	if body["error"] != "prometheus down" {
		t.Errorf("error = %q, want \"prometheus down\"", body["error"])
	}
}

// parseUnix reads a unix-seconds query parameter for the range assertions.
func parseUnix(s string) (int64, error) {
	return strconv.ParseInt(s, 10, 64)
}

// TestResourcesNoModel: with no brain model the brain slice says just "Brain".
func TestResourcesNoModel(t *testing.T) {
	st := loadResFixture(t)
	view := buildResources(st, nil, "", nil, nil)
	gpub, _ := bucketByKind(view.Machines[0], "vram")
	brain, _ := sliceByLease(gpub, "lease-brain")
	if brain.What != "Brain" {
		t.Errorf("brain what = %q, want Brain", brain.What)
	}
	// No measured reading (gpu nil) → no untracked slice.
	for _, s := range gpub.Slices {
		if s.Kind == "untracked" {
			t.Errorf("unexpected untracked slice with nil gpu probe")
		}
	}
}