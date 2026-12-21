// The Machines view (MVW): one aggregator behind GET /api/machines and the
// server-rendered /machines page. gatherMachines runs the probes the Machine
// panel already runs (resourced /state, the nvidia exporter, swap-window.json)
// plus the two the panel does not (the engine's /slots, loopd's warm map),
// each in its own goroutine under probeTimeout, and assembles the wire types
// templates/machines.html draws. A failing probe appends one line to the
// returned errors and marks only its own part unknown — it never blanks the
// page and never panics.
package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/resources"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/slots"
	"go.yaml.in/yaml/v3"
)

// ---- wire types -----------------------------------------------------------
// The field names are the contract: the template and /api/machines read them,
// and the MVW plan (docs, plan-machines-view) fixes them. Do not rename.

// Machines is the whole /machines page in one JSON body.
type Machines struct {
	Nodes   []Node   `json:"nodes"`
	Leases  []Lease  `json:"leases"`
	Waiting []Wait `json:"waiting,omitempty"` // mv-6 fills this
	// Errors is never omitempty: /api/machines always carries the array
	// (empty when every probe answered) so a client can tell "no probe
	// failures" from a missing field.
	Errors []string `json:"errors"`
}

// Node is one machine card: the box ("homeai") or a remote:<host> device.
type Node struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Kind  string `json:"kind"` // desktop | laptop — the box is desktop, every remote:* device is laptop
	State string `json:"state"` // up | away | asleep | draining | … (the node's own vocabulary) | "?" = unknown
	Arch  string `json:"arch,omitempty"`
	GPU   string `json:"gpu,omitempty"`
	// Banner is the strip across the card: the game stream, or the open
	// swap window (plan: "swap window / voice window / game stream render
	// as a banner across the card from Node.Banner").
	Banner string `json:"banner,omitempty"`
	PowerW float64 `json:"power_w,omitempty"`
	// LastReport is the remote node's last self-report instant; zero for
	// the box (it never goes away — it is the machine the dashboard runs on).
	LastReport time.Time `json:"last_report,omitempty"`
	Away       bool      `json:"away,omitempty"`
	// LastSeen is LastReport as RFC3339, set only for an away node; the
	// page prints "last seen <localised>" (the container runs UTC, the
	// viewer's browser localises).
	LastSeen string `json:"last_seen,omitempty"`
	// Slots is empty (omitted) when the node's slots are unknown: a remote
	// device has no engine URL until config/nodes.yaml declares one, and
	// then it renders its slots unknown (plan, mv-3).
	Slots []Slot `json:"slots,omitempty"`
	// Bars is the memory-bar card's payload (mv-6); the aggregator leaves
	// it empty today.
	Bars []Bar `json:"bars,omitempty"`
}

// Slot is one brain-slot cube on a node.
type Slot struct {
	ID       int    `json:"id"`
	Reserved bool   `json:"reserved,omitempty"` // the chat slot (config/runtime.yaml chat_slot)
	// Holder is the resolved name (see slotHolder): a lease holder, loopd's
	// warm-map job, or "busy" when the engine says the slot is processing
	// and nothing names it. Empty = idle. Never guessed.
	Holder string `json:"holder,omitempty"`
	Kind   string `json:"kind,omitempty"` // the lease kind: brain|chat|voice|job|worker|game
	Link   string `json:"link,omitempty"`
	// Warm is "warm" when loopd's slot manager holds the slot's cache warm;
	// empty otherwise.
	Warm   string `json:"warm,omitempty"`
	Tokens int    `json:"tokens"` // the engine's n_prompt_tokens for this slot
	Ctx    int    `json:"ctx"`    // n_ctx; zero when the engine did not answer
}

// Bar is one memory domain of a node (mv-6 fills the segments).
type Bar struct {
	Domain  string  `json:"domain"` // vram | ram | unified
	TotalMB float64 `json:"total_mb"`
	// LimitMB is the mac node's Metal wired limit — the yellow tick on the
	// unified bar; zero when unset.
	LimitMB  float64 `json:"limit_mb,omitempty"`
	Segments []Seg   `json:"segments"`
}

