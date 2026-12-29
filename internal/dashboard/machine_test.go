package dashboard

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/photo"
)

func TestSwapState(t *testing.T) {
	cases := []struct {
		name         string
		brainUp      bool
		windowOpen   bool
		windowDetail string
		artModel     string
		wantLabel    string
		wantTone     string
		wantDetail   string
	}{
		{"brain up", true, false, "", "", "brain running", "ok", ""},
		{"brain up wins over stale state file", true, true, "for image.generate", "z-image-turbo", "brain running", "ok", ""},
		{"window with state file and art", false, true, "2026-11-07 22:15 UTC — for image.generate", "z-image-turbo",
			"swap window open", "warn", "2026-11-07 22:15 UTC — for image.generate — z-image-turbo on the 4090"},
		{"window, no state file (art closing)", false, true, "", "z-image-turbo",
			"swap window open", "warn", "brain paused for GPU work — z-image-turbo on the 4090"},
		{"window, no art yet", false, true, "", "",
			"swap window open", "warn", "brain paused for GPU work"},
		{"brain down, no window", false, false, "", "",
			"brain down", "bad", "no swap window open — the watchdog re-arms the brain at the deadline"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			label, tone, detail := swapState(tc.brainUp, tc.windowOpen, tc.windowDetail, tc.artModel)
			if label != tc.wantLabel || tone != tc.wantTone || detail != tc.wantDetail {
				t.Errorf("got (%q, %q, %q), want (%q, %q, %q)", label, tone, detail, tc.wantLabel, tc.wantTone, tc.wantDetail)
			}
		})
	}
}

