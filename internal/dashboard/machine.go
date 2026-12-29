// The machine panel: the state of the 4090 and what is waiting on it.
//
// The queue section shows the work, but not the machine it runs on. This
// panel answers the four things the queue cannot: which model is loaded on
// the GPU (brain, iGPU helper, art), whether a brain-swap window is in
// flight ("any changes happening"), how much VRAM is free ("what's in ram"),
// and what is on hold for the GPU ("what's on hold" — the photo batch plus
// the rest of the ready queue).
package dashboard

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"sort"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/nobrakes"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/photo"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/slots"
)

// machineEngine is one loaded-model card: what is running where.
type machineEngine struct {
	Name  string `json:"name"`
	State string `json:"state"` // up | down | idle | swapped | closed | warn
	Model string `json:"model,omitempty"`
	// Label is the card's bottom caption. It used to be the literal
	// "loaded model" on every card, which read as a claim on the idle and
	// down ones too ("Art (4090) / idle / loaded model"); each state now
	// says what it is.
	Label string `json:"label,omitempty"`
}

// machineVRAM is the 4090's video memory and power from the nvidia
// exporter.
type machineVRAM struct {
	UsedMB  int64   `json:"used_mb"`
	TotalMB int64   `json:"total_mb"`
	PowerW  float64 `json:"power_w"`
}

// machineMeasured is one entry of resourced's measured-VRAM overlay
// (EVB-28): what the capability declared in the catalog and what its
// first run actually took off the GPU. Over = the alert case (the
// catalog under-declared).
type machineMeasured struct {
	Cap        string `json:"cap"` // capability@device
	DeclaredMB int64  `json:"declared_mb"`
	MeasuredMB int64  `json:"measured_mb"`
	Over       bool   `json:"over"`
}

// FreeMB is what a photo job could take from the GPU.
func (v machineVRAM) FreeMB() int64 { return v.TotalMB - v.UsedMB }

// machineHold is the work waiting on the machine.
type machineHold struct {
	Photo   int `json:"photo"`   // photo-tagged ready jobs: the swap window's batch
	Ready   int `json:"ready"`   // the rest of the ready queue
	Running int `json:"running"` // claimed/running rounds
	Failed  int `json:"failed"`  // failed rounds still in the store
}

// machineLease is one active ledger lease (resourced GET /state): who
// holds which device's memory, and since when. Since is the instant — the
// template renders it as data-at and the page localises it for the viewer
// (the container runs UTC; a bare "15:04" in container local read 8 h off
// for the owner).
type machineLease struct {
	Holder     string    `json:"holder"`
	Owner      string    `json:"owner,omitempty"` // multi-user Jarvis (card mu-4)
	Capability string    `json:"capability,omitempty"`
	VRAMMB     int64     `json:"vram_mb"`
	Since      time.Time `json:"since"`
	// QueuedAt is non-zero for a FIFO waiter (resourced /state "queued",
	// not yet granted): a gpu worker stuck "waiting for a grant" is the
	// visible trace of a lease stall — the queue depths alone show 0.
	QueuedAt  time.Time `json:"queued_at,omitempty"`
	QueuedFor string    `json:"queued_for,omitempty"` // "17h3m" — how long it has waited
}

// machineHost is the host machine's own stats — RAM, load average and the
// disk the jarvis data lives on. /proc is not namespaced, so the dashboard
// container reads the host's values; the disk is statfs'd on the job
// store's directory (a bind mount of the host filesystem).
type machineHost struct {
	RAMTotalGB  float64 `json:"ram_total_gb"`
	RAMAvailGB  float64 `json:"ram_avail_gb"`
	Load1       float64 `json:"load1"`
	Load5       float64 `json:"load5"`
	Load15      float64 `json:"load15"`
	DiskTotalGB float64 `json:"disk_total_gb"`
	DiskFreeGB  float64 `json:"disk_free_gb"`
}

// machineDeviceLeases is the lease card's one device row (EVB-30: the
// spec asks for leases per device).
type machineDeviceLeases struct {
	Device string         `json:"device"`
	Leases []machineLease `json:"leases"`
}

// machineWindow is the broker's view of the swap window (resourced
// GET /state "window" — richer than the state file the panel already
// reads: the last decision's reason and the tick's depth snapshot).
type machineWindow struct {
	Open   bool     `json:"open"`
	For    []string `json:"for,omitempty"`
	Age    string   `json:"age,omitempty"`    // "45s" / "12m" while open
	Reason string   `json:"reason,omitempty"` // last decision's reason
	Up     bool     `json:"up"`               // /state was reachable
}

// machineCapDepth is one capability's queue depth from the broker's
// snapshot: ready count plus the in-flight (unacked) deliveries.
type machineCapDepth struct {
	Cap   string `json:"cap"`
	Depth int    `json:"depth"`
}

// machineWaiting is a job in the waiting status: what it waits on (the
// continuation's correlation ids), how long it has been waiting, and the
// note its round left.
//
// Every waiting job shows here, whatever driver parked it: the band is
// where a round leaves work it cannot finish itself, and an operator
// scanning the dashboard needs to see the whole band, not just the brain
// slice of it. Driver and Reason say whose wait it is and what it is
// blocked on.
type machineWaiting struct {
	ID     string   `json:"id"`
	Title  string   `json:"title,omitempty"`
	Driver string   `json:"driver,omitempty"`
	Reason string   `json:"reason,omitempty"` // State.WaitReason: child, approval, operation, model, user
	WaitOn []string `json:"wait_on"`
	// WaitAge is how long the job has waited. AgeApprox marks a figure that
	// is not the park time but the claim time of the round that parked it
	// (rendered with a leading "~") — see waitAgeOf.
	WaitAge       string `json:"wait_age"`
	AgeApprox     bool   `json:"age_approx,omitempty"`
	WaitRemaining string `json:"wait_remaining,omitempty"`
	// Stale marks a wait older than waitStaleAfter: parked longer than two
	// days on something that has not moved.
	Stale    bool   `json:"stale,omitempty"`
	WaitNote string `json:"wait_note,omitempty"`
	// Overflow is the "… and N more" row that ends a capped band; it carries
	// no wait data of its own.
	Overflow bool `json:"overflow,omitempty"`
}

