package dashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/resources"
)

// writeTempFile writes content to a file under dir and returns its path.
func writeTempFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

// hubServer is the all-in-one fake: resourced /state, the box engine /slots,
// the nvidia exporter /metrics and loopd's /v1/overview on one server, the
// way TestNamedProbes does it. state/slots/overview are raw bodies; a body
// of "" answers 500 (the resourced-down fixture), metrics "" omits the
// samples.
func hubServer(t *testing.T, state, slots, overview, metrics string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/state":
			if state == "" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Write([]byte(state))
		case "/slots":
			if slots == "" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Write([]byte(slots))
		case "/metrics":
			w.Write([]byte(metrics))
		case "/v1/overview":
			w.Write([]byte(overview))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

const happySlots = `[
 {"id":0,"is_processing":false,"id_task":0,"n_ctx":262144,"n_prompt_tokens":0},
 {"id":1,"is_processing":true,"id_task":42,"n_ctx":262144,"n_prompt_tokens":1024},
 {"id":2,"is_processing":true,"id_task":43,"n_ctx":262144,"n_prompt_tokens":2048},
 {"id":3,"is_processing":false,"id_task":0,"n_ctx":262144,"n_prompt_tokens":512}]`

// TestGatherMachinesHappyPath: every probe answers. The box node renders
// with its slots (lease holder, warm holder, busy holder, idle), the remote
// devices render as laptops (one up, one away), the leases table decodes and
// sorts, and Errors is empty.
func TestGatherMachinesHappyPath(t *testing.T) {
	dir := t.TempDir()
	recent := time.Now().UTC().Add(-10 * time.Second).Format(time.RFC3339)
	stale := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339)
	state := `{
	  "devices":[
	    {"name":"gpu","present":true,"vram_total_mb":24576,"ram_total_mb":0},
	    {"name":"cpu","present":true,"ram_total_mb":131072},
	    {"name":"igpu","present":true},
	    {"name":"remote:mac-m1","present":true,"ram_total_mb":65536,"last_report":"` + recent + `"},
	    {"name":"remote:mac-old","present":true,"ram_total_mb":32768,"last_report":"` + stale + `"}],
	  "leases":[
	    {"id":"l1","holder":"hermes-chat","device":"gpu","vram_mb":2048,"since":"2026-12-20T19:55:00Z","slot":1,"kind":"chat","link":"http://111.1.2.27:8100/c"},
	    {"id":"l2","holder":"brain","device":"gpu","vram_mb":17600,"since":"2026-12-20T12:00:00Z","kind":"brain"},
	    {"id":"l3","holder":"voice-hermes","device":"remote:mac-m1","vram_mb":4096,"since":"2026-12-20T20:00:00Z","kind":"voice"}],
	  "queued":[
	    {"id":"q1","holder":"photo-batch","device":"gpu","vram_mb":12000,"queued_at":"2026-12-20T20:01:00Z"}],
	  "stream_active":false}`
	hub := hubServer(t, state, happySlots, `{"slots":[{"slot":0,"job":"job-abc"}]}`,
		"nvidia_gpu_mem_used_mb {gpu=\"0\"} 22600\nnvidia_gpu_mem_total_mb {gpu=\"0\"} 24576\nnvidia_gpu_power_w {gpu=\"0\"} 87.5\n")
	runtimeYAML := writeTempFile(t, dir, "runtime.yaml", "slots: [0, 1, 2, 3]\nchat_slot: 1\n")
	windowJSON := writeTempFile(t, dir, "swap-window.json", `{"for":["photo"],"opened_at":"2026-12-20T20:00:00Z"}`)

	p := Prober{
		ResourcedURL: hub.URL,
		BrainURL:     hub.URL,
		NVIDIAURL:    hub.URL,
		WarmURL:      hub.URL,
		WindowPath:   windowJSON,
		RuntimePath:  runtimeYAML,
		NodesPath:    filepath.Join(dir, "nodes.yaml"), // absent: no remote engine URLs
	}
	m, errs := gatherMachines(context.Background(), p)

	if len(errs) != 0 {
		t.Fatalf("Errors = %v, want empty", errs)
	}
	if len(m.Nodes) != 3 {
		t.Fatalf("Nodes = %d, want 3 (box + 2 remotes)", len(m.Nodes))
	}
	// The box.
	box := m.Nodes[0]
	if box.ID != "homeai" || box.Kind != "desktop" || box.State != "up" {
		t.Errorf("box = %+v, want homeai/desktop/up", box)
	}
	if box.GPU != "RTX 4090" || box.PowerW != 87.5 {
		t.Errorf("box GPU/PowerW = %q/%v", box.GPU, box.PowerW)
	}
	if box.Banner != "swap window — for photo" {
		t.Errorf("box Banner = %q", box.Banner)
	}
	if box.Away || box.LastSeen != "" {
		t.Errorf("box must never be away: %+v", box)
	}
	if len(box.Slots) != 4 {
		t.Fatalf("box.Slots = %d, want 4", len(box.Slots))
	}
	s0, s1, s2, s3 := box.Slots[0], box.Slots[1], box.Slots[2], box.Slots[3]
	// slot 0: no lease, loopd's warm map names it (step 2).
	if s0.Reserved || s0.Holder != "job-abc" || s0.Warm != "warm" || s0.Ctx != 262144 || s0.Tokens != 0 {
		t.Errorf("slot0 = %+v, want warm job-abc", s0)
	}
	// slot 1: the chat lease (step 1) wins over the engine's is_processing.
	if !s1.Reserved || s1.Holder != "hermes-chat" || s1.Kind != "chat" ||
		s1.Link != "http://111.1.2.27:8100/c" || s1.Tokens != 1024 || s1.Ctx != 262144 {
		t.Errorf("slot1 = %+v", s1)
	}
	// slot 2: processing, no name → "busy", never a guessed holder.
	if s2.Holder != "busy" || s2.Kind != "" || s2.Tokens != 2048 {
		t.Errorf("slot2 = %+v, want busy", s2)
	}
	// slot 3: idle.
	if s3.Holder != "" || s3.Warm != "" || s3.Tokens != 512 {
		t.Errorf("slot3 = %+v, want idle", s3)
	}
	// The remotes: laptops, slots unknown (no nodes.yaml url today).
	m1, old := m.Nodes[1], m.Nodes[2]
	if m1.ID != "mac-m1" || m1.Kind != "laptop" || m1.State != "up" || m1.Away {
		t.Errorf("mac-m1 = %+v", m1)
	}
	if len(m1.Slots) != 0 {
		t.Errorf("mac-m1.Slots = %+v, want unknown (nil)", m1.Slots)
	}
	if m1.LastReport.IsZero() {
		t.Error("mac-m1 LastReport = zero, want the self-report instant")
	}
	if old.State != "away" || !old.Away || old.LastSeen == "" {
		t.Errorf("mac-old = %+v, want away with LastSeen", old)
	}
	if old.Kind != "laptop" {
		t.Errorf("mac-old Kind = %q, want laptop", old.Kind)
	}
	// The leases table: granted only (the queued waiter is mv-6's Waiting),
	// sorted by node then slot, slotless last within a device.
	// The waiting list (mv-6): the queued lease, worded as a gpu wait.
	if len(m.Waiting) != 1 {
		t.Fatalf("Waiting = %+v, want the one queued lease", m.Waiting)
	}
	if w := m.Waiting[0]; w.ID != "q1" || w.Reason != "gpu 12 GB" || w.Position != 0 {
		t.Errorf("Waiting[0] = %+v, want q1 / gpu 12 GB at 0", w)
	}
	if len(m.Leases) != 3 {
		t.Fatalf("Leases = %d, want 3", len(m.Leases))
	}
	l1, l2, l3 := m.Leases[0], m.Leases[1], m.Leases[2]
	if l1.Where != "gpu" || l1.Slot != "1" || l1.Holder != "hermes-chat" || l1.Kind != "chat" ||
		l1.Mem != "2.0 GB" || l1.Since == "" || l1.Link == "" {
		t.Errorf("lease0 = %+v", l1)
	}
	if l2.Where != "gpu" || l2.Slot != "" || l2.Holder != "brain" || l2.Mem != "17.2 GB" {
		t.Errorf("lease1 = %+v, want the slotless brain lease after slot 1", l2)
	}
	if l3.Where != "remote:mac-m1" || l3.Holder != "voice-hermes" || l3.Mem != "4.0 GB" {
		t.Errorf("lease2 = %+v", l3)
	}
}