// Seg is one slice of a bar.
type Seg struct {
	Name string `json:"name"`
	MB   float64 `json:"mb"`
	// Hatched marks the unaccounted gap (measured − Σ segments), emitted
	// only when positive and above the 512 MB noise floor (mv-6).
	Hatched bool `json:"hatched,omitempty"`
}

// Lease is one row of the network-wide leases table, sorted by node then
// slot (gatherMachines sorts; the template only draws).
type Lease struct {
	Holder string `json:"holder"`
	Kind   string `json:"kind,omitempty"`
	Where  string `json:"where"` // the device: gpu | cpu | igpu | remote:<host>
	Slot   string `json:"slot,omitempty"`
	Mem    string `json:"mem,omitempty"` // "22.6 GB" / "512 MB"
	// Since is RFC3339 UTC — the page localises it for the viewer.
	Since string `json:"since,omitempty"`
	Link  string `json:"link,omitempty"`
}

// Wait is one queued waiter in words (mv-6's buildWaiting fills the list;
// the type and its fields are fixed here because /api/machines carries it).
type Wait struct {
	ID       string `json:"id"`
	Reason   string `json:"reason,omitempty"`   // e.g. "gpu 24 GB", "swap window", "game stream ends"
	Behind   string `json:"behind,omitempty"`   // the holders it waits behind, for a slot wait
	Kind     string `json:"kind,omitempty"`     // the waiter's lease kind
	Position int    `json:"position"`           // 1-based place in the FIFO
}

// ---- probing --------------------------------------------------------------

// Prober is the endpoint set gatherMachines probes. An empty URL means "not
// configured": resourced, the engine and the exporter then each fail as one
// probe (one error line, their part unknown), while an empty WarmURL means
// "no warm state" and is never an error (plan, mv-2). Tests point the URLs at
// httptest servers; production fills them via proberFromEnv.
type Prober struct {
	HTTP         *http.Client // nil → http.DefaultClient; every probe sets its own deadline
	ResourcedURL string       // broker: GET /state (devices, leases, queued, stream_active)
	BrainURL     string       // the box's engine: GET /slots (JARVIS_BRAIN_URL, fallback ENGINE_URL)
	NVIDIAURL    string       // nvidia exporter: GET /metrics (nvidia_gpu_mem_used_mb and friends)
	WarmURL      string       // loopd API base: GET /v1/overview (the slot→job warm map); "" = skip, never an error
	// WarmTokenFile names loopd's bearer token (its /v1 routes sit behind
	// the API Guard); a missing file is just no token, which fails the
	// probe into "no warm state".
	WarmTokenFile string
	WindowPath    string // swap-window.json
	RuntimePath   string // config/runtime.yaml: slots, chat_slot
	// NodesPath is config/nodes.yaml: the remote engine URLs that gate the
	// remote /slots probes. The file does not exist until mac-3, so today
	// only the box is probed; a missing file is not an error.
	NodesPath string
}

func (p Prober) client() *http.Client {
	if p.HTTP != nil {
		return p.HTTP
	}
	return http.DefaultClient
}

// proberFromEnv builds the production Prober. The defaults mirror the
// Machine panel's (dashboard.go): RESOURCED_URL and NVIDIA_EXPORTER_URL fall
// back to the host loopback addresses, the brain URL to JARVIS_BRAIN_URL and
// then ENGINE_URL (the dashboard container has no JARVIS_BRAIN_URL of its
// own — ENGINE_URL is the brain there), the swap-window file to the jarvis
// state dir, and the runtime/nodes configs to the deploy tree (services read
// config only from there). LOOPD_URL is unset in the dashboard's env today,
// so the warm probe stays skipped until it is configured.
func proberFromEnv() Prober {
	home, _ := os.UserHomeDir()
	stateDir := os.Getenv("JARVIS_STATE_DIR")
	if stateDir == "" {
		stateDir = filepath.Join(home, ".local", "state", "jarvis")
	}
	brain := os.Getenv("JARVIS_BRAIN_URL")
	if brain == "" {
		brain = os.Getenv("ENGINE_URL")
	}
	resourced := os.Getenv("RESOURCED_URL")
	if resourced == "" {
		resourced = "http://127.0.0.1:9104"
	}
	nvidia := os.Getenv("NVIDIA_EXPORTER_URL")
	if nvidia == "" {
		nvidia = "http://127.0.0.1:3001"
	}
	tokenFile := os.Getenv("LOOPD_TOKEN_FILE")
	if tokenFile == "" {
		tokenFile = filepath.Join(home, ".local", "share", "jarvis", "secrets", "loopd-token")
	}
	nodesPath := os.Getenv("JARVIS_NODES_FILE")
	if nodesPath == "" {
		nodesPath = "/home/agent/deploy/ai-agent-build/config/nodes.yaml"
	}
	return Prober{
		HTTP:          &http.Client{Timeout: probeTimeout},
		ResourcedURL:  resourced,
		BrainURL:      brain,
		NVIDIAURL:     nvidia,
		WarmURL:       os.Getenv("LOOPD_URL"),
		WarmTokenFile: tokenFile,
		WindowPath:    filepath.Join(stateDir, "swap-window.json"),
		RuntimePath:   resources.RuntimeConfigPath(),
		NodesPath:     nodesPath,
	}
}