// MachineState is the body of the machine section (GET /html/machine).
type MachineState struct {
	Swap       string            `json:"swap"`      // "brain running" | "swap window open" | "brain down"
	SwapTone   string            `json:"swap_tone"` // ok | warn | bad
	SwapDetail string            `json:"swap_detail,omitempty"`
	Engines    []machineEngine   `json:"engines"`
	Host       *machineHost      `json:"host,omitempty"`
	VRAM       *machineVRAM      `json:"vram,omitempty"`
	Measured   []machineMeasured `json:"measured,omitempty"` // resourced's VRAM overlay (EVB-28)
	Hold       machineHold       `json:"hold"`
	LastSwap   string            `json:"last_swap,omitempty"` // complete fallback, including a legacy host-local label
	// LastSwapAt is non-nil only for a writer stamp that carries its own
	// zone. The template emits it as data-at so the browser can localise the
	// real instant; legacy naive lines deliberately leave it nil.
	LastSwapAt     *time.Time `json:"last_swap_at,omitempty"`
	LastSwapDetail string     `json:"last_swap_detail,omitempty"` // direction and reason for the zoned rendering
	// The event-driven-broker half of the Machine view (EVB-30): the
	// window and queue state resourced owns, not just the swap file.
	Window    *machineWindow        `json:"window,omitempty"`
	Leases    []machineDeviceLeases `json:"leases,omitempty"`
	CapDepths []machineCapDepth     `json:"cap_depths,omitempty"`
	Waiting   []machineWaiting      `json:"waiting,omitempty"`
	// Modes is the NoBrakes control surface: the three switches the owner
	// flips with !automode / !fullauto / !keepgoing (and the CLI). They
	// decide how the loop behaves, so they belong next to the machine
	// state they change, not only in `jarvis-jobs fullauto`.
	Modes *machineModes `json:"modes,omitempty"`
}

// machineModes is the state of the three NoBrakes switches, read straight
// from the flag store (the same keys the CLI and the Discord commands
// write). All three read "off" when their key is missing — the safe
// default the store itself uses.
type machineModes struct {
	AutoMode   bool   `json:"auto_mode"`
	FullAuto   bool   `json:"full_auto"`
	KeepGoing  bool   `json:"keep_going"`
	Reviewer   string `json:"reviewer,omitempty"` // full auto's reviewer, when set
	NightlyDue string `json:"nightly,omitempty"`  // last nightly run date, when set
	// Unavailable is set when the flag store could not be read: the
	// switches are unknown, not off. The card says so instead of
	// claiming a state it never read.
	Unavailable string `json:"unavailable,omitempty"`
}

// probeTimeout bounds one machine probe. It was 2 s, but under host load 5-8
// (the 2026-12-13/14 swap-failure postmortem) a healthy-but-busy /health could
// not answer inside 2 s and the panel briefly read the engine as down. 5 s gives
// a loaded endpoint time to answer while still bounding a dead one (the section
// refreshes every 5 s and all probes run in parallel, so a dead endpoint holds
// at most one refresh, not the whole panel).
const probeTimeout = 5 * time.Second

// DivGB renders a megabyte count as gigabytes with one decimal (the VRAM
// card).
func DivGB(mb int64) string {
	return strconv.FormatFloat(float64(mb)/1024, 'f', 1, 64)
}

// swapState derives the panel's headline from the raw probes.
func swapState(brainUp, windowOpen bool, windowDetail, artModel string) (label, tone, detail string) {
	switch {
	case brainUp:
		return "brain running", "ok", ""
	case windowOpen:
		if windowDetail == "" {
			windowDetail = "brain paused for GPU work"
		}
		if artModel != "" {
			windowDetail += " — " + artModel + " on the 4090"
		}
		return "swap window open", "warn", windowDetail
	default:
		return "brain down", "bad",
			"no swap window open — the watchdog re-arms the brain at the deadline"
	}
}

// engineState is a card's state: the brain is "swapped" (expected) while a
// window is open, "down" (bad) otherwise; a plain up/down for the rest.
func engineState(up, windowOpen bool) string {
	if up {
		return "up"
	}
	if windowOpen {
		return "swapped"
	}
	return "down"
}

// engineLabel is the caption under a card's state. The panel used to print
// "loaded model" on every card, which was a false claim on the idle, swapped
// and down ones; each state now says what it actually is.
func engineLabel(state string) string {
	switch state {
	case "up":
		return "loaded model"
	case "swapped":
		return "swapped out for the window"
	case "closed":
		return "idle by design — starts only in a window"
	case "idle":
		return "not loaded — idle outside a window"
	default:
		return "not running"
	}
}

// modelDisplayName turns a /v1/models name into a card label: llama.cpp
// reports the GGUF path, and the card wants the model's name.
func modelDisplayName(name string) string {
	return strings.TrimSuffix(filepath.Base(name), ".gguf")
}