// TestGatherMachinesResourcedDown: the broker answers 500. The box node
// still renders (State "?", default slot layout), one error line names
// resourced, the leases table is empty, and nothing panics. The warm probe
// points at a dead endpoint: no warm state, and — per the plan — never an
// error line of its own.
func TestGatherMachinesResourcedDown(t *testing.T) {
	dir := t.TempDir()
	hub := hubServer(t, "", happySlots, `{"slots":[{"slot":0,"job":"job-abc"}]}`,
		"nvidia_gpu_mem_used_mb {gpu=\"0\"} 22600\nnvidia_gpu_mem_total_mb {gpu=\"0\"} 24576\n")

	p := Prober{
		ResourcedURL: hub.URL, // answers 500
		BrainURL:     hub.URL,
		NVIDIAURL:    hub.URL,
		WarmURL:      "http://127.0.0.1:1",                   // dead: no warm state, never an error
		WindowPath:   filepath.Join(dir, "swap-window.json"), // absent: closed window
		RuntimePath:  filepath.Join(dir, "runtime.yaml"),     // absent: default slots
		NodesPath:    filepath.Join(dir, "nodes.yaml"),
	}
	m, errs := gatherMachines(context.Background(), p) // must not panic

	if len(m.Nodes) != 1 {
		t.Fatalf("Nodes = %d, want just the box", len(m.Nodes))
	}
	box := m.Nodes[0]
	if box.ID != "homeai" || box.Kind != "desktop" {
		t.Errorf("box = %+v, want homeai/desktop", box)
	}
	if box.State != "?" {
		t.Errorf("box.State = %q, want \"?\" (resourced down)", box.State)
	}
	if len(m.Leases) != 0 {
		t.Errorf("Leases = %+v, want empty", m.Leases)
	}
	// Default slot layout: [0,1,2,3], slot 1 reserved; the engine still
	// answers, so tokens/ctx and the busy holder are live.
	if len(box.Slots) != 4 {
		t.Fatalf("box.Slots = %d, want the default 4", len(box.Slots))
	}
	if !box.Slots[1].Reserved {
		t.Error("slot 1 must stay reserved with runtime.yaml absent")
	}
	if box.Slots[2].Holder != "busy" || box.Slots[2].Ctx != 262144 {
		t.Errorf("slot2 = %+v, want busy with engine ctx", box.Slots[2])
	}
	if box.Banner != "" {
		t.Errorf("box.Banner = %q, want empty (window closed, stream unknown)", box.Banner)
	}
	var sawResourced, sawWarm bool
	for _, e := range errs {
		if strings.Contains(e, "resourced") {
			sawResourced = true
		}
		if strings.Contains(e, "warm") {
			sawWarm = true
		}
	}
	if !sawResourced {
		t.Errorf("Errors = %v, want one naming resourced", errs)
	}
	if sawWarm {
		t.Errorf("Errors = %v, a dead warm endpoint must never be an error", errs)
	}
}