func TestModelDisplayName(t *testing.T) {
	cases := map[string]string{
		"/opt/jarvis-engine/models/jarvis-brain.gguf": "jarvis-brain",
		"/opt/jarvis-igpu/models/jarvis-igpu.gguf":    "jarvis-igpu",
		"qwen2.5:3b":        "qwen2.5:3b",
		"jarvis-brain.gguf": "jarvis-brain",
	}
	for in, want := range cases {
		if got := modelDisplayName(in); got != want {
			t.Errorf("modelDisplayName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseVRAMMetrics(t *testing.T) {
	body := `# HELP nvidia_gpu_mem_used_mb GPU memory used in MB.
nvidia_gpu_mem_used_mb {gpu="0"} 20376
# TYPE nvidia_gpu_mem_used_mb gauge
nvidia_gpu_mem_total_mb {gpu="0"} 24564
nvidia_gpu_power_w {gpu="0"} 352.4
nvidia_gpu_temp_celsius {gpu="0"} 42
`
	v := parseVRAMMetrics(body)
	if v == nil {
		t.Fatal("parseVRAMMetrics = nil, want VRAM")
	}
	if v.UsedMB != 20376 || v.TotalMB != 24564 || v.FreeMB() != 24564-20376 {
		t.Errorf("got %+v, want used=20376 total=24564", v)
	}
	if v.PowerW != 352.4 {
		t.Errorf("PowerW = %v, want 352.4", v.PowerW)
	}
	if got := parseVRAMMetrics("no gpu metrics here\n"); got != nil {
		t.Errorf("parseVRAMMetrics(no metrics) = %+v, want nil", got)
	}
}

func TestSwapEventDetail(t *testing.T) {
	cases := map[string]string{
		"IN (reason=photo window drained (queue watcher)) ===":                       "photo window drained (queue watcher)",
		"OUT (maintain=0 jobs=chat-1,chat-2 reason=photo batch (queue watcher)) ===": "photo batch (queue watcher)",
		"IN (reason=none) ===":           "",
		"IN (reason=manual --force) ===": "manual --force",
	}
	for in, want := range cases {
		if got := swapEventDetail(in); got != want {
			t.Errorf("swapEventDetail(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseSwapLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "swap.log")
	log := `2026-11-07 17:58:12 [jarvis-swap] === swap OUT (maintain=0 jobs=chat-1,chat-2 reason=photo batch (queue watcher)) ===
2026-11-07 17:58:12 [jarvis-swap] stopping brain container jarvis-engine ...
2026-11-07 18:01:37 [jarvis-swap] === swap OUT complete ===
2026-11-07 18:04:38 [jarvis-swap] === swap IN (reason=photo window drained (queue watcher)) ===
2026-11-07 18:04:45 [jarvis-swap] brain is healthy (HTTP 200)
2026-11-07 18:04:46 [jarvis-swap] === swap IN complete ===
`
	if err := os.WriteFile(path, []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	// The last swap *event* is the IN; the OUT-complete/IN-complete lines are
	// not events and must be skipped. The stamp carries no offset (that is how
	// scripts/jarvis-swap writes it), so it is labelled host-local.
	want := "2026-11-07 18:04 IN: photo window drained (queue watcher) (host-local time, not UTC)"
	if got := parseSwapLog(path); got != want {
		t.Errorf("parseSwapLog = %q, want %q", got, want)
	}
	if got := parseSwapLog(filepath.Join(dir, "missing.log")); got != "" {
		t.Errorf("parseSwapLog(missing) = %q, want empty", got)
	}
}

// A writer that stamps its own zone (imp-20261212-7aa5cb) needs no
// host-local label: the stamp already says when it means.
func TestParseSwapLogZonedStampNotLabelled(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "swap.log")
	log := `2026-12-21T10:34:57-08:00 [jarvis-swap] === swap IN (reason=drained (all capability queues empty)) ===
`
	if err := os.WriteFile(path, []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	want := "2026-12-21T10:34 IN: drained (all capability queues empty)"
	if got := parseSwapLog(path); got != want {
		t.Errorf("parseSwapLog = %q, want %q (no host-local label on a zoned stamp)", got, want)
	}
}

func TestParseSwapLogEventZonedStamp(t *testing.T) {
	for _, tc := range []struct {
		stamp string
		want  string
	}{
		{"2026-12-21T10:34:57-0800", "2026-12-21T10:34:57-08:00"},
		{"2026-12-21T10:34:57-08:00", "2026-12-21T10:34:57-08:00"},
		{"2026-12-21T10:34:57Z", "2026-12-21T10:34:57Z"},
	} {
		t.Run(tc.stamp, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "swap.log")
			log := tc.stamp + ` [jarvis-swap] === swap IN (reason=drained (all capability queues empty)) ===` + "\n"
			if err := os.WriteFile(path, []byte(log), 0o644); err != nil {
				t.Fatal(err)
			}
			event, ok := parseSwapLogEvent(path)
			if !ok {
				t.Fatal("parseSwapLogEvent did not recognise the zoned event")
			}
			if !event.zoned || event.at.Format(time.RFC3339) != tc.want {
				t.Errorf("event zone/instant = (%v, %s), want zoned %s", event.zoned, event.at.Format(time.RFC3339), tc.want)
			}
			if event.display != "2026-12-21T10:34 IN: drained (all capability queues empty)" {
				t.Errorf("display = %q", event.display)
			}
			if event.detail != "IN: drained (all capability queues empty)" {
				t.Errorf("detail = %q", event.detail)
			}
		})
	}
}

func TestParseSwapLogEventLegacyStamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "swap.log")
	log := `2026-11-07 18:04:38 [jarvis-swap] === swap IN (reason=photo window drained (queue watcher)) ===` + "\n"
	if err := os.WriteFile(path, []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	event, ok := parseSwapLogEvent(path)
	if !ok || event.zoned {
		t.Fatalf("legacy event = (%+v, %v), want recognised and unzoned", event, ok)
	}
	if event.display != "2026-11-07 18:04 IN: photo window drained (queue watcher) (host-local time, not UTC)" {
		t.Errorf("display = %q", event.display)
	}
}

func TestMachineLastSwapRendersLocalisableInstant(t *testing.T) {
	tmpl, err := template.New("machine-section").Funcs(jobLogFuncs()).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 21, 18, 34, 57, 0, time.UTC)
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "machine-section", MachineState{
		Swap: "brain running", SwapTone: "ok",
		LastSwap:       "2026-12-21T10:34 IN: drained (all capability queues empty)",
		LastSwapAt:     &at,
		LastSwapDetail: "IN: drained (all capability queues empty)",
	}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		`data-at="2026-12-21T18:34:57Z"`,
		"js-local-time",
		"IN: drained (all capability queues empty)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("last-change rendering lacks %q", want)
		}
	}
	if strings.Contains(out, "host-local time, not UTC") {
		t.Error("a zoned event was incorrectly labelled host-local")
	}

	buf.Reset()
	if err := tmpl.ExecuteTemplate(&buf, "machine-section", MachineState{
		Swap:     "brain running",
		SwapTone: "ok",
		LastSwap: "2026-11-07 18:04 IN: photo window drained (queue watcher) (host-local time, not UTC)",
	}); err != nil {
		t.Fatal(err)
	}
	out = buf.String()
	if !strings.Contains(out, "host-local time, not UTC") {
		t.Error("legacy event lost its host-local label")
	}
	if strings.Contains(out, "data-at=") {
		t.Error("legacy naive event was given a data-at instant")
	}
}

func TestSwapWindowState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "swap-window.json")

	if open, _ := swapWindowState(path); open {
		t.Error("swapWindowState(missing) = open, want closed")
	}
	body := `{"for":["image.generate"],"reason":"queued GPU work","opened_at":"2026-11-07T22:15:03Z"}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	open, detail := swapWindowState(path)
	if !open || detail != "2026-11-07 22:15 UTC — for image.generate" {
		t.Errorf("swapWindowState = (%v, %q), want (true, %q)", open, detail, "2026-11-07 22:15 UTC — for image.generate")
	}
	// A file that exists but does not parse still counts as open (written
	// early by `out`; a truncated read should read "window", not "down").
	if err := os.WriteFile(path, []byte(`{"for":["image.ge`), 0o644); err != nil {
		t.Fatal(err)
	}
	if open, detail := swapWindowState(path); !open || detail != "" {
		t.Errorf("unparseable file = (%v, %q), want (true, %q)", open, detail, "")
	}
	// No for-list, no opened_at: open with no detail (the panel falls back).
	if err := os.WriteFile(path, []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if open, detail := swapWindowState(path); !open || detail != "" {
		t.Errorf("empty object = (%v, %q), want (true, %q)", open, detail, "")
	}
}

func TestHoldCounts(t *testing.T) {
	jobs := []agentjob.Job{
		{Spec: agentjob.Spec{ID: "a", Tags: []string{photo.Tag}}, State: agentjob.State{Status: agentjob.Ready}},
		{Spec: agentjob.Spec{ID: "b", Tags: []string{photo.Tag}}, State: agentjob.State{Status: agentjob.Ready}},
		{Spec: agentjob.Spec{ID: "c"}, State: agentjob.State{Status: agentjob.Ready}},
		{Spec: agentjob.Spec{ID: "d"}, State: agentjob.State{Status: agentjob.Running}},
		{Spec: agentjob.Spec{ID: "e"}, State: agentjob.State{Status: agentjob.Claimed}},
		{Spec: agentjob.Spec{ID: "f"}, State: agentjob.State{Status: agentjob.Failed}},
		{Spec: agentjob.Spec{ID: "g"}, State: agentjob.State{Status: agentjob.Done}},
		{Spec: agentjob.Spec{ID: "h"}, State: agentjob.State{Status: agentjob.Paused}},
	}
	h := holdCounts(jobs)
	if h.Photo != 2 || h.Ready != 1 || h.Running != 2 || h.Failed != 1 {
		t.Errorf("holdCounts = %+v, want photo=2 ready=1 running=2 failed=1", h)
	}
}

// TestGatherMachine probes the panel against fake engine/art/exporter
// endpoints: everything up, brain healthy, no window, VRAM reported.
func TestGatherMachineAllUp(t *testing.T) {
	brain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"models":[{"name":"/opt/jarvis-engine/models/jarvis-brain.gguf"}]}`))
	}))
	defer brain.Close()
	igpu := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"models":[{"name":"/opt/jarvis-igpu/models/jarvis-igpu.gguf"}]}`))
	}))
	defer igpu.Close()
	art := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Down like it is outside a window: connection refused is the real
		// case, but a 503 stands in for "no model".
		http.Error(w, "no model", http.StatusServiceUnavailable)
	}))
	defer art.Close()
	nvidia := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("nvidia_gpu_mem_used_mb {gpu=\"0\"} 20376\nnvidia_gpu_mem_total_mb {gpu=\"0\"} 24564\n"))
	}))
	defer nvidia.Close()

	conf := t.TempDir()
	s := &Server{
		historyPath: filepath.Join(conf, "jobs.jsonl"),
		engineURL:   brain.URL,
		igpuURL:     igpu.URL,
		artURL:      art.URL,
		nvidiaURL:   nvidia.URL,
		windowPath:  filepath.Join(conf, "swap-window.json"),
		swapLog:     filepath.Join(conf, "swap.log"),
		httpClient:  &http.Client{},
	}

	st := s.gatherMachine()
	if st.Swap != "brain running" || st.SwapTone != "ok" {
		t.Errorf("Swap = %q (%s), want brain running/ok", st.Swap, st.SwapTone)
	}
	if st.VRAM == nil || st.VRAM.UsedMB != 20376 || st.VRAM.TotalMB != 24564 {
		t.Errorf("VRAM = %+v, want 20376/24564", st.VRAM)
	}
	if len(st.Engines) != 4 {
		t.Fatalf("len(Engines) = %d, want 4 (brain, igpu, art, voice)", len(st.Engines))
	}
	if st.Engines[0].State != "up" || st.Engines[0].Model != "jarvis-brain" {
		t.Errorf("brain card = %+v, want up/jarvis-brain", st.Engines[0])
	}
	if st.Engines[1].State != "up" || st.Engines[1].Model != "jarvis-igpu" {
		t.Errorf("igpu card = %+v, want up/jarvis-igpu", st.Engines[1])
	}
	if st.Engines[2].State != "idle" {
		t.Errorf("art card = %+v, want idle", st.Engines[2])
	}
	// The voice card is on the panel now: nothing up, no window — closed,
	// and its caption must not claim a loaded model.
	if v := st.Engines[3]; v.State != "closed" || v.Label == "loaded model" {
		t.Errorf("voice card = %+v, want closed with a non-'loaded model' label", v)
	}
	for _, e := range st.Engines {
		if e.Label == "" {
			t.Errorf("card %q has no label", e.Name)
		}
	}
}