// parseVRAMMetrics extracts the first GPU's used/total VRAM and power
// draw from the nvidia exporter's Prometheus text format; nil when the
// metrics are absent.
func parseVRAMMetrics(body string) *machineVRAM {
	var used, total int64
	var power float64
	for _, line := range strings.Split(body, "\n") {
		switch {
		case strings.HasPrefix(line, "nvidia_gpu_mem_used_mb "):
			used = metricValue(line)
		case strings.HasPrefix(line, "nvidia_gpu_mem_total_mb "):
			total = metricValue(line)
		case strings.HasPrefix(line, "nvidia_gpu_power_w "):
			power = metricValueF(line)
		}
	}
	if total <= 0 {
		return nil
	}
	return &machineVRAM{UsedMB: used, TotalMB: total, PowerW: power}
}

// metricValue is the last field of a Prometheus sample line.
func metricValue(line string) int64 {
	v, _ := strconv.ParseInt(metricValueFStr(line), 10, 64)
	return v
}

// metricValueF is the last field of a Prometheus sample line as a float
// (the power sample is not integral).
func metricValueF(line string) float64 {
	v, _ := strconv.ParseFloat(metricValueFStr(line), 64)
	return v
}

func metricValueFStr(line string) string {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return "0"
	}
	return fields[len(fields)-1]
}

// swapEventDetail pulls the human detail out of a swap event line: the
// reason= field when present (it may contain nested parens), else "".
func swapEventDetail(rest string) string {
	i := strings.Index(rest, "reason=")
	if i < 0 {
		return ""
	}
	d := rest[i+len("reason="):]
	if j := strings.LastIndex(d, ")"); j >= 0 {
		d = d[:j]
	}
	d = strings.TrimSuffix(d, "===")
	d = strings.TrimRight(d, " ")
	if d == "none" {
		return ""
	}
	return d
}