// TestGatherMachinesRemoteEngineURL: with config/nodes.yaml present, a
// remote device whose entry carries an engine url gets its /slots probed
// (lease holder resolved, tokens/ctx filled); one without a reachable engine
// appends a "remote engine" error and keeps its slots unknown.
func TestGatherMachinesRemoteEngineURL(t *testing.T) {
	dir := t.TempDir()
	macEngine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/slots" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`[
 {"id":0,"is_processing":false,"id_task":0,"n_ctx":131072,"n_prompt_tokens":100},
 {"id":1,"is_processing":true,"id_task":7,"n_ctx":131072,"n_prompt_tokens":0}]`))
	}))
	defer macEngine.Close()

	recent := time.Now().UTC().Add(-5 * time.Second).Format(time.RFC3339)
	state := `{
	  "devices":[
	    {"name":"remote:mac-m1","present":true,"ram_total_mb":65536,"last_report":"` + recent + `"},
	    {"name":"remote:mac-bad","present":true,"ram_total_mb":65536,"last_report":"` + recent + `"}],
	  "leases":[
	    {"id":"l1","holder":"voice-hermes","device":"remote:mac-m1","vram_mb":8192,"since":"2026-12-20T20:00:00Z","slot":0,"kind":"voice","link":"http://mac.local/x"}],
	  "queued":[],
	  "stream_active":false}`
	hub := hubServer(t, state, happySlots, "", "")
	nodesYAML := writeTempFile(t, dir, "nodes.yaml",
		"nodes:\n"+
			"  - id: mac-m1\n    arch: arm64\n    engine:\n      url: "+macEngine.URL+"\n"+
			"  - id: mac-bad\n    arch: arm64\n    engine:\n      url: http://127.0.0.1:1\n")

	p := Prober{
		ResourcedURL: hub.URL,
		BrainURL:     hub.URL,
		NVIDIAURL:    hub.URL,
		WindowPath:   filepath.Join(dir, "swap-window.json"),
		RuntimePath:  filepath.Join(dir, "runtime.yaml"),
		NodesPath:    nodesYAML,
	}
	m, errs := gatherMachines(context.Background(), p)

	if len(m.Nodes) != 3 {
		t.Fatalf("Nodes = %d, want box + 2 remotes", len(m.Nodes))
	}
	m1, bad := m.Nodes[1], m.Nodes[2]
	if m1.Kind != "laptop" || m1.State != "up" || m1.Arch != "arm64" {
		t.Errorf("mac-m1 = %+v, want laptop/up/arm64", m1)
	}
	if len(m1.Slots) != 2 {
		t.Fatalf("mac-m1.Slots = %d, want the probed 2", len(m1.Slots))
	}
	if m1.Slots[0].Holder != "voice-hermes" || m1.Slots[0].Kind != "voice" ||
		m1.Slots[0].Link != "http://mac.local/x" || m1.Slots[0].Tokens != 100 || m1.Slots[0].Ctx != 131072 {
		t.Errorf("mac-m1 slot0 = %+v, want the lease holder with engine tokens", m1.Slots[0])
	}
	if m1.Slots[1].Holder != "busy" {
		t.Errorf("mac-m1 slot1 = %+v, want busy", m1.Slots[1])
	}
	if bad.Slots != nil {
		t.Errorf("mac-bad.Slots = %+v, want unknown (nil)", bad.Slots)
	}
	var sawBad bool
	for _, e := range errs {
		if strings.Contains(e, "remote engine mac-bad") {
			sawBad = true
		}
	}
	if !sawBad {
		t.Errorf("Errors = %v, want one naming the unreachable remote engine", errs)
	}
	// The box is untouched by the remote wave.
	if m.Nodes[0].State != "up" {
		t.Errorf("box.State = %q, want up", m.Nodes[0].State)
	}
}

// TestProberFromEnvDefaults locks the production wiring's fallbacks: the
// brain URL prefers JARVIS_BRAIN_URL over ENGINE_URL, the broker and exporter
// keep the Machine panel's loopback defaults, the swap-window file lands in
// the jarvis state dir, and the runtime/nodes configs default to the deploy
// tree.
func TestProberFromEnvDefaults(t *testing.T) {
	t.Setenv("JARVIS_BRAIN_URL", "http://brain-y:11434")
	t.Setenv("ENGINE_URL", "http://engine-x:8080")
	t.Setenv("RESOURCED_URL", "")
	t.Setenv("NVIDIA_EXPORTER_URL", "")
	t.Setenv("LOOPD_URL", "http://loopd:9110")
	t.Setenv("JARVIS_STATE_DIR", "")
	t.Setenv("JARVIS_NODES_FILE", "")
	t.Setenv("JARVIS_RUNTIME_CONFIG", "")

	p := proberFromEnv()
	if p.BrainURL != "http://brain-y:11434" {
		t.Errorf("BrainURL = %q, want JARVIS_BRAIN_URL", p.BrainURL)
	}
	if p.ResourcedURL != "http://127.0.0.1:9104" || p.NVIDIAURL != "http://127.0.0.1:3001" {
		t.Errorf("defaults = %q / %q", p.ResourcedURL, p.NVIDIAURL)
	}
	if p.WarmURL != "http://loopd:9110" {
		t.Errorf("WarmURL = %q", p.WarmURL)
	}
	if !strings.HasSuffix(p.WindowPath, filepath.Join(".local", "state", "jarvis", "swap-window.json")) {
		t.Errorf("WindowPath = %q", p.WindowPath)
	}
	if p.NodesPath != "/home/agent/deploy/ai-agent-build/config/nodes.yaml" {
		t.Errorf("NodesPath = %q, want the deploy tree", p.NodesPath)
	}
	if p.RuntimePath != "/home/agent/deploy/ai-agent-build/config/runtime.yaml" {
		t.Errorf("RuntimePath = %q, want the deploy tree", p.RuntimePath)
	}

	// With no JARVIS_BRAIN_URL the dashboard's own ENGINE_URL is the brain.
	t.Setenv("JARVIS_BRAIN_URL", "")
	if p := proberFromEnv(); p.BrainURL != "http://engine-x:8080" {
		t.Errorf("BrainURL = %q, want the ENGINE_URL fallback", p.BrainURL)
	}
}

// TestProberFromEnvEngineAuth: production wiring reads the same key file as
// the Machine panel, without copying its value into configuration or logs.
func TestProberFromEnvEngineAuth(t *testing.T) {
	dir := t.TempDir()
	key := writeTempFile(t, dir, "strata-api-key", "test-engine-key\n")
	t.Setenv("ENGINE_AUTH_FILE", key)
	p := proberFromEnv()
	if p.BrainAuthKey != "test-engine-key" {
		t.Errorf("BrainAuthKey = %q, want the test key", p.BrainAuthKey)
	}
}

// TestGatherMachinesBrainSlotsAuth: the box /slots probe sends the configured
// key through gatherMachines and renders the engine's context and token count.
func TestGatherMachinesBrainSlotsAuth(t *testing.T) {
	const token = "test-engine-key"
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/slots" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`[{"id":0,"is_processing":true,"n_ctx":262144,"n_prompt_tokens":77}]`))
	}))
	defer engine.Close()
	hub := hubServer(t, `{"devices":[],"leases":[],"queued":[]}`, "", "", "")
	dir := t.TempDir()
	runtimeYAML := writeTempFile(t, dir, "runtime.yaml", "slots: [0]\nchat_slot: 1\n")
	p := Prober{
		ResourcedURL: hub.URL,
		BrainURL:     engine.URL,
		BrainAuthKey: token,
		NVIDIAURL:    hub.URL,
		WindowPath:   filepath.Join(dir, "swap-window.json"),
		RuntimePath:  runtimeYAML,
		NodesPath:    filepath.Join(dir, "nodes.yaml"),
	}
	m, errs := gatherMachines(context.Background(), p)
	if len(errs) != 0 {
		t.Fatalf("Errors = %v, want empty", errs)
	}
	if len(m.Nodes) != 1 || len(m.Nodes[0].Slots) != 1 {
		t.Fatalf("Nodes/Slots = %+v, want one box slot", m.Nodes)
	}
	got := m.Nodes[0].Slots[0]
	if got.Ctx != 262144 || got.Tokens != 77 || got.Holder != "busy" {
		t.Errorf("slot = %+v, want authenticated engine data", got)
	}
}

// ---- mv-6: memory bars, the waiting list, the link fallback ---------------

// TestBuildBarsUnaccountedEmitted: the device says it uses 900 MB more than
// the accounted segments add up to — above the 512 MB floor, so one hatched
// `unaccounted` segment of exactly that gap is drawn, after the free
// remainder.
func TestBuildBarsUnaccountedEmitted(t *testing.T) {
	bars := buildBars([]barFacts{{
		Domain:  "vram",
		TotalMB: 24576,
		UsedMB:  21500, // accounted 20600 + 900
		Segments: []Seg{
			{Name: "brain weights", MB: 17600},
			{Name: "kv cache", MB: 2400},
			{Name: "voice-hermes", MB: 600},
		},
	}})
	if len(bars) != 1 {
		t.Fatalf("bars = %+v, want 1", bars)
	}
	b := bars[0]
	if b.Domain != "vram" || b.TotalMB != 24576 {
		t.Errorf("bar = %+v", b)
	}
	var hatched []Seg
	var sum float64
	for _, s := range b.Segments {
		if s.MB <= 0 {
			t.Errorf("segment %q = %v MB, want none drawn", s.Name, s.MB)
		}
		sum += s.MB
		if s.Hatched {
			hatched = append(hatched, s)
		}
	}
	if len(hatched) != 1 {
		t.Fatalf("hatched = %+v, want exactly one unaccounted segment", hatched)
	}
	if hatched[0].Name != "unaccounted" || hatched[0].MB != 900 {
		t.Errorf("hatched = %+v, want unaccounted 900", hatched[0])
	}
	// The gap is part of what the device uses, so free is the remainder
	// after it and the bar still adds up to the pool.
	last := b.Segments[len(b.Segments)-1]
	if last.Name != "unaccounted" {
		t.Errorf("last segment = %+v, want the gap last", last)
	}
	if b.Segments[3].Name != "free" || b.Segments[3].MB != 24576-20600-900 {
		t.Errorf("free = %+v", b.Segments[3])
	}
	if sum > b.TotalMB {
		t.Errorf("Σ segments = %v, over the %v MB pool", sum, b.TotalMB)
	}
}

// TestBuildBarsUnaccountedSuppressed: a 300 MB delta is probe noise — no
// hatched segment, and the gap is drawn as free memory instead.
func TestBuildBarsUnaccountedSuppressed(t *testing.T) {
	bars := buildBars([]barFacts{{
		Domain: "vram", TotalMB: 24576, UsedMB: 20900, // accounted 20600 + 300
		Segments: []Seg{
			{Name: "brain weights", MB: 17600},
			{Name: "kv cache", MB: 2400},
			{Name: "voice-hermes", MB: 600},
		},
	}})
	if len(bars) != 1 {
		t.Fatalf("bars = %+v, want 1", bars)
	}
	for _, s := range bars[0].Segments {
		if s.Hatched || s.Name == "unaccounted" {
			t.Errorf("segment %+v drawn, want the 300 MB delta suppressed", s)
		}
	}
	if free := bars[0].Segments[len(bars[0].Segments)-1]; free.Name != "free" ||
		free.MB != 24576-20600 {
		t.Errorf("last segment = %+v, want the whole remainder free", free)
	}

	// An under-measuring exporter (measured below the accounted total) draws
	// no negative gap either.
	under := buildBars([]barFacts{{
		Domain: "vram", TotalMB: 24576, UsedMB: 19000,
		Segments: []Seg{{Name: "brain weights", MB: 20600}},
	}})
	for _, s := range under[0].Segments {
		if s.MB < 0 {
			t.Errorf("segment %+v is negative", s)
		}
	}
}

// TestBuildBarsClamped: a lease that double-counts memory another lease
// already drew is truncated at the pool's line — the bar never over-reports.
func TestBuildBarsClamped(t *testing.T) {
	bars := buildBars([]barFacts{{
		Domain:  "ram",
		TotalMB: 1024,
		Segments: []Seg{
			{Name: "os", MB: 900},
			{Name: "overlapping lease", MB: 500},
			{Name: "past the line", MB: 100},
			{Name: "", MB: 50}, // unnamed and empty draw nothing
		},
	}})
	segs := bars[0].Segments
	if len(segs) != 2 || segs[1].Name != "overlapping lease" || segs[1].MB != 124 {
		t.Fatalf("segments = %+v, want os 900 + the overlap truncated to 124", segs)
	}
}

// TestBuildWaitingFIFO: two queued leases come back in the queue's own order
// with Position 0..n-1 and the plan's reasons — gpu capacity for a plain gpu
// waiter, the engine's slots for a brain-slot one, naming who holds them.
func TestBuildWaitingFIFO(t *testing.T) {
	two := 2
	st := resources.State{
		Leases: []resources.Lease{
			{ID: "l1", Holder: "brain", Device: resources.DeviceBrainSlot, Slot: &two},
			{ID: "l2", Holder: "photo-batch", Device: resources.DeviceBrainSlot, Slot: nil},
		},
		Queued: []resources.Lease{
			{ID: "q1", Holder: "image-gen", Device: resources.DeviceGPU, VRAMMB: 12000, Kind: "job"},
			{ID: "q2", Holder: "round", Device: resources.DeviceBrainSlot, Kind: "job"},
		},
	}
	got := buildWaiting(st, nil, nil)
	if len(got) != 2 {
		t.Fatalf("waiting = %+v, want 2 rows", got)
	}
	if got[0].ID != "q1" || got[0].Position != 0 || got[0].Reason != "gpu 12 GB" ||
		got[0].Kind != "job" || got[0].Behind != "" {
		t.Errorf("row0 = %+v, want q1 / gpu 12 GB at 0", got[0])
	}
	if got[1].ID != "q2" || got[1].Position != 1 || got[1].Reason != "brain slot (any node)" {
		t.Errorf("row1 = %+v, want q2 / brain slot (any node) at 1", got[1])
	}
	if got[1].Behind != "brain, photo-batch" {
		t.Errorf("row1 Behind = %q, want the slot holders", got[1].Behind)
	}

	// A capability the catalog says needs the brain out waits on the window,
	// and a game stream ends the wait before either.
	out := buildWaiting(resources.State{
		Queued: []resources.Lease{
			{ID: "q3", Holder: "img", Device: resources.DeviceGPU, VRAMMB: 12288, Capability: "image.generate"},
			{ID: "q4", Holder: "other", Device: resources.DeviceGPU, VRAMMB: 2048},
		},
	}, nil, map[string]bool{"image.generate": true})
	if out[0].Reason != "swap window" {
		t.Errorf("reason = %q, want swap window", out[0].Reason)
	}
	if out[1].Reason != "gpu 2 GB" {
		t.Errorf("reason = %q, want gpu 2 GB", out[1].Reason)
	}
	streamed := buildWaiting(resources.State{
		StreamActive: true,
		Queued:       []resources.Lease{{ID: "q5", Holder: "img", Device: resources.DeviceGPU, VRAMMB: 12288}},
	}, nil, nil)
	if streamed[0].Reason != "game stream ends" {
		t.Errorf("reason = %q, want game stream ends", streamed[0].Reason)
	}

	// Parked local jobs merge in after the ledger's queue, carrying their
	// correlation ids as the row's id.
	merged := buildWaiting(resources.State{
		Queued: []resources.Lease{{ID: "q6", Holder: "img", Device: resources.DeviceGPU, VRAMMB: 1024}},
	}, []machineWaiting{
		{ID: "chat-1", Reason: "user", WaitOn: []string{"img1"}},
		{ID: "chat-2", WaitOn: []string{"—"}}, // no correlation: the job id stands
		{ID: "… and 4 more waiting", Overflow: true},
	}, nil)
	if len(merged) != 3 {
		t.Fatalf("merged = %+v, want 3 rows", merged)
	}
	if merged[1].ID != "img1" || merged[1].Position != 1 || merged[1].Kind != "job" {
		t.Errorf("row1 = %+v, want the correlation id img1 at position 1", merged[1])
	}
	if merged[2].ID != "chat-2" || merged[2].Position != 2 {
		t.Errorf("row2 = %+v, want chat-2 at position 2", merged[2])
	}
}

// TestFallbackLink: a Plane display id links to its browse page only when the
// browse base is configured; a job id links to its log; anything else has no
// page and links nowhere.
func TestFallbackLink(t *testing.T) {
	const browse = "http://111.1.2.222:8088/jarvis/browse"
	t.Setenv("JARVIS_PLANE_BROWSE", browse)
	if got := fallbackLink("PLANE-123"); got != browse+"/PLANE-123" {
		t.Errorf("fallbackLink(PLANE-123) = %q, want %q", got, browse+"/PLANE-123")
	}
	t.Setenv("JARVIS_PLANE_BROWSE", "")
	if got := fallbackLink("PLANE-123"); got != "" {
		t.Errorf("fallbackLink with no browse base = %q, want no link", got)
	}

	t.Setenv("JARVIS_PLANE_BROWSE", browse+"/") // a trailing slash is trimmed
	if got := fallbackLink("ELR-80"); got != browse+"/ELR-80" {
		t.Errorf("fallbackLink(ELR-80) = %q, want %q", got, browse+"/ELR-80")
	}

	hex := "0123456789abcdef0123" // 20 hex characters: a job id
	if got, want := fallbackLink(hex), "/jobs/"+hex+"/log"; got != want {
		t.Errorf("fallbackLink(%q) = %q, want %q", hex, got, want)
	}
	if got, want := fallbackLink("job-42"), "/jobs/job-42/log"; got != want {
		t.Errorf("fallbackLink(job-42) = %q, want %q", got, want)
	}
	for _, none := range []string{"hermes", "brain", "", "plane-1", "PLANE", "a1b2c3d4e5f"} {
		if got := fallbackLink(none); got != "" {
			t.Errorf("fallbackLink(%q) = %q, want no link", none, got)
		}
	}
}

// TestGatherMachinesBrainSlotLeaseNamesCube is the mv-7 regression: the
// leases resourced actually grants an agent round carry device
// "brain-slot" and the slot index the ledger allocated (card lw-4) — the
// box lease filter used to be gpu-only, so no real lease could ever name
// a slot cube. The brain-slot lease must name its cube (holder, kind,
// link), and the lease row must carry the same three.
func TestGatherMachinesBrainSlotLeaseNamesCube(t *testing.T) {
	dir := t.TempDir()
	state := `{
	  "devices":[{"name":"gpu","present":true,"vram_total_mb":24576},
	            {"name":"brain-slot","present":true,"slots":3}],
	  "leases":[{"id":"l1","holder":"job:abc","device":"brain-slot","slot":2,
	             "kind":"job","link":"/jobs/abc/log","since":"2026-12-20T20:00:00Z"}],
	  "queued":[],"stream_active":false}`
	// The engine says nothing is processing: a named cube can only come
	// from the lease, never from the "busy" fallback.
	idleSlots := `[{"id":0,"is_processing":false,"n_ctx":262144},
	             {"id":1,"is_processing":false,"n_ctx":262144},
	             {"id":2,"is_processing":false,"n_ctx":262144},
	             {"id":3,"is_processing":false,"n_ctx":262144}]`
	runtimeYAML := writeTempFile(t, dir, "runtime.yaml", "slots: [0, 1, 2, 3]\nchat_slot: 1\n")
	metrics := "nvidia_gpu_mem_used_mb {gpu=\"0\"} 22600\nnvidia_gpu_mem_total_mb {gpu=\"0\"} 24576\n"
	hub := hubServer(t, state, idleSlots, "", metrics)
	defer hub.Close()

	p := Prober{
		ResourcedURL: hub.URL,
		BrainURL:     hub.URL,
		NVIDIAURL:    hub.URL,
		WindowPath:   filepath.Join(dir, "swap-window.json"), // absent: closed window
		RuntimePath:  runtimeYAML,
		NodesPath:    filepath.Join(dir, "nodes.yaml"),
	}
	m, errs := gatherMachines(context.Background(), p)
	if len(errs) != 0 {
		t.Fatalf("Errors = %v, want empty", errs)
	}
	box := m.Nodes[0]
	if len(box.Slots) != 4 {
		t.Fatalf("box.Slots = %d, want 4", len(box.Slots))
	}
	s2 := box.Slots[2]
	if s2.Holder != "job:abc" || s2.Kind != "job" || s2.Link != "/jobs/abc/log" {
		t.Errorf("slot2 = %+v, want the brain-slot lease's holder/kind/link", s2)
	}
	if s2.Holder == "busy" {
		t.Errorf("slot2 must be named by the lease, not the busy fallback")
	}
	if len(m.Leases) != 1 || m.Leases[0].Holder != "job:abc" || m.Leases[0].Slot != "2" {
		t.Errorf("leases = %+v, want the job row with slot 2", m.Leases)
	}
}