// TestGatherMachinePhotoWindow: brain down, swap window state open, art up
// — the headline must read as a swap window, not a failure.
func TestGatherMachinePhotoWindow(t *testing.T) {
	brain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "refused", http.StatusServiceUnavailable)
	}))
	defer brain.Close()
	art := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"ok","model":"z-image-turbo","loaded":true}`))
	}))
	defer art.Close()

	conf := t.TempDir()
	if err := os.WriteFile(filepath.Join(conf, "swap-window.json"),
		[]byte(`{"for":["image.generate"],"reason":"queued GPU work","opened_at":"2026-11-07T22:15:03Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Server{
		historyPath: filepath.Join(conf, "jobs.jsonl"),
		engineURL:   brain.URL,
		igpuURL:     "http://127.0.0.1:1", // down: not part of the assertion
		artURL:      art.URL,
		nvidiaURL:   "http://127.0.0.1:1",
		windowPath:  filepath.Join(conf, "swap-window.json"),
		swapLog:     filepath.Join(conf, "swap.log"),
		httpClient:  &http.Client{},
	}

	st := s.gatherMachine()
	if st.Swap != "swap window open" || st.SwapTone != "warn" {
		t.Errorf("Swap = %q (%s), want swap window open/warn", st.Swap, st.SwapTone)
	}
	if st.SwapDetail != "2026-11-07 22:15 UTC — for image.generate — z-image-turbo on the 4090" {
		t.Errorf("SwapDetail = %q", st.SwapDetail)
	}
	if st.Engines[0].State != "swapped" {
		t.Errorf("brain card state = %q, want swapped", st.Engines[0].State)
	}
	if st.Engines[2].State != "up" || st.Engines[2].Model != "z-image-turbo" {
		t.Errorf("art card = %+v, want up/z-image-turbo", st.Engines[2])
	}
}