// swapStampRe captures the timestamp at the head of a jarvis-swap log line.
// The writer now uses date '+%Y-%m-%dT%H:%M:%S%z' (for example -0800), while
// older lines use "YYYY-MM-DD HH:MM:SS" with no zone. Both RFC3339's colon
// offset and the writer's compact offset are accepted.
var swapStampRe = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:Z|[+-]\d{2}:?\d{2})?)\s`)
var swapStampZoneRe = regexp.MustCompile(`(?:Z|[+-]\d{2}:?\d{2})$`)

// swapLogEvent is one parsed swap event. display is the backward-compatible
// human-readable fallback; detail is the direction and reason without the
// stamp. at is meaningful only when zoned is true: a legacy naive stamp is
// host-local and must not be turned into an instant by assuming UTC.
type swapLogEvent struct {
	at      time.Time
	zoned   bool
	display string
	detail  string
}

// parseSwapStamp parses the timestamp at the head of a log line. The boolean
// reports whether the stamp carries its own zone; the second boolean reports
// whether the line had a recognised timestamp at all.
func parseSwapStamp(line string) (at time.Time, zoned, ok bool) {
	match := swapStampRe.FindStringSubmatch(line)
	if len(match) != 2 {
		return time.Time{}, false, false
	}
	stamp := match[1]
	zoned = swapStampZoneRe.MatchString(stamp)
	layouts := []string{
		"2006-01-02T15:04:05Z07:00", // RFC3339, including Z
		"2006-01-02T15:04:05Z0700",  // date +%z: -0800/+0000
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05Z0700",
		"2006-01-02 15:04:05", // legacy host-local
		"2006-01-02T15:04:05", // naive T separator, if an older writer used it
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, stamp); err == nil {
			return parsed, zoned, true
		}
	}
	return time.Time{}, false, false
}

// parseSwapLogEvent returns the last swap event in the jarvis-swap log. A
// zoned event retains its actual instant for the machine panel's data-at
// renderer; a legacy event keeps its host-local label and has no instant to
// localise. Complete lines only: "=== swap IN complete ===" is not an event.
func parseSwapLogEvent(path string) (swapLogEvent, bool) {
	f, err := os.Open(path)
	if err != nil {
		return swapLogEvent{}, false
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	const marker = "[jarvis-swap] === swap "
	for i := len(lines) - 1; i >= 0; i-- {
		at, zoned, ok := parseSwapStamp(lines[i])
		if !ok {
			continue
		}
		idx := strings.Index(lines[i], marker)
		if idx < 0 {
			continue
		}
		rest := lines[i][idx+len(marker):]
		dir := strings.Fields(rest)
		// Event lines carry a "(...)" detail group; "=== swap IN complete ==="
		// does not and must be skipped.
		if len(dir) == 0 || (dir[0] != "IN" && dir[0] != "OUT") || !strings.Contains(rest, " (") {
			continue
		}
		// Keep the old display shape for callers of parseSwapLog. In
		// particular, the zoned fallback remains "YYYY-MM-DDTHH:MM"; the
		// panel uses the separately retained instant instead of this string.
		when := ""
		if len(lines[i]) >= 16 {
			when = lines[i][:16]
		}
		display := dir[0]
		detail := dir[0]
		if when != "" {
			display = when + " " + display
		}
		if d := swapEventDetail(rest); d != "" {
			display += ": " + d
			detail += ": " + d
		}
		if !zoned {
			display += " (host-local time, not UTC)"
		}
		return swapLogEvent{at: at, zoned: zoned, display: display, detail: detail}, true
	}
	return swapLogEvent{}, false
}

// parseSwapLog returns the last swap event in the jarvis-swap log, formatted
// as "YYYY-MM-DD HH:MM IN|OUT[: reason]"; "" when the log has none. Legacy
// naive stamps are labelled host-local; zoned stamps are not mislabelled.
func parseSwapLog(path string) string {
	event, ok := parseSwapLogEvent(path)
	if !ok {
		return ""
	}
	return event.display
}

// swapWindowState reads the state file jarvis-swap writes next to
// swap.log when a window is open: {"for":[...],"reason":"...","opened_at":
// "RFC3339"} (EVB-27 — the window is driven by resourced, not the
// queue watcher's old $CONF/photo-window marker). It reports whether the
// window is open and a one-line detail (when it opened, and the
// capabilities it serves). A file that exists but does not parse still
// counts as open: it was written early by `out`, and a truncated read
// should read "window", not "brain down".
func swapWindowState(path string) (open bool, detail string) {
	open, detail, _ = readSwapWindow(path)
	return open, detail
}

// readSwapWindow is swapWindowState plus the capabilities the window
// serves, which the voice-call card needs (a window open for a photo batch
// is not a voice window).
func readSwapWindow(path string) (open bool, detail string, forList []string) {
	b, err := os.ReadFile(path)
	if err != nil || len(bytes.TrimSpace(b)) == 0 {
		return false, "", nil
	}
	var st struct {
		For      []string `json:"for"`
		OpenedAt string   `json:"opened_at"`
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return true, "", nil
	}
	forList = st.For
	if t, err := time.Parse(time.RFC3339, st.OpenedAt); err == nil {
		// opened_at is a UTC instant written by the controller (date -u).
		// Label it — this degraded-path string has no data-at hook, and an
		// unlabeled UTC time read 8 h off for the owner (host is PST).
		detail = t.UTC().Format("2006-01-02 15:04") + " UTC"
	}
	if len(st.For) > 0 {
		if detail != "" {
			detail += " — "
		}
		detail += "for " + strings.Join(st.For, ", ")
	}
	return true, detail, forList
}

// holdCounts sums the ready/running/failed jobs by kind; photo-tagged ready
// jobs count separately (they are the swap window's batch, not the band
// queue).
func holdCounts(jobs []agentjob.Job) machineHold {
	var h machineHold
	for _, j := range jobs {
		switch j.Status {
		case agentjob.Ready:
			if j.HasTag(photo.Tag) {
				h.Photo++
			} else {
				h.Ready++
			}
		case agentjob.Claimed, agentjob.Running:
			h.Running++
		case agentjob.Failed:
			h.Failed++
		}
	}
	return h
}

// getProbeBody is the shared probe request: GET url under ctx, body capped
// at 1 MiB — these are small JSON/metrics payloads, never transcripts. The
// caller owns the deadline (see probeTimeout); the client is passed in so a
// caller with its own transport (the Server's, which tests swap) stays
// usable from a package-level probe.
func getProbeBody(ctx context.Context, hc *http.Client, url string) (string, error) {
	return getProbeBodyAuth(ctx, hc, url, "")
}

// getProbeBodyAuth is getProbeBody with an optional Bearer token. Strata's
// /slots is Bearer-gated; an empty token leaves the llama.cpp probes unchanged.
func getProbeBodyAuth(ctx context.Context, hc *http.Client, url, token string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: status %d", url, res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// getBody fetches url with the Server's client and the probe deadline.
func (s *Server) getBody(url string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	return getProbeBody(ctx, s.httpClient, url)
}

// loadEngineAuthKey reads the brain's Bearer key (Strata, 2026-12-08): the
// file named by ENGINE_AUTH_FILE, default the read-only mount of
// /var/lib/jarvis/engine/strata-api-key. Empty when absent — the llama.cpp
// rollback engine needs no key and ignores the header.
func loadEngineAuthKey(path string) string {
	if path == "" {
		path = "/opt/strata-key/strata-api-key"
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// getBodyAuth is getBody with an optional Bearer token.
func (s *Server) getBodyAuth(url, token string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	return getProbeBodyAuth(ctx, s.httpClient, url, token)
}

// probeEngine asks one engine's /v1/models for its loaded model. The brain
// (Strata) answers OpenAI-style {"data":[{"id":...}]} behind a Bearer key;
// the llama.cpp engines answer {"models":[{"name":...}]} with no key.
func (s *Server) probeEngine(base string) (up bool, model string) {
	body, err := s.getBodyAuth(base+"/v1/models", s.engineAuthKey)
	if err != nil {
		return false, ""
	}
	var out struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		return false, ""
	}
	if len(out.Models) > 0 {
		return true, modelDisplayName(out.Models[0].Name)
	}
	if len(out.Data) > 0 {
		return true, modelDisplayName(out.Data[0].ID)
	}
	return false, ""
}

// machineVoiceEndpoint is one voice-call engine the Machine panel probes.
// The three are alternatives — VOICE_CALL_ENGINE picks one per call — but
// the panel reports which one actually answered rather than guessing from
// the env, so a leftover engine cannot masquerade as the configured one.
type machineVoiceEndpoint struct {
	Name string // as shown on the card
	URL  string // readiness URL, per the engine's own spec
}

// machineVoice is the voice-call card. The call engines (moshi, the 27B
// call engine, VoiceChat) are compose profile "voice": they never start
// with `docker compose up -d`, only inside a voice window
// (docs/voice-call.md). So "closed" is their normal idle state — and the
// panel used to hide them entirely, which read two ways wrong: during a
// voice window the engine holding ~16 GB of the 4090 was invisible while
// the brain sat there "swapped out", and idle there was nothing saying the
// voice path is armed-but-closed rather than broken.
type machineVoice struct {
	Up     bool   `json:"up"`
	Engine string `json:"engine,omitempty"` // the engine that answered
}

// voiceEndpoints are the three call engines and their readiness URLs, the
// same probes jarvis-swap status uses (scripts/jarvis-swap cmd_status).
func (s *Server) voiceEndpoints() []machineVoiceEndpoint {
	return []machineVoiceEndpoint{
		{Name: "moshi", URL: s.voiceMoshiURL + "/"},
		{Name: "call engine", URL: s.voiceEngineURL + "/health"},
		{Name: "VoiceChat", URL: s.voiceChatURL + voiceChatHealthPath},
	}
}

// voiceChatHealthPath is VoiceChat's readiness endpoint (specs/voicechat.md);
// it has no plain "/" readiness like moshi.
const voiceChatHealthPath = "/v1/realtime/health"

// probeVoice asks the call engines. moshi has no /health — a 2xx on "/"
// after load is its readiness signal (specs/moshi.md).
func (s *Server) probeVoice() *machineVoice {
	for _, ep := range s.voiceEndpoints() {
		ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.URL, nil)
		if err == nil {
			if resp, err := s.httpClient.Do(req); err == nil {
				resp.Body.Close()
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					cancel()
					return &machineVoice{Up: true, Engine: ep.Name}
				}
			}
		}
		cancel()
	}
	return &machineVoice{}
}

// voiceCardState turns the probe plus the window into the card's three
// honest readings: an engine up (a voice window is running), nothing up
// with no window (the expected idle — profile "voice", never auto-started)
// and nothing up while a window that asked for voice is open (the one case
// worth being loud about).
func voiceCardState(v *machineVoice, windowFor []string) machineEngine {
	if v != nil && v.Up {
		return machineEngine{
			Name:  "Voice call",
			State: "up",
			Model: v.Engine,
			Label: "call engine on the 4090 — brain is out for it",
		}
	}
	for _, f := range windowFor {
		if f == "voice" {
			return machineEngine{
				Name:  "Voice call",
				State: "warn",
				Model: "not up",
				Label: "a voice window is open but no call engine answered",
			}
		}
	}
	return machineEngine{
		Name:  "Voice call",
		State: "closed",
		Model: "closed",
		Label: "idle by design — compose profile \"voice\", starts only in a call window",
	}
}

// probeArt asks the art service's /health; it is only up in a photo window.
func (s *Server) probeArt() (up bool, model string) {
	body, err := s.getBody(s.artURL + "/health")
	if err != nil {
		return false, ""
	}
	var h struct {
		Status string `json:"status"`
		Model  string `json:"model"`
		Loaded bool   `json:"loaded"`
	}
	if err := json.Unmarshal([]byte(body), &h); err != nil || !h.Loaded {
		return false, ""
	}
	return true, h.Model
}

// probeVRAM reads the 4090's memory from the nvidia exporter.
func (s *Server) probeVRAM() *machineVRAM {
	vram, err := probeGPUExporter(context.Background(), s.httpClient, s.nvidiaURL, probeTimeout)
	if err != nil {
		return nil
	}
	return vram
}

// probeGPUExporter reads one nvidia-exporter's /metrics and picks out the
// first GPU's used/total VRAM and power draw (nvidia_gpu_mem_used_mb and
// friends, via parseVRAMMetrics). The exporter can answer 200 with no total
// yet, which is a nil VRAM rather than an error — the panel renders no VRAM
// card in that case.
func probeGPUExporter(ctx context.Context, hc *http.Client, baseURL string, timeout time.Duration) (*machineVRAM, error) {
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	body, err := getProbeBody(pctx, hc, baseURL+"/metrics")
	if err != nil {
		return nil, err
	}
	return parseVRAMMetrics(body), nil
}

// probeMeasured reads resourced's measured-VRAM overlay (EVB-28): the
// capabilities whose first run has measured their actual GPU footprint,
// in stable (key) order. Nil when resourced is down or has none yet.
func (s *Server) probeMeasured() []machineMeasured {
	body, err := s.getBody(s.resourcedURL + "/measured")
	if err != nil {
		return nil
	}
	var out struct {
		Measurements map[string]machineMeasured `json:"measurements"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || len(out.Measurements) == 0 {
		return nil
	}
	rows := make([]machineMeasured, 0, len(out.Measurements))
	for key, m := range out.Measurements {
		m.Cap = key
		rows = append(rows, m)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Cap < rows[j].Cap })
	return rows
}