// resourcedState reads the broker's /state into the ledger State plus the
// per-device mac node fields (the same lenient second decode resources.go
// does — macNode's fields show up here by themselves once resourced grows
// them).
func (p Prober) resourcedState(ctx context.Context) (resources.State, map[string]macNode, error) {
	if p.ResourcedURL == "" {
		return resources.State{}, nil, errors.New("resourced URL not configured")
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	body, err := getProbeBody(pctx, p.client(), p.ResourcedURL+"/state")
	if err != nil {
		return resources.State{}, nil, err
	}
	var st resources.State
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		return resources.State{}, nil, fmt.Errorf("decode /state: %w", err)
	}
	return st, macNodesFromState([]byte(body)), nil
}

// engineSlots probes one engine's /slots (the box's by default; the remote
// probes call probeEngineSlots directly with the node's own URL).
func (p Prober) engineSlots(ctx context.Context, baseURL string) ([]slots.SlotInfo, error) {
	if baseURL == "" {
		return nil, errors.New("engine URL not configured")
	}
	return probeEngineSlots(ctx, p.client(), baseURL, probeTimeout)
}

// gpuExporter reads the nvidia exporter's used/total VRAM and power.
func (p Prober) gpuExporter(ctx context.Context) (*machineVRAM, error) {
	if p.NVIDIAURL == "" {
		return nil, errors.New("nvidia exporter URL not configured")
	}
	return probeGPUExporter(ctx, p.client(), p.NVIDIAURL, probeTimeout)
}

// warmSlots reads loopd's slot-manager warm map — GET /v1/overview's
// "slots":[{"slot":N,"job":"…"}] (card ELR-125), the one place loopd exposes
// which job a slot is warm for. Unconfigured, unreachable, unauthorized or
// malformed all mean the same thing: no warm state, and never an error
// (plan, mv-2: "absent = no warm state, not an error").
func (p Prober) warmSlots(ctx context.Context) map[int]string {
	if p.WarmURL == "" {
		return nil
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet,
		strings.TrimSuffix(p.WarmURL, "/")+"/v1/overview", nil)
	if err != nil {
		return nil
	}
	if tok := p.warmToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	res, err := p.client().Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil
	}
	var ov struct {
		Slots []struct {
			Slot int    `json:"slot"`
			Job  string `json:"job"`
		} `json:"slots"`
	}
	if err := json.Unmarshal(b, &ov); err != nil {
		return nil
	}
	out := make(map[int]string, len(ov.Slots))
	for _, s := range ov.Slots {
		if s.Job != "" {
			out[s.Slot] = s.Job
		}
	}
	return out
}