// TestProbeResourced: the broker's /state becomes the Machine view's
// window card, the per-device lease list and the capability queue
// depths (EVB-30) — grouped, sorted, and with the in-flight depth from
// the snapshot.
func TestProbeResourced(t *testing.T) {
	state := `{
	  "leases": [
	    {"holder":"brain","device":"gpu","vram_mb":17600,"since":"2026-11-12T10:00:00Z"},
	    {"holder":"capworker:image.generate","capability":"image.generate","device":"gpu","vram_mb":12288,"since":"2026-11-12T10:05:00Z"},
	    {"holder":"capworker:llm.small","capability":"llm.small","device":"igpu","vram_mb":5500,"since":"2026-11-12T10:06:00Z"}
	  ],
	  "window": {
	    "open": true,
	    "for": ["image.generate"],
	    "opened_at": "2026-11-12T10:04:00Z",
	    "reason": "queued work on image.generate with the brain idle",
	    "cap_depths": {"image.generate": 1, "llm.small": 0}
	  }
	}`
	res := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/state" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(state))
	}))
	defer res.Close()

	s := &Server{resourcedURL: res.URL, httpClient: &http.Client{}}
	p := s.probeResourced()
	if p == nil {
		t.Fatal("probeResourced = nil")
	}
	if !p.Window.Open || len(p.Window.For) != 1 || p.Window.For[0] != "image.generate" {
		t.Errorf("window = %+v, want open for image.generate", p.Window)
	}
	if p.Window.Reason != "queued work on image.generate with the brain idle" {
		t.Errorf("window reason = %q", p.Window.Reason)
	}
	if p.Window.Age == "" {
		t.Error("open window must carry an age")
	}
	if len(p.Leases) != 2 || p.Leases[0].Device != "gpu" || len(p.Leases[0].Leases) != 2 ||
		p.Leases[1].Device != "igpu" || len(p.Leases[1].Leases) != 1 {
		t.Fatalf("leases = %+v, want gpu(2) then igpu(1)", p.Leases)
	}
	if p.Leases[0].Leases[0].Holder != "brain" || p.Leases[0].Leases[1].Capability != "image.generate" {
		t.Errorf("gpu leases = %+v", p.Leases[0].Leases)
	}
	if len(p.CapDepths) != 2 || p.CapDepths[0].Cap != "image.generate" || p.CapDepths[0].Depth != 1 ||
		p.CapDepths[1].Cap != "llm.small" || p.CapDepths[1].Depth != 0 {
		t.Errorf("cap depths = %+v, want image.generate:1 then llm.small:0", p.CapDepths)
	}

	// A closed window still reports the last decision's reason.
	res2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"window":{"open":false,"reason":"drained (all capability queues empty)"}}`))
	}))
	defer res2.Close()
	s2 := &Server{resourcedURL: res2.URL, httpClient: &http.Client{}}
	p2 := s2.probeResourced()
	if p2 == nil || p2.Window.Open || !p2.Window.Up ||
		p2.Window.Reason != "drained (all capability queues empty)" {
		t.Errorf("closed window = %+v, want up/closed with the last reason", p2)
	}

	// resourced down: the probe degrades to nil, not an error.
	s3 := &Server{resourcedURL: "http://127.0.0.1:1", httpClient: &http.Client{}}
	if got := s3.probeResourced(); got != nil {
		t.Errorf("probeResourced(down) = %+v, want nil", got)
	}
}

// TestProbeResourcedQueued: the lease FIFO (/state "queued") rides the
// lease card after each device's granted leases, marked with its wait
// age — a worker queued for a grant that may never come (the brain holds
// the GPU) is otherwise invisible while the queue depths read 0.
func TestProbeResourcedQueued(t *testing.T) {
	state := `{
	  "leases": [
	    {"holder":"brain","device":"gpu","vram_mb":24176,"since":"2026-12-14T03:25:15Z"},
	    {"holder":"echo@cpu/cap-echo","capability":"echo","device":"cpu","vram_mb":0,"since":"2026-12-14T03:25:47Z"}
	  ],
	  "queued": [
	    {"holder":"llm.small@gpu/llm-small-worker","capability":"llm.small","device":"gpu","vram_mb":5500,"queued_at":"2026-12-14T03:25:34Z"},
	    {"holder":"image.describe@gpu/image-describe-worker","capability":"image.describe","device":"gpu","vram_mb":3244,"queued_at":"2026-12-14T03:25:47Z"}
	  ],
	  "window": {"open":false,"reason":"no queued GPU work"}
	}`
	res := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(state))
	}))
	defer res.Close()

	s := &Server{resourcedURL: res.URL, httpClient: &http.Client{}}
	p := s.probeResourced()
	if p == nil {
		t.Fatal("probeResourced = nil")
	}
	if len(p.Leases) != 2 || p.Leases[0].Device != "cpu" || p.Leases[1].Device != "gpu" {
		t.Fatalf("leases = %+v, want cpu then gpu (alphabetical)", p.Leases)
	}
	gpu := p.Leases[1].Leases
	if len(gpu) != 3 {
		t.Fatalf("gpu leases = %+v, want brain + 2 queued", gpu)
	}
	if gpu[0].Holder != "brain" || !gpu[0].QueuedAt.IsZero() {
		t.Errorf("gpu[0] = %+v, want the granted brain lease", gpu[0])
	}
	if gpu[1].Capability != "llm.small" || gpu[1].QueuedAt.IsZero() || gpu[1].QueuedFor == "" {
		t.Errorf("gpu[1] = %+v, want a marked queued lease with a wait age", gpu[1])
	}
	if gpu[2].Capability != "image.describe" || gpu[2].QueuedAt.IsZero() {
		t.Errorf("gpu[2] = %+v, want a marked queued lease", gpu[2])
	}
}

// TestWaitingBrainJobs: every waiting job shows — whatever driver parked it
// — oldest wait first, each with its age, what it waits on and the deadline
// left. The age falls back to the round's claim time when the park path did
// not set waiting_since, marked approximate; a wait past waitStaleAfter is
// flagged stale and sorts ahead; a band past waitingPanelMax ends in a
// count row, not a silently dropped job.
func TestWaitingBrainJobs(t *testing.T) {
	now := time.Now()
	since := now.Add(-45 * time.Second).UTC().Format(time.RFC3339)
	jobs := []agentjob.Job{
		{Spec: agentjob.Spec{ID: "j1", Title: "make a photo", WaitOn: []string{"j1-img-1"}},
			State: agentjob.State{Status: agentjob.Waiting, WaitingSince: since, WaitNote: "image in flight"}},
		{Spec: agentjob.Spec{ID: "j2", Driver: "sonnet", WaitOn: []string{"x"}},
			State: agentjob.State{Status: agentjob.Waiting, WaitingSince: since}},
		{Spec: agentjob.Spec{ID: "j3"}, State: agentjob.State{Status: agentjob.Ready}},
	}
	out := waitingBrainJobs(jobs, now)
	if len(out) != 2 {
		t.Fatalf("waitingBrainJobs = %+v, want both waiting jobs (any driver), the ready one out", out)
	}
	if out[0].WaitAge != "45s" || out[0].WaitNote != "image in flight" {
		t.Errorf("j1 row = %+v, want waited 45s with the note", out[0])
	}
	if out[0].AgeApprox {
		t.Errorf("j1 age %q marked approximate, want the exact park time", out[0].WaitAge)
	}
	// A non-local driver is shown too, tagged with its driver.
	if out[1].ID != "j2" || out[1].Driver != "sonnet" {
		t.Errorf("j2 row = %+v, want the sonnet-driver wait shown and tagged", out[1])
	}
	if len(out[0].WaitOn) != 1 || out[0].WaitOn[0] != "j1-img-1" {
		t.Errorf("j1 wait_on = %v", out[0].WaitOn)
	}
	// A waiting job with no WaitOn renders a placeholder, not nothing.
	blank := waitingBrainJobs([]agentjob.Job{
		{Spec: agentjob.Spec{ID: "j9"}, State: agentjob.State{Status: agentjob.Waiting}},
	}, now)
	if len(blank) != 1 || len(blank[0].WaitOn) != 1 || blank[0].WaitOn[0] != "—" {
		t.Errorf("no-wait_on job = %+v, want the — placeholder", blank)
	}
	// No WaitingSince but a claim time — the loop driver's child/approval/
	// operation waits park exactly like this: the age comes from the claim
	// and says so, instead of the row carrying no age at all.
	claimed := now.Add(-3 * time.Hour).UTC().Format(time.RFC3339)
	dl := now.Add(7 * 24 * time.Hour)
	parked := waitingBrainJobs([]agentjob.Job{
		{Spec: agentjob.Spec{ID: "j8", Driver: "loop", WaitOn: []string{"c1"}, WaitUntil: &dl},
			State: agentjob.State{Status: agentjob.Waiting, ClaimedAt: claimed, WaitReason: agentjob.WaitChild}},
	}, now)
	if len(parked) != 1 {
		t.Fatalf("parked job = %+v, want one row", parked)
	}
	if parked[0].WaitAge != "~3h0m" || !parked[0].AgeApprox {
		t.Errorf("parked age = %q approx=%v, want ~3h0m marked approximate", parked[0].WaitAge, parked[0].AgeApprox)
	}
	if parked[0].Reason != agentjob.WaitChild || parked[0].Driver != "loop" {
		t.Errorf("parked row = %+v, want the wait reason and driver carried", parked[0])
	}
	if !strings.HasPrefix(parked[0].WaitRemaining, "in ") {
		t.Errorf("parked remaining = %q, want a time left", parked[0].WaitRemaining)
	}

	// Neither timestamp: the age is "?" — the row claims no timing.
	mystery := waitingBrainJobs([]agentjob.Job{
		{Spec: agentjob.Spec{ID: "j7"}, State: agentjob.State{Status: agentjob.Waiting}},
	}, now)
	if len(mystery) != 1 || mystery[0].WaitAge != "?" {
		t.Errorf("no-timestamp job = %+v, want a ? age", mystery)
	}

	// Oldest wait first, and a wait past waitStaleAfter is flagged stale and
	// sorts ahead of a newer one.
	fresh := now.Add(-10 * time.Minute).UTC().Format(time.RFC3339)
	stale := now.Add(-72 * time.Hour).UTC().Format(time.RFC3339)
	band := waitingBrainJobs([]agentjob.Job{
		{Spec: agentjob.Spec{ID: "new"}, State: agentjob.State{Status: agentjob.Waiting, WaitingSince: fresh}},
		{Spec: agentjob.Spec{ID: "old"}, State: agentjob.State{Status: agentjob.Waiting, WaitingSince: stale}},
	}, now)
	if len(band) != 2 || band[0].ID != "old" || band[1].ID != "new" {
		t.Fatalf("band = %+v, want the older wait first", band)
	}
	if !band[0].Stale || band[1].Stale {
		t.Errorf("stale flags = %v/%v, want only the 72h wait flagged", band[0].Stale, band[1].Stale)
	}

	// A band past the cap ends in an "… and N more" count row.
	many := make([]agentjob.Job, 0, waitingPanelMax+5)
	for i := 0; i < waitingPanelMax+5; i++ {
		many = append(many, agentjob.Job{
			Spec:  agentjob.Spec{ID: fmt.Sprintf("job-%02d", i)},
			State: agentjob.State{Status: agentjob.Waiting, WaitingSince: since},
		})
	}
	capped := waitingBrainJobs(many, now)
	if len(capped) != waitingPanelMax+1 {
		t.Fatalf("capped band = %d rows, want %d (the cap plus the count row)", len(capped), waitingPanelMax+1)
	}
	if last := capped[waitingPanelMax]; !last.Overflow || last.WaitAge != "" {
		t.Errorf("last row = %+v, want the overflow count", last)
	}
}

// TestMachineWaitingCardRendersAge: the waiting card carries an age on every
// row — the exact park time when the store has it, the round's claim time
// marked "~" when it does not — and flags a wait past waitStaleAfter. The
// card is the dashboard's only surface for jobs parked on work they cannot
// finish themselves, so a row with no age is the row an operator cannot
// judge ("has this been stuck an hour or a month?").
func TestMachineWaitingCardRendersAge(t *testing.T) {
	now := time.Now()
	claimed := now.Add(-80 * time.Hour)
	tmpl, err := template.New("machine-section").Funcs(jobLogFuncs()).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	data := MachineState{
		Swap: "brain running", SwapTone: "ok",
		Waiting: waitingBrainJobs([]agentjob.Job{
			{Spec: agentjob.Spec{ID: "stale-ask", Title: "verify TTS", Driver: "local", WaitOn: []string{"owner-tts-ears"}},
				State: agentjob.State{Status: agentjob.Waiting, ClaimedAt: claimed.Format(time.RFC3339), WaitReason: agentjob.WaitUser}},
			{Spec: agentjob.Spec{ID: "fresh-child", Driver: "loop"},
				State: agentjob.State{Status: agentjob.Waiting,
					WaitingSince: now.Add(-5 * time.Minute).Format(time.RFC3339), WaitReason: agentjob.WaitChild}},
		}, now),
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "machine-section", data); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"Waiting jobs",
		"stale-ask · waited ~3d8h", // claim-time fallback, marked approximate
		"fresh-child · waited 5m",  // exact park time
		"· user (local) ·",         // the reason and the driver, so the band is readable
	} {
		if !strings.Contains(out, want) {
			t.Errorf("machine card lacks %q", want)
		}
	}
	// Exactly one row is flagged stale: the 80h one, not the 5m one.
	if n := strings.Count(out, "meas-stale"); n != 1 {
		t.Errorf("meas-stale appears %d times, want 1 (only the 80h wait)", n)
	}
	// The stale row also carries the deadline state, so "no deadline" is
	// visible rather than inferred from its absence.
	if !strings.Contains(out, "no deadline") {
		t.Errorf("machine card lacks the no-deadline state")
	}
}

// TestGatherMachineWithResourced: the broker's window view wins over the
// state file — the headline shows the broker's reason and the window
// card carries the open state (EVB-30).
func TestGatherMachineWithResourced(t *testing.T) {
	brain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "refused", http.StatusServiceUnavailable)
	}))
	defer brain.Close()
	res := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/state" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"leases":[],"window":{"open":true,"for":["image.generate"],"opened_at":"2026-11-12T10:04:00Z","reason":"queued work","cap_depths":{"image.generate":1}}}`))
	}))
	defer res.Close()

	conf := t.TempDir()
	s := &Server{
		historyPath:  filepath.Join(conf, "jobs.jsonl"),
		engineURL:    brain.URL,
		igpuURL:      "http://127.0.0.1:1",
		artURL:       "http://127.0.0.1:1",
		nvidiaURL:    "http://127.0.0.1:1",
		resourcedURL: res.URL,
		windowPath:   filepath.Join(conf, "swap-window.json"), // no file: broker view alone
		swapLog:      filepath.Join(conf, "swap.log"),
		httpClient:   &http.Client{},
	}

	st := s.gatherMachine()
	if st.Swap != "swap window open" || st.SwapTone != "warn" {
		t.Errorf("Swap = %q (%s), want swap window open/warn", st.Swap, st.SwapTone)
	}
	if st.SwapDetail != "for image.generate — queued work" {
		t.Errorf("SwapDetail = %q, want the broker's for+reason", st.SwapDetail)
	}
	if st.Window == nil || !st.Window.Open || st.Window.Age == "" {
		t.Errorf("Window = %+v, want open with an age", st.Window)
	}
	if len(st.CapDepths) != 1 || st.CapDepths[0].Cap != "image.generate" || st.CapDepths[0].Depth != 1 {
		t.Errorf("CapDepths = %+v", st.CapDepths)
	}
}