// resourcedProbe is what the Machine view needs from the broker's
// GET /state (EVB-30): the leases grouped per device, the window state
// and the per-capability queue-depth snapshot.
type resourcedProbe struct {
	Window    machineWindow
	Leases    []machineDeviceLeases
	CapDepths []machineCapDepth
}

// probeResourced reads the broker's /state (EVB-30). Nil when resourced
// is down — the panel degrades to the swap-file view it had before.
func (s *Server) probeResourced() *resourcedProbe {
	p, err := probeResourcedState(context.Background(), s.httpClient, s.resourcedURL, probeTimeout)
	if err != nil {
		return nil
	}
	return p
}

// probeResourcedState reads resourced's GET /state (EVB-30): the granted
// leases and FIFO waiters per device, the swap-window state and the
// per-capability queue-depth snapshot. An error means the broker is
// unreachable or its body is not the shape we decode; callers degrade.
func probeResourcedState(ctx context.Context, hc *http.Client, baseURL string, timeout time.Duration) (*resourcedProbe, error) {
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	body, err := getProbeBody(pctx, hc, baseURL+"/state")
	if err != nil {
		return nil, err
	}
	var out struct {
		Leases []struct {
			Holder     string    `json:"holder"`
			Capability string    `json:"capability"`
			Device     string    `json:"device"`
			VRAMMB     int64     `json:"vram_mb"`
			Since      time.Time `json:"since"`
		} `json:"leases"`
		Queued []struct {
			Holder     string    `json:"holder"`
			Capability string    `json:"capability"`
			Device     string    `json:"device"`
			VRAMMB     int64     `json:"vram_mb"`
			QueuedAt   time.Time `json:"queued_at"`
		} `json:"queued"`
		Window struct {
			Open      bool           `json:"open"`
			For       []string       `json:"for"`
			OpenedAt  time.Time      `json:"opened_at"`
			Reason    string         `json:"reason"`
			CapDepths map[string]int `json:"cap_depths"` // the tick's depth snapshot (EVB-30)
		} `json:"window"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		return nil, fmt.Errorf("decode %s/state: %w", baseURL, err)
	}
	p := &resourcedProbe{}
	if out.Window.Open {
		p.Window = machineWindow{Open: true, For: out.Window.For, Reason: out.Window.Reason, Up: true}
		if !out.Window.OpenedAt.IsZero() {
			p.Window.Age = shortDur(time.Since(out.Window.OpenedAt))
		}
	} else {
		p.Window = machineWindow{Reason: out.Window.Reason, Up: true}
	}
	byDev := map[string]*machineDeviceLeases{}
	var order []string
	for _, l := range out.Leases {
		d, ok := byDev[l.Device]
		if !ok {
			d = &machineDeviceLeases{Device: l.Device}
			byDev[l.Device] = d
			order = append(order, l.Device)
		}
		d.Leases = append(d.Leases, machineLease{
			Holder: l.Holder, Capability: l.Capability, VRAMMB: l.VRAMMB,
			Since: l.Since,
		})
	}
	// The FIFO waiters (resourced /state "queued") ride the same card,
	// after each device's granted leases: a worker queued for a grant it
	// may never get (the brain holds the GPU, no window path for its cap)
	// is otherwise invisible — the queue depths read 0 while it waits.
	for _, q := range out.Queued {
		d, ok := byDev[q.Device]
		if !ok {
			d = &machineDeviceLeases{Device: q.Device}
			byDev[q.Device] = d
			order = append(order, q.Device)
		}
		ql := machineLease{
			Holder: q.Holder, Capability: q.Capability, VRAMMB: q.VRAMMB,
			QueuedAt: q.QueuedAt,
		}
		if !q.QueuedAt.IsZero() {
			ql.QueuedFor = shortDur(time.Since(q.QueuedAt))
		}
		d.Leases = append(d.Leases, ql)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	for _, d := range order {
		p.Leases = append(p.Leases, *byDev[d])
	}
	// The depth snapshot rides the window field (the controller's tick
	// writes both together); absent = no tick has run yet.
	var depths []machineCapDepth
	for cap, n := range out.Window.CapDepths {
		depths = append(depths, machineCapDepth{Cap: cap, Depth: n})
	}
	sort.Slice(depths, func(i, j int) bool { return depths[i].Cap < depths[j].Cap })
	p.CapDepths = depths
	return p, nil
}

// probeEngineSlots reads an engine's llama.cpp GET /slots: the parallel
// slots with their is_processing flag, context size (n_ctx) and prompt-token
// counts (the slots.SlotInfo shape the engine already serves). Unlike
// /v1/models it says whether a round is actually decoding, not just that the
// engine is up; the Machines view uses it per node.
func probeEngineSlots(ctx context.Context, hc *http.Client, baseURL string, timeout time.Duration) ([]slots.SlotInfo, error) {
	return probeEngineSlotsAuth(ctx, hc, baseURL, "", timeout)
}

// probeEngineSlotsAuth is the Strata form of probeEngineSlots: the box's
// configured Bearer key is sent only to that engine, never to a remote node.
func probeEngineSlotsAuth(ctx context.Context, hc *http.Client, baseURL, token string, timeout time.Duration) ([]slots.SlotInfo, error) {
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	body, err := getProbeBodyAuth(pctx, hc, baseURL+"/slots", token)
	if err != nil {
		return nil, err
	}
	var out []slots.SlotInfo
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		return nil, fmt.Errorf("decode %s/slots: %w", baseURL, err)
	}
	return out, nil
}

// shortDur renders a duration as the panel's short form: "45s", "12m",
// "2h3m" (the same buckets as the waiting rows).
func shortDur(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
}

// waitStaleAfter is how long a job may sit in the waiting band before the
// panel flags it. The band is where a round parks on work it cannot finish
// itself — a capability result, an owner's answer, a child task, an
// approval. A park older than this has not moved and needs a look; the
// nudge/expiry rule that would act on it is a separate proposal.
const waitStaleAfter = 48 * time.Hour

// waitingPanelMax caps the band's rows so a large waiting band cannot push
// the rest of the machine section off the page. The row past the cap is an
// "… and N more" count, not a dropped job.
const waitingPanelMax = 12

// waitingBrainJobs lists every job in the waiting status out of the cached
// job list, oldest wait first, with how long it has waited, what it waits
// on and the deadline left. Every driver is included (see machineWaiting):
// the loop driver's child/approval/operation waits are as stale-able as a
// brain yield, and hiding them left the band invisible on the dashboard.
func waitingBrainJobs(jobs []agentjob.Job, now time.Time) []machineWaiting {
	type row struct {
		w      machineWaiting
		waited time.Duration // for the oldest-first sort
		stale  bool
	}
	var rows []row
	for _, j := range jobs {
		if j.Status != agentjob.Waiting {
			continue
		}
		waited := waitDuration(j.WaitingSince, now)
		if waited == 0 {
			waited = waitDuration(j.ClaimedAt, now)
		}
		w := machineWaiting{
			ID: j.ID, Title: j.Title, Driver: j.Driver, Reason: j.WaitReason,
			WaitOn: j.WaitOn, WaitNote: j.WaitNote,
			WaitRemaining: agentjob.WaitRemaining(j, now),
		}
		w.WaitAge, w.AgeApprox = waitAgeOf(j, now)
		w.Stale = waited >= waitStaleAfter
		if len(w.WaitOn) == 0 {
			w.WaitOn = []string{"—"}
		}
		rows = append(rows, row{w: w, waited: waited, stale: w.Stale})
	}
	// Oldest wait first, stale waits ahead of the rest at the same age: the
	// point of the band is to show what has been stuck longest.
	sort.SliceStable(rows, func(a, b int) bool {
		if rows[a].stale != rows[b].stale {
			return rows[a].stale
		}
		return rows[a].waited > rows[b].waited
	})

	out := make([]machineWaiting, 0, len(rows)+1)
	for i, r := range rows {
		if i == waitingPanelMax {
			out = append(out, machineWaiting{
				ID:       fmt.Sprintf("… and %d more waiting", len(rows)-waitingPanelMax),
				Overflow: true,
			})
			break
		}
		out = append(out, r.w)
	}
	return out
}

// waitAgeOf renders how long a waiting job has been waiting, and whether
// that figure is exact.
//
// State.WaitingSince is the park time and is exact. Not every park path
// sets it — the loop driver's child/approval/operation waits do not, and
// jobs parked before the field existed do not either — and a row with no
// age is exactly the row an operator cannot judge ("has this been stuck
// for an hour or a month?"). For those the claim time of the round that
// parked it is the best figure available and is marked approximate with a
// leading "~", so the row never overstates its precision. With neither,
// the age is "?" and the row's deadline carries the timing.
func waitAgeOf(j agentjob.Job, now time.Time) (age string, approx bool) {
	if _, err := parseWaitTime(j.WaitingSince); err == nil {
		return humanAge(j.WaitingSince, now), false
	}
	if _, err := parseWaitTime(j.ClaimedAt); err == nil {
		return "~" + humanAge(j.ClaimedAt, now), true
	}
	return "?", false
}

// parseWaitTime parses one of the job's RFC3339 timestamps.
func parseWaitTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, fmt.Errorf("agentjob: empty timestamp")
	}
	return time.Parse(time.RFC3339, s)
}

// waitDuration is how long ago a timestamp was, or 0 when it is empty,
// unparseable or in the future.
func waitDuration(since string, now time.Time) time.Duration {
	t, err := parseWaitTime(since)
	if err != nil {
		return 0
	}
	if d := now.Sub(t); d > 0 {
		return d
	}
	return 0
}

// parseMemInfoKB pulls MemTotal and MemAvailable (kB) out of /proc/meminfo.
func parseMemInfoKB(content string) (total, avail int64, ok bool) {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			if v, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
				total = v
			}
		case "MemAvailable:":
			if v, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
				avail = v
			}
		}
	}
	return total, avail, total > 0 && avail > 0
}

// parseLoadAvg pulls the 1/5/15-minute load averages out of /proc/loadavg.
func parseLoadAvg(content string) (l1, l5, l15 float64, ok bool) {
	fields := strings.Fields(content)
	if len(fields) < 3 {
		return 0, 0, 0, false
	}
	v1, e1 := strconv.ParseFloat(fields[0], 64)
	v5, e5 := strconv.ParseFloat(fields[1], 64)
	v15, e15 := strconv.ParseFloat(fields[2], 64)
	if e1 != nil || e5 != nil || e15 != nil {
		return 0, 0, 0, false
	}
	return v1, v5, v15, true
}

// probeHost reads the host's RAM, load and disk stats. Nil when /proc is
// unreadable (the card then does not render); a statfs failure only drops
// the disk numbers. The container's view is the host's: /proc is not
// namespaced, and the store dir is a bind mount of the host filesystem.
func (s *Server) probeHost() *machineHost {
	memRaw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return nil
	}
	loadRaw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return nil
	}
	total, avail, memOK := parseMemInfoKB(string(memRaw))
	l1, l5, l15, loadOK := parseLoadAvg(string(loadRaw))
	if !memOK && !loadOK {
		return nil
	}
	h := &machineHost{}
	if memOK {
		h.RAMTotalGB = float64(total) / (1024 * 1024) // kB -> GiB
		h.RAMAvailGB = float64(avail) / (1024 * 1024)
	}
	if loadOK {
		h.Load1, h.Load5, h.Load15 = l1, l5, l15
	}
	if s.historyPath != "" {
		var st syscall.Statfs_t
		if err := syscall.Statfs(filepath.Dir(s.historyPath), &st); err == nil {
			bs := st.Frsize
			if bs == 0 {
				bs = st.Bsize
			}
			h.DiskTotalGB = float64(st.Blocks) * float64(bs) / (1 << 30)
			h.DiskFreeGB = float64(st.Bavail) * float64(bs) / (1 << 30)
		}
	}
	return h
}

// gatherMachine collects the machine panel. Every probe runs in parallel
// with its own timeout, and a dead endpoint degrades to a "down"/"—" card
// rather than failing the section.
func (s *Server) gatherMachine() MachineState {
	var st MachineState
	var brainUp, igpuUp, artUp bool
	var brainModel, igpuModel, artModel string
	var rsProbe *resourcedProbe
	var voiceUp *machineVoice
	var wg sync.WaitGroup
	wg.Add(9)
	go func() { defer wg.Done(); brainUp, brainModel = s.probeEngine(s.engineURL) }()
	go func() { defer wg.Done(); igpuUp, igpuModel = s.probeEngine(s.igpuURL) }()
	go func() { defer wg.Done(); artUp, artModel = s.probeArt() }()
	go func() { defer wg.Done(); voiceUp = s.probeVoice() }()
	go func() { defer wg.Done(); st.VRAM = s.probeVRAM() }()
	go func() { defer wg.Done(); st.Measured = s.probeMeasured() }()
	go func() { defer wg.Done(); rsProbe = s.probeResourced() }()
	go func() { defer wg.Done(); st.Host = s.probeHost() }()
	go func() { defer wg.Done(); st.Modes = s.probeModes() }()
	wg.Wait()

	// The window is open when jarvis-swap's state file exists; art being up
	// with no state file is the closing edge (file removed, art still
	// loading out).
	windowOpen, windowDetail, windowFor := readSwapWindow(s.windowPath)
	if !windowOpen && artUp {
		windowOpen = true
	}
	// The broker's view is the controller's — when it is reachable it
	// wins (it also carries the reason and the depth snapshot).
	if rsProbe != nil && rsProbe.Window.Up {
		st.Window = &rsProbe.Window
		st.Leases = rsProbe.Leases
		st.CapDepths = rsProbe.CapDepths
		windowOpen = windowOpen || rsProbe.Window.Open
		if len(rsProbe.Window.For) > 0 {
			windowFor = rsProbe.Window.For
		}
		if rsProbe.Window.Open {
			d := "for " + strings.Join(rsProbe.Window.For, ", ")
			if rsProbe.Window.Reason != "" {
				d += " — " + rsProbe.Window.Reason
			}
			windowDetail = d
		}
	}

	label, tone, detail := swapState(brainUp, windowOpen, windowDetail, artModel)
	st.Swap, st.SwapTone, st.SwapDetail = label, tone, detail

	st.Engines = []machineEngine{
		{Name: "Brain (4090)", State: engineState(brainUp, windowOpen), Model: brainModel},
		{Name: "iGPU helper", State: engineState(igpuUp, false), Model: igpuModel},
	}
	for i := range st.Engines {
		st.Engines[i].Label = engineLabel(st.Engines[i].State)
	}
	if artUp {
		st.Engines = append(st.Engines, machineEngine{Name: "Art (4090)", State: "up", Model: artModel})
	} else {
		st.Engines = append(st.Engines, machineEngine{Name: "Art (4090)", State: "idle"})
	}
	st.Engines[len(st.Engines)-1].Label = engineLabel(st.Engines[len(st.Engines)-1].State)
	st.Engines = append(st.Engines, voiceCardState(voiceUp, windowFor))

	jobs := s.getCachedJobData().agentJobs
	st.Hold = holdCounts(jobs)
	st.Waiting = waitingBrainJobs(jobs, time.Now())
	if event, ok := parseSwapLogEvent(s.swapLog); ok {
		st.LastSwap = event.display
		st.LastSwapDetail = event.detail
		if event.zoned {
			at := event.at
			st.LastSwapAt = &at
		}
	}
	return st
}

// probeModes reads the three NoBrakes switches from the flag store: the
// same keys the Discord !commands and the jarvis-jobs CLI write, so the
// card cannot drift from what `jarvis-jobs fullauto` prints.
//
// It never fails the section: no client (JARVIS_REDIS off, or Redis was
// unreachable at boot) and a read error both leave Modes nil-ish with
// Unavailable set, and the card says the switches are unknown rather
// than reporting "off" it never read.
func (s *Server) probeModes() *machineModes {
	if s.redis == nil {
		return &machineModes{Unavailable: "no flag store (JARVIS_REDIS off or Redis unreachable)"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	flags := nobrakes.NewFromClient(s.redis)
	st := &machineModes{}
	var errs []string
	if v, err := flags.GetAutoMode(ctx); err != nil {
		errs = append(errs, "auto_mode: "+err.Error())
	} else {
		st.AutoMode = v == nobrakes.AutoModeOn
	}
	if v, err := flags.GetFullAuto(ctx); err != nil {
		errs = append(errs, "full_auto: "+err.Error())
	} else {
		st.FullAuto = v == nobrakes.AutoModeOn
	}
	if v, err := flags.GetKeepGoing(ctx); err != nil {
		errs = append(errs, "keep_going: "+err.Error())
	} else {
		st.KeepGoing = v == nobrakes.AutoModeOn
	}
	// The two companions are informational: a miss leaves them empty
	// rather than failing the whole card.
	if v, err := flags.GetFullAutoReviewer(ctx); err == nil {
		st.Reviewer = v
	}
	if v, err := flags.GetNightlyFlag(ctx); err == nil {
		st.NightlyDue = v
	}
	if len(errs) > 0 {
		st.Unavailable = strings.Join(errs, "; ")
	}
	return st
}

// handleMachineHTML renders the machine section (HTMX, every 5 s).
func (s *Server) handleMachineHTML(w http.ResponseWriter, r *http.Request) {
	data := s.gatherMachine()
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, "machine-section", data); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	buf.WriteTo(w)
}
