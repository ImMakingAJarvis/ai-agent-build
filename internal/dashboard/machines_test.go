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
	if len(m.Waiting) != 0 {
		t.Errorf("Waiting = %+v, want empty until mv-6", m.Waiting)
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
		WarmURL:      "http://127.0.0.1:1", // dead: no warm state, never an error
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