func TestShortDur(t *testing.T) {
	cases := map[time.Duration]string{
		-5 * time.Second:            "0s",
		45 * time.Second:            "45s",
		12 * time.Minute:            "12m",
		2*time.Hour + 3*time.Minute: "2h3m",
	}
	for in, want := range cases {
		if got := shortDur(in); got != want {
			t.Errorf("shortDur(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestParseMemInfoKB(t *testing.T) {
	content := "MemTotal:       264547308 kB\nMemFree:         1024 kB\nMemAvailable:   42312140 kB\n"
	total, avail, ok := parseMemInfoKB(content)
	if !ok || total != 264547308 || avail != 42312140 {
		t.Errorf("parseMemInfoKB = (%d, %d, %v)", total, avail, ok)
	}
	if _, _, ok := parseMemInfoKB("MemTotal:       264547308 kB\n"); ok {
		t.Error("missing MemAvailable must not be ok")
	}
	if _, _, ok := parseMemInfoKB(""); ok {
		t.Error("empty content must not be ok")
	}
}

func TestParseLoadAvg(t *testing.T) {
	l1, l5, l15, ok := parseLoadAvg("1.07 2.31 3.02 1/1234 5678\n")
	if !ok || l1 != 1.07 || l5 != 2.31 || l15 != 3.02 {
		t.Errorf("parseLoadAvg = (%v, %v, %v, %v)", l1, l5, l15, ok)
	}
	if _, _, _, ok := parseLoadAvg("1.07 2.31"); ok {
		t.Error("short content must not be ok")
	}
	if _, _, _, ok := parseLoadAvg("x y z"); ok {
		t.Error("non-numeric must not be ok")
	}
}

func TestProbeHost(t *testing.T) {
	s := &Server{historyPath: filepath.Join(t.TempDir(), "jobs.jsonl")}
	h := s.probeHost()
	if h == nil {
		t.Skip("no /proc — not running on Linux")
	}
	if h.RAMTotalGB <= 0 || h.RAMAvailGB <= 0 {
		t.Errorf("RAM = %+v, want positive totals", h)
	}
	if h.Load1 < 0 || h.Load15 < 0 {
		t.Errorf("load = %+v", h)
	}
	if h.DiskTotalGB <= 0 || h.DiskFreeGB <= 0 || h.DiskFreeGB > h.DiskTotalGB {
		t.Errorf("disk = %+v, want free/total in (0, total]", h)
	}
}

// TestVoiceCardState: the three readings of the voice-call engines. They
// are compose profile "voice" — never started by `docker compose up -d` —
// so closed is the normal idle state, and the only loud case is a voice
// window open with no engine answering.
func TestVoiceCardState(t *testing.T) {
	up := &machineVoice{Up: true, Engine: "moshi"}
	closed := &machineVoice{}

	if c := voiceCardState(up, nil); c.State != "up" || c.Model != "moshi" {
		t.Errorf("engine up: %+v, want up/moshi", c)
	}
	// No window at all: idle by design, not a failure.
	if c := voiceCardState(closed, nil); c.State != "closed" {
		t.Errorf("no window: %+v, want closed", c)
	}
	// A window open for something else (a photo batch) is not the voice
	// path's business — still closed, not warn.
	if c := voiceCardState(closed, []string{"image.generate"}); c.State != "closed" {
		t.Errorf("photo window: %+v, want closed", c)
	}
	// The one bad case: a voice window is open and nothing answered.
	if c := voiceCardState(closed, []string{"voice"}); c.State != "warn" {
		t.Errorf("voice window, no engine: %+v, want warn", c)
	}
}

// TestProbeVoiceNamesTheEngineThatAnswered: moshi has no /health, a 2xx on
// "/" is its readiness signal, so the probe must not require one shape.
func TestProbeVoiceNamesTheEngineThatAnswered(t *testing.T) {
	moshi := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("<html>moshi</html>"))
	}))
	defer moshi.Close()
	conf := t.TempDir()
	s := &Server{
		historyPath:    filepath.Join(conf, "jobs.jsonl"),
		voiceMoshiURL:  moshi.URL,
		voiceEngineURL: "http://127.0.0.1:1", // refused
		voiceChatURL:   "http://127.0.0.1:2", // refused
		httpClient:     &http.Client{},
	}
	v := s.probeVoice()
	if !v.Up || v.Engine != "moshi" {
		t.Errorf("probeVoice = %+v, want up/moshi", v)
	}

	// Nothing up: closed, not an error.
	s2 := &Server{
		historyPath:    filepath.Join(conf, "jobs.jsonl"),
		voiceMoshiURL:  "http://127.0.0.1:3",
		voiceEngineURL: "http://127.0.0.1:1",
		voiceChatURL:   "http://127.0.0.1:2",
		httpClient:     &http.Client{},
	}
	if v := s2.probeVoice(); v.Up {
		t.Errorf("probeVoice with nothing up = %+v, want down", v)
	}
}