// warmToken reads loopd's bearer token file. A missing or unreadable file is
// just no token — the probe then fails and answers no warm state.
func (p Prober) warmToken() string {
	if p.WarmTokenFile == "" {
		return ""
	}
	b, err := os.ReadFile(p.WarmTokenFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// slotLayout is the brain's slot ids and the reserved (chat) slot from
// config/runtime.yaml. A missing file or a missing `slots` key falls back to
// the plan's defaults — [0,1,2,3] with slot 1 reserved; a missing
// `chat_slot` reads as 0, which is treated as absent for the same default.
// A file that exists but does not parse yields the defaults plus the error,
// so the page still draws its cubes.
func (p Prober) slotLayout() ([]int, int, error) {
	ids, chat, ok, err := resources.ParseSlotConfig(p.RuntimePath)
	if err != nil {
		return []int{0, 1, 2, 3}, 1, err
	}
	if !ok || len(ids) == 0 {
		ids = []int{0, 1, 2, 3}
	}
	if chat == 0 {
		chat = 1
	}
	return ids, chat, nil
}

// nodeEntry is the part of config/nodes.yaml the aggregator reads: the
// node's arch and its engine URL — the URL gates the remote /slots probe
// (plan, mv-3: "remote-node engine probes are gated on a non-empty url").
type nodeEntry struct {
	Arch string
	URL  string
}

type nodesYAML struct {
	Nodes []struct {
		ID     string `yaml:"id"`
		Arch   string `yaml:"arch"`
		Engine struct {
			URL string `yaml:"url"`
		} `yaml:"engine"`
	} `yaml:"nodes"`
}

// readNodesFile maps resourced device names ("remote:<id>") to their
// nodes.yaml entries. A missing file is not an error — it means no node is
// configured (mac-3 has not landed), so every remote device renders its
// slots unknown. A file that exists but does not parse is an error.
func readNodesFile(path string) (map[string]nodeEntry, error) {
	out := map[string]nodeEntry{}
	if path == "" {
		return out, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return out, err
	}
	var f nodesYAML
	if err := yaml.Unmarshal(b, &f); err != nil {
		return out, fmt.Errorf("parse %s: %w", path, err)
	}
	for _, n := range f.Nodes {
		if n.ID == "" {
			continue
		}
		out[resources.RemotePrefix+n.ID] = nodeEntry{Arch: n.Arch, URL: n.Engine.URL}
	}
	return out, nil
}

// ---- the aggregator -------------------------------------------------------

// gatherMachines runs every probe in parallel — one goroutine each, results
// in separate fields, no locks — and assembles the page body. The resourced
// probe decides which remote devices exist, so the remote engine probes (if
// any) run in a second parallel wave after it. Each probe runs under
// probeTimeout; a failure appends one line to the returned errors and leaves
// only its own part unknown (the box node's State "?", Tokens/Ctx zero).
func gatherMachines(ctx context.Context, p Prober) (Machines, []string) {
	var (
		st        resources.State
		nodeFacts map[string]macNode
		stErr     error
		vram      *machineVRAM
		vramErr   error
		winOpen   bool
		winFor    []string
		boxSlots  []slots.SlotInfo
		boxErr    error
		warm      map[int]string
	)
	var wg sync.WaitGroup
	wg.Add(5)
	go func() { defer wg.Done(); st, nodeFacts, stErr = p.resourcedState(ctx) }()
	go func() { defer wg.Done(); boxSlots, boxErr = p.engineSlots(ctx, p.BrainURL) }()
	go func() { defer wg.Done(); vram, vramErr = p.gpuExporter(ctx) }()
	go func() { defer wg.Done(); winOpen, _, winFor = readSwapWindow(p.WindowPath) }()
	// warmSlots never reports an error: unconfigured or absent = no warm
	// state (plan, mv-2).
	go func() { defer wg.Done(); warm = p.warmSlots(ctx) }()
	wg.Wait()

	nodes, nodesErr := readNodesFile(p.NodesPath)

	var errs []string
	if stErr != nil {
		errs = append(errs, "resourced: "+stErr.Error())
	}
	if boxErr != nil {
		errs = append(errs, "engine /slots: "+boxErr.Error())
	}
	if vramErr != nil {
		errs = append(errs, "nvidia exporter: "+vramErr.Error())
	}
	if nodesErr != nil {
		errs = append(errs, "nodes.yaml: "+nodesErr.Error())
	}

	// The remote devices /state named, and the engines worth probing: a
	// non-empty url in config/nodes.yaml. Today the file does not exist, so
	// this wave is empty and every remote:* device renders its slots
	// unknown — no node discovery is added here (plan, mv-3).
	var remotes []resources.Device
	for _, d := range st.Devices {
		if strings.HasPrefix(d.Name, resources.RemotePrefix) {
			remotes = append(remotes, d)
		}
	}
	type remoteOut struct {
		slots []slots.SlotInfo
		err   error
	}
	outs := make([]remoteOut, len(remotes))
	var wg2 sync.WaitGroup
	for i, d := range remotes {
		ne, ok := nodes[d.Name]
		if !ok || ne.URL == "" {
			continue // slots unknown
		}
		wg2.Add(1)
		go func(i int, url string) {
			defer wg2.Done()
			s, err := probeEngineSlots(ctx, p.client(), url, probeTimeout)
			outs[i] = remoteOut{slots: s, err: err} // one goroutine, one index: no lock
		}(i, ne.URL)
	}
	wg2.Wait()

	now := time.Now().UTC()
	out := Machines{}

	// The box: always present — it is the machine the dashboard runs on —
	// kind desktop. Its State is unknown only when resourced did not answer;
	// the engine, exporter and warm failures mark only their own parts.
	box := Node{
		ID: "homeai", Name: "homeai", Kind: "desktop",
		State: "?", Arch: runtime.GOARCH, GPU: "RTX 4090",
	}
	if stErr == nil {
		box.State = "up"
	}
	if vram != nil {
		box.PowerW = vram.PowerW
	}
	box.Banner = nodeBanner(st.StreamActive, winOpen, winFor)
	if slotIDs, chatSlot, err := p.slotLayout(); err != nil {
		errs = append(errs, "runtime.yaml: "+err.Error())
	} else {
		// The box's slot cubes are named by box-local leases carrying a
		// Slot: the brain-slot build leases (card lw-4 — the ledger
		// allocates the slot index only on that device) plus any gpu
		// lease. Remote-device leases never name a box slot.
		var boxLeases []resources.Lease
		for _, l := range st.Leases {
			if l.Device == resources.DeviceGPU || l.Device == resources.DeviceBrainSlot {
				boxLeases = append(boxLeases, l)
			}
		}
		for _, id := range slotIDs {
			sl := Slot{ID: id, Reserved: id == chatSlot}
			if warm[id] != "" {
				sl.Warm = "warm"
			}
			sl.Holder, sl.Kind, sl.Link = slotHolder(id, boxLeases, warm, boxSlots)
			for _, si := range boxSlots {
				if si.ID == id {
					sl.Tokens = si.NPromptTokens
					sl.Ctx = si.NContext
					break
				}
			}
			box.Slots = append(box.Slots, sl)
		}
	}
	out.Nodes = append(out.Nodes, box)

	// Remote nodes: one card per remote:<host> device. Kind laptop (the
	// plan: nodes.yaml decides kind when it exists; until mac-3 every
	// remote:* device is a laptop). Slots stay nil — unknown — unless the
	// nodes.yaml gate let an engine probe answer for them.
	for i, rd := range remotes {
		host := strings.TrimPrefix(rd.Name, resources.RemotePrefix)
		n := Node{
			ID: host, Name: host, Kind: "laptop",
			State:      nodeStateFor(rd, nodeFacts[rd.Name].NodeState, now),
			LastReport: rd.LastReport,
		}
		if ne, ok := nodes[rd.Name]; ok {
			n.Arch = ne.Arch
		}
		n.Away = n.State == "away" || n.State == "asleep"
		if n.Away && !rd.LastReport.IsZero() {
			n.LastSeen = rd.LastReport.UTC().Format(time.RFC3339)
		}
		if outs[i].err != nil {
			errs = append(errs, fmt.Sprintf("remote engine %s: %v", host, outs[i].err))
		}
		if outs[i].slots != nil {
			var devLeases []resources.Lease
			for _, l := range st.Leases {
				if l.Device == rd.Name {
					devLeases = append(devLeases, l)
				}
			}
			for _, si := range outs[i].slots {
				sl := Slot{ID: si.ID, Tokens: si.NPromptTokens, Ctx: si.NContext}
				sl.Holder, sl.Kind, sl.Link = slotHolder(si.ID, devLeases, nil, outs[i].slots)
				n.Slots = append(n.Slots, sl)
			}
		}
		out.Nodes = append(out.Nodes, n)
	}

	// The network-wide leases table: every granted lease (the queued
	// waiters are mv-6's Waiting list), sorted by node then slot.
	for _, l := range st.Leases {
		row := Lease{
			Holder: l.Holder,
			Kind:   l.Kind,
			Where:  l.Device,
			Mem:    leaseMem(l),
			Link:   l.Link,
		}
		if l.Slot != nil {
			row.Slot = strconv.Itoa(*l.Slot)
		}
		if !l.Since.IsZero() {
			row.Since = l.Since.UTC().Format(time.RFC3339)
		}
		out.Leases = append(out.Leases, row)
	}
	sortLeaseRows(out.Leases)

	return out, errs
}

// nodeStateFor is one device's state string. Once mac-3's node_state exists
// it wins; until then a remote:<host> device whose last self-report is older
// than remoteOnlineWindow (3 minutes — resourced's ExpireRemotes window) is
// away, and a local device is up.
func nodeStateFor(dev resources.Device, nodeState string, now time.Time) string {
	if nodeState != "" {
		return nodeState
	}
	if !strings.HasPrefix(dev.Name, resources.RemotePrefix) {
		return "up"
	}
	if !dev.Present || dev.LastReport.IsZero() || now.Sub(dev.LastReport) > remoteOnlineWindow {
		return "away"
	}
	return "up"
}

// slotHolder resolves one slot's holder in the plan's fixed order:
// (1) a resourced lease whose Slot matches — `leases` is the caller's
// device-filtered list, so a remote device's slot 0 never resolves the box's
// slot 0; (2) loopd's warm-map holder for that slot, if the endpoint is
// configured; (3) the engine saying the slot is processing with no name
// behind it → "busy". It never guesses a holder name: no match returns all
// empty (the cube renders idle).
func slotHolder(slotID int, leases []resources.Lease, warm map[int]string, engine []slots.SlotInfo) (holder, kind, link string) {
	for _, l := range leases {
		if l.Slot != nil && *l.Slot == slotID && l.Holder != "" {
			return l.Holder, l.Kind, l.Link
		}
	}
	if j := warm[slotID]; j != "" {
		return j, "", ""
	}
	for _, si := range engine {
		if si.ID == slotID && si.IsProcessing {
			return "busy", "", ""
		}
	}
	return "", "", ""
}

// nodeBanner is the card's banner strip. The game stream wins — the GPU is
// held by it regardless of the window — otherwise an open swap window names
// the capabilities it serves. A missing swap-window.json is a closed window
// (readSwapWindow), never an error.
func nodeBanner(streamActive, windowOpen bool, windowFor []string) string {
	if streamActive {
		return "A game is streaming — the GPU is held"
	}
	if !windowOpen {
		return ""
	}
	b := "swap window"
	if len(windowFor) > 0 {
		b += " — for " + strings.Join(windowFor, ", ")
	}
	return b
}

// MBToGB is DivGB for the Machines bars, whose MB figures are float64
// (templates/machines.html labels each segment with its name and GB; Go
// templates do no arithmetic, so the conversion happens here). "22.6".
func MBToGB(mb float64) string {
	return strconv.FormatFloat(mb/1024, 'f', 1, 64)
}

// leaseMem is a lease's memory as a display string: vram_mb, or ram_mb when
// the lease draws none (a remote node may account its pools either way —
// the same rule resources.go's remoteBucket uses).
func leaseMem(l resources.Lease) string {
	mb := l.VRAMMB
	if mb == 0 {
		mb = l.RAMMB
	}
	switch {
	case mb <= 0:
		return ""
	case mb >= 1024:
		return DivGB(mb) + " GB"
	default:
		return strconv.FormatInt(mb, 10) + " MB"
	}
}

// sortLeaseRows orders the leases table by node (device name), then slot —
// slotless leases last within their device, per the plan's table order.
func sortLeaseRows(rows []Lease) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Where != rows[j].Where {
			return rows[i].Where < rows[j].Where
		}
		return leaseSortKey(rows[i].Slot) < leaseSortKey(rows[j].Slot)
	})
}

func leaseSortKey(slot string) int {
	if slot == "" {
		return math.MaxInt
	}
	n, err := strconv.Atoi(slot)
	if err != nil {
		return math.MaxInt
	}
	return n
}