// TestMachineSectionRendersVoiceCard: the rendered section carries the voice
// card and no card claims "loaded model" while it is not up.
func TestMachineSectionRendersVoiceCard(t *testing.T) {
	tmpl, err := template.New("index.html").Funcs(jobLogFuncs()).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	st := MachineState{
		Swap: "brain running", SwapTone: "ok",
		Engines: []machineEngine{
			{Name: "Brain (4090)", State: "up", Model: "jarvis-brain", Label: "loaded model"},
			{Name: "Art (4090)", State: "idle", Label: "not loaded — idle outside a window"},
			{Name: "Voice call", State: "closed", Model: "closed", Label: "idle by design"},
		},
		Hold: machineHold{},
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "machine-section", st); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, w := range []string{"Voice call", "machine-closed", "idle by design", "not loaded — idle outside a window", ">closed<"} {
		if !strings.Contains(out, w) {
			t.Errorf("machine section lacks %q", w)
		}
	}
	// The closed card must not render as a failure — "down" is the red
	// state, and an engine that is idle by design is not one.
	if strings.Contains(out, ">down<") {
		t.Error("machine section renders a closed voice card as \"down\"")
	}
	if n := strings.Count(out, "loaded model"); n != 1 {
		t.Errorf("\"loaded model\" appears %d times, want 1 (only the up card)", n)
	}
}

// The named probes are the reuse surface for the Machines view; they take the
// client and deadline from the caller instead of the Server, so test them
// directly as well as through the panel's thin wrappers.
func TestNamedProbes(t *testing.T) {
	res := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/state":
			w.Write([]byte(`{"leases":[{"holder":"brain","device":"gpu","vram_mb":17600}],
				"window":{"open":false,"reason":"idle"}}`))
		case "/slots":
			w.Write([]byte(`[{"id":0,"is_processing":true,"n_ctx":262144,"n_prompt_tokens":31200},
				{"id":1,"is_processing":false,"n_ctx":0,"n_prompt_tokens":0}]`))
		case "/metrics":
			w.Write([]byte("nvidia_gpu_mem_used_mb {gpu=\"0\"} 20376\nnvidia_gpu_mem_total_mb {gpu=\"0\"} 24564\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer res.Close()
	hc := &http.Client{}

	p, err := probeResourcedState(context.Background(), hc, res.URL, probeTimeout)
	if err != nil {
		t.Fatalf("probeResourcedState: %v", err)
	}
	// Up means resourced answered (the panel's degrade flag), not that the
	// window is open.
	if !p.Window.Up || p.Window.Open || p.Window.Reason != "idle" || len(p.Leases) != 1 {
		t.Errorf("probe = %+v", p)
	}

	slotsOut, err := probeEngineSlots(context.Background(), hc, res.URL, probeTimeout)
	if err != nil {
		t.Fatalf("probeEngineSlots: %v", err)
	}
	if len(slotsOut) != 2 || !slotsOut[0].IsProcessing || slotsOut[0].NContext != 262144 ||
		slotsOut[0].NPromptTokens != 31200 || slotsOut[1].IsProcessing {
		t.Errorf("slots = %+v", slotsOut)
	}

	vram, err := probeGPUExporter(context.Background(), hc, res.URL, probeTimeout)
	if err != nil || vram == nil || vram.UsedMB != 20376 || vram.TotalMB != 24564 {
		t.Errorf("probeGPUExporter = %+v, %v", vram, err)
	}

	// A dead endpoint is an error from the named probe, and the panel
	// wrapper still degrades to nil.
	dead := "http://127.0.0.1:1"
	if _, err := probeResourcedState(context.Background(), hc, dead, probeTimeout); err == nil {
		t.Error("probeResourcedState on a dead endpoint = nil error")
	}
	if _, err := probeEngineSlots(context.Background(), hc, dead, probeTimeout); err == nil {
		t.Error("probeEngineSlots on a dead endpoint = nil error")
	}
	if v, err := probeGPUExporter(context.Background(), hc, dead, probeTimeout); err == nil || v != nil {
		t.Errorf("probeGPUExporter on a dead endpoint = %v, %v", v, err)
	}
	if (&Server{nvidiaURL: dead, httpClient: hc}).probeVRAM() != nil {
		t.Error("probeVRAM on a dead endpoint must be nil")
	}
}

// TestProbeEngineSlotsAuth: Strata's /slots requires the configured Bearer
// key, while the llama.cpp form remains unauthenticated.
func TestProbeEngineSlotsAuth(t *testing.T) {
	const token = "test-engine-key"
	res := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	defer res.Close()
	hc := &http.Client{}

	got, err := probeEngineSlotsAuth(context.Background(), hc, res.URL, token, probeTimeout)
	if err != nil {
		t.Fatalf("probeEngineSlotsAuth: %v", err)
	}
	if len(got) != 1 || !got[0].IsProcessing || got[0].NContext != 262144 || got[0].NPromptTokens != 77 {
		t.Errorf("slots = %+v, want the authenticated slot", got)
	}
	if _, err := probeEngineSlots(context.Background(), hc, res.URL, probeTimeout); err == nil {
		t.Error("unauthenticated probeEngineSlots unexpectedly succeeded")
	} else if !strings.Contains(err.Error(), "status 401") {
		t.Errorf("unauthenticated probe error = %v, want status 401", err)
	}
}

// TestProbeModesReadsFlagStore: the Modes card reads the same Redis keys
// the Discord !commands and the jarvis-jobs CLI write, so a switch the
// owner flipped shows up without a second source of truth. A missing key
// reads off (the store's safe default), and the companions come through.
func TestProbeModesReadsFlagStore(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rdb.Close() })
	s := &Server{redis: rdb}

	// Empty store: all three off, nothing unavailable.
	st := s.probeModes()
	if st == nil || st.Unavailable != "" {
		t.Fatalf("empty store: %+v", st)
	}
	if st.AutoMode || st.FullAuto || st.KeepGoing {
		t.Errorf("empty store reads on: %+v", st)
	}

	mr.Set("nobrakes:full_auto", "on")
	mr.Set("nobrakes:full_auto_reviewer", "sonnet")
	mr.Set("nobrakes:auto_mode", "off")
	st = s.probeModes()
	if !st.FullAuto {
		t.Error("full_auto=on not read")
	}
	if st.Reviewer != "sonnet" {
		t.Errorf("reviewer = %q, want sonnet", st.Reviewer)
	}
	if st.AutoMode {
		t.Error("auto_mode=off read as on")
	}

	// A corrupt value is off, never a guess (the store's rule).
	mr.Set("nobrakes:keep_going", "maybe")
	if s.probeModes().KeepGoing {
		t.Error("corrupt keep_going read as on")
	}
}

// TestProbeModesWithoutRedis: no flag store means the switches are
// unknown, not off — the card must say so rather than claim a state it
// never read.
func TestProbeModesWithoutRedis(t *testing.T) {
	s := &Server{}
	st := s.probeModes()
	if st == nil {
		t.Fatal("nil Modes with no redis")
	}
	if st.Unavailable == "" {
		t.Error("no-redis Modes reports no Unavailable reason")
	}
	if st.AutoMode || st.FullAuto || st.KeepGoing {
		t.Error("no-redis Modes claims a switch is on")
	}
}

// TestMachineModesCardRenders: the three switches are visible on the
// machine panel, with the on ones marked and the command names next to
// them (the owner reads this on his phone).
func TestMachineModesCardRenders(t *testing.T) {
	tmpl, err := template.New("machine-section").Funcs(jobLogFuncs()).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "machine-section", MachineState{
		Swap: "brain running", SwapTone: "ok",
		Modes: &machineModes{FullAuto: true, Reviewer: "sonnet"},
	}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"Modes",
		"full auto: on (sonnet)",
		"auto mode: off",
		"keep going: off",
		"!fullauto / !automode / !keepgoing",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("machine card lacks %q", want)
		}
	}
	// Only the on switch is marked.
	if n := strings.Count(out, "meas-on"); n != 1 {
		t.Errorf("meas-on appears %d times, want 1 (only full auto)", n)
	}

	// Unknown is not rendered as off.
	buf.Reset()
	if err := tmpl.ExecuteTemplate(&buf, "machine-section", MachineState{
		Swap: "brain running", SwapTone: "ok",
		Modes: &machineModes{Unavailable: "no flag store"},
	}); err != nil {
		t.Fatal(err)
	}
	out = buf.String()
	if !strings.Contains(out, "unknown") || !strings.Contains(out, "no flag store") {
		t.Error("unavailable Modes card does not say unknown + reason")
	}
	if strings.Contains(out, "full auto: off") {
		t.Error("unavailable Modes card claims a state it never read")
	}
}

// TestMachineLeasesCardRendersSinceVsQueued: a granted lease shows its
// hold instant as "since"; only a FIFO waiter shows "queued <age>".
// time.Time is a struct — always truthy in a template — so the old
// `{{ if $l.QueuedAt }}` sent every lease down the queued branch: granted
// leases read "queued" with an empty age and a year-1 data-at
// (0001-01-01T00:00:00Z), which the page's localiser then renders as an
// absurd date in the viewer's zone. Live evidence 2026-12-22: every lease
// on /html/machine read "queued 00:00" with data-at="0001-01-01T00:00:00Z".
func TestMachineLeasesCardRendersSinceVsQueued(t *testing.T) {
	tmpl, err := template.New("machine-section").Funcs(jobLogFuncs()).ParseFS(templatesFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 12, 22, 2, 59, 9, 0, time.UTC)
	queued := time.Date(2026, 12, 22, 8, 30, 0, 0, time.UTC)
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "machine-section", MachineState{
		Swap: "brain running", SwapTone: "ok",
		Leases: []machineDeviceLeases{
			{Device: "brain-slot", Leases: []machineLease{
				{Holder: "job:granted", Capability: "agent-round", Since: since},
				{Holder: "job:waiter", Capability: "image.generate", QueuedAt: queued, QueuedFor: "4m"},
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, `job:granted`) || !strings.Contains(out, "since <span") {
		t.Errorf("granted lease does not render as 'since': %s", out)
	}
	if !strings.Contains(out, `data-at="2026-12-22T02:59:09Z"`) {
		t.Error("granted lease lacks its since data-at")
	}
	if !strings.Contains(out, "queued 4m") || !strings.Contains(out, `data-at="2026-12-22T08:30:00Z"`) {
		t.Error("queued waiter lacks 'queued 4m' with its queued-at data-at")
	}
	if strings.Contains(out, "0001-01-01") {
		t.Error("a zero time.Time leaked into data-at — a granted lease took the queued branch")
	}
	if n := strings.Count(out, "<b>queued "); n != 1 {
		t.Errorf("'<b>queued ' appears %d times, want 1 (the waiter only)", n)
	}
}
