// The resources view (uix-6): a single GET /api/resources that turns the
// resourced ledger (devices + leases + queue), the nvidia exporter's live
// VRAM reading, the engine probe (the loaded brain model), the job store
// (the one running local round) and the users store into a machines →
// buckets → slices tree the dashboard can render without re-deriving any of
// it. buildResources is a pure function over those inputs so the unit test
// needs no network.
package dashboard

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/resources"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// untrackedThresholdMB is how far the nvidia exporter's used VRAM may sit
// above the ledger's leased sum before the gap is shown as an "untracked"
// slice (something is on the GPU that no lease accounts for). Below it the
// difference is noise (driver overhead, another process's sliver).
const untrackedThresholdMB = 512

// remoteOnlineWindow is the liveness window for a remote machine (uix-9):
// online means the device is present AND its last self-report landed within
// the last 3 minutes — the same window resourced's ExpireRemotes uses to
// expire a silent remote (mac-node-plan, "Today"). A machine outside it
// renders greyed with "away since <last report>".
const remoteOnlineWindow = 3 * time.Minute

// ResSlice is one memory holder drawn against a bucket: the brain, a
// capability worker, an unattributed job holder, or the grey "not in the
// ledger" gap on the GPU.
type ResSlice struct {
	LeaseID     string    `json:"lease_id"`
	What        string    `json:"what"`
	Kind        string    `json:"kind"` // brain | worker | job | untracked
	Owner       string    `json:"owner,omitempty"`
	OwnerName   string    `json:"owner_name,omitempty"`
	Capability  string    `json:"capability,omitempty"`
	JobID       string    `json:"job_id,omitempty"`
	JobTitle    string    `json:"job_title,omitempty"`
	Model       string    `json:"model,omitempty"`
	MB          int64     `json:"mb"`
	Since       time.Time `json:"since"`
	Preemptible bool      `json:"preemptible"`
}

// ResBucket is one memory pool on a machine: the 4090's VRAM, the shared
// system RAM (CPU + iGPU), or a remote node's unified memory.
type ResBucket struct {
	Device     string     `json:"device"`
	Kind       string     `json:"kind"` // vram | ram | unified
	Label      string     `json:"label"`
	TotalMB    int64      `json:"total_mb"`
	UsedMB     int64      `json:"used_mb"`
	MeasuredMB int64      `json:"measured_mb,omitempty"`
	Slices     []ResSlice `json:"slices"`
	Queued     []ResSlice `json:"queued,omitempty"`
	// The mac node's extra facts (uix-9, macNode below), set only when the
	// node reports them: a tick on the bar at the GPU wired limit, and the
	// brain slot counts folded into the label ("… · slots used/total").
	WiredLimitMB int64 `json:"wired_limit_mb,omitempty"`
	SlotsTotal   int   `json:"slots_total,omitempty"`
	SlotsUsed    int   `json:"slots_used,omitempty"`
}

// ResMachine is one box: the local one ("homeai") plus every remote node
// the ledger has heard a self-report from.
type ResMachine struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Online bool   `json:"online"`
	// NodeState is the remote node's own state string (mac-node-plan §8)
	// when it reports one; LastReport is set for a machine that is not
	// online, so the page can say "away since <time>".
	NodeState  string      `json:"node_state,omitempty"`
	LastReport time.Time   `json:"last_report,omitempty"`
	Buckets    []ResBucket `json:"buckets"`
}

// ResOwner is one entry of the view's owners legend (uix-8): the owner id
// the slices carry, the display name and the palette colour the page draws
// that owner's segments in.
type ResOwner struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Colour string `json:"colour"`
}

// ownerPalette is the fixed eight-colour owner palette (uix-8): the default
// owner always takes the first slot, every other owner a stable slot from fnv32 of the id.
var ownerPalette = [8]string{"#388bfd", "#3fb950", "#d29922", "#db61a2", "#a371f7", "#39c5cf", "#f0883e", "#8b949e"}

// ownerHidden is the grey for slices with no attributable owner to draw: the
// untracked ledger gap and the slices hidden from a viewer as "another user".
const ownerHidden = "#6e7681"

// ownerColour is the palette colour for an owner id: the default owner is
// always palette[0], any other id the stable slot palette[1+fnv32(id)%7].
func ownerColour(id string) string {
	if id == users.DefaultOwner {
		return ownerPalette[0]
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return ownerPalette[1+int(h.Sum32()%7)]
}

// ResourcesView is the body of GET /api/resources.
type ResourcesView struct {
	Machines     []ResMachine `json:"machines"`
	Owners       []ResOwner   `json:"owners"`
	StreamActive bool         `json:"stream_active"`
	At           time.Time    `json:"at"`
	Errors       []string     `json:"errors,omitempty"`
}

// buildResources assembles the view from already-gathered inputs. It is pure
// (no network, no disk) so the test feeds it a fixture. gpu is nil when the
// nvidia exporter did not answer (measured_mb then stays empty and no
// untracked slice is drawn); running is the store's claimed/running jobs;
// us is the users store (may be nil — owner_name then falls back to the id);
// nodes is the per-device mac node fields decoded from the raw /state body
// (may be nil — the node fields then simply do not render).
// viewer is the request's authenticated user — the slices are scoped to what
// the viewer may see (uix-8, scopeOwners).
func buildResources(st resources.State, gpu *machineVRAM, brainModel string, running []agentjob.Job, us []users.User, nodes map[string]macNode, viewer users.User) ResourcesView {
	view := ResourcesView{StreamActive: st.StreamActive, At: time.Now().UTC()}

	byName := make(map[string]resources.Device, len(st.Devices))
	var remotes []resources.Device
	for _, d := range st.Devices {
		byName[d.Name] = d
		if strings.HasPrefix(d.Name, resources.RemotePrefix) {
			remotes = append(remotes, d)
		}
	}

	// The one running local round, when exactly one is: it names the brain
	// slice's job and owner.
	brainJob := singleLocalJob(running)

	// homeai is always present — it is the box the dashboard runs on — but
	// its buckets only exist once resourced has told us about the devices.
	home := ResMachine{ID: "homeai", Label: "homeai", Online: true}
	if b, ok := gpuBucket(st, byName, gpu, brainModel, brainJob, us); ok {
		home.Buckets = append(home.Buckets, b)
	}
	if b, ok := ramBucket(st, byName, brainModel, brainJob, us); ok {
		home.Buckets = append(home.Buckets, b)
	}
	view.Machines = append(view.Machines, home)

	// Remote machines (uix-9). mac-9 (docs/work-board/mac-node-plan.md §8,
	// "Seen by the dashboard and the stack status") asks for nodes on this
	// page: one card per machine showing the node's memory, slots and who
	// holds them. These remote:<host> machines are that rendering — the
	// unified memory bucket with the self-reported measured tick, the
	// wired-limit tick and the slot counts from macNode — and mac-9's
	// /api/resources/nodes pass-through builds on the same fields.
	for _, rd := range remotes {
		host := strings.TrimPrefix(rd.Name, resources.RemotePrefix)
		// Online = present AND a self-report within the last 3 minutes
		// (remoteOnlineWindow); anything else is away, and the page greys
		// the card out with "away since" the last report.
		online := rd.Present && time.Since(rd.LastReport) <= remoteOnlineWindow
		m := ResMachine{ID: host, Label: host, Online: online}
		nf := nodes[rd.Name]
		m.NodeState = nf.NodeState
		if !online {
			m.LastReport = rd.LastReport
		}
		if rd.RAMTotalMB > 0 {
			m.Buckets = append(m.Buckets, remoteBucket(st, rd, nf, brainModel, us))
		}
		view.Machines = append(view.Machines, m)
	}
	view.Owners = scopeOwners(&view, viewer, us)
	return view
}

// remoteBucket is the single unified memory pool of a remote:<host> device:
// the node self-reports its total and free RAM, so measured_mb is that
// self-reported usage (total − free, when free > 0) and the slices are the
// leases on the device — drawn against ram_mb, or vram_mb when ram_mb is 0
// (a node may account its pools either way). The mac node's extra facts
// (wired limit, slot counts) ride along when present.
func remoteBucket(st resources.State, rd resources.Device, nf macNode, brainModel string, us []users.User) ResBucket {
	b := ResBucket{
		Device:  rd.Name,
		Kind:    "unified",
		Label:   "Unified memory",
		TotalMB: rd.RAMTotalMB,
	}
	if rd.RAMFreeMB > 0 {
		used := rd.RAMTotalMB - rd.RAMFreeMB
		if used < 0 {
			used = 0
		}
		b.MeasuredMB = used
	}
	// A lease on a remote draws ram_mb; vram_mb stands in when ram_mb is 0.
	mbOf := func(l resources.Lease) int64 {
		if l.RAMMB != 0 {
			return l.RAMMB
		}
		return l.VRAMMB
	}
	var used int64
	for _, l := range st.Leases {
		if l.Device != rd.Name {
			continue
		}
		b.Slices = append(b.Slices, leaseToSlice(l, brainModel, nil, us, mbOf(l)))
		used += mbOf(l)
	}
	for _, l := range st.Queued {
		if l.Device != rd.Name {
			continue
		}
		b.Queued = append(b.Queued, leaseToSlice(l, brainModel, nil, us, mbOf(l)))
	}
	b.UsedMB = used
	b.WiredLimitMB = nf.WiredLimitMB
	if nf.SlotsTotal > 0 {
		b.SlotsTotal = nf.SlotsTotal
		b.SlotsUsed = nf.SlotsUsed
		b.Label = fmt.Sprintf("%s · slots %d/%d", b.Label, nf.SlotsUsed, nf.SlotsTotal)
	}
	sortSlices(b.Slices)
	return b
}

// macNode is the per-device fact set a mac node self-reports on top of the
// ledger (mac-node-plan §8, card mac-9): node_state, wired_limit_mb,
// slots_total, slots_used. internal/resources.Device does not carry them
// yet and this card must not change internal/resources, so the handler
// decodes the same /state body a second time into this local struct: when
// resourced grows the fields they show up here by themselves; until then
// the map entry is zero and nothing renders differently.
type macNode struct {
	NodeState    string `json:"node_state,omitempty"`
	WiredLimitMB int64  `json:"wired_limit_mb,omitempty"`
	SlotsTotal   int    `json:"slots_total,omitempty"`
	SlotsUsed    int    `json:"slots_used,omitempty"`
}

// rawStateWithNodes is the /state body decoded just far enough to pick the
// mac node fields off every device (see macNode).
type rawStateWithNodes struct {
	Devices []struct {
		Name string `json:"name"`
		macNode
	} `json:"devices"`
}

// macNodesFromState extracts the per-device mac node fields from the raw
// /state body, keyed by device name. A body that does not parse yields nil
// — the ledger decode is what decides whether resourced is up at all, and
// a half-readable body then renders without node fields.
func macNodesFromState(body []byte) map[string]macNode {
	var raw rawStateWithNodes
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil
	}
	out := make(map[string]macNode, len(raw.Devices))
	for _, d := range raw.Devices {
		out[d.Name] = d.macNode
	}
	return out
}

// scopeOwners applies the per-viewer privacy rule (uix-8, docs/multi-user.md
// §6) to every slice in the view and returns the owners legend. A slice whose
// owner the viewer cannot see (users.CanSee false) keeps its size and timing
// — mb, since and kind — but loses its identity: job id, job title, model and
// capability are cleared and what and owner_name become "another user". The
// untracked slice has no owner and is never hidden.
//
// The legend lists the owners present in the visible slices — the default
// owner first,
// then by id, each with the display name and the palette colour — plus one
// grey "another user" entry (id "another") when the viewer had slices hidden,
// so the page can offer a filter for the grey segments too.
func scopeOwners(view *ResourcesView, viewer users.User, us []users.User) []ResOwner {
	seen := make(map[string]bool)
	var owners []ResOwner
	another := false
	scope := func(slices []ResSlice) {
		for i := range slices {
			sl := &slices[i]
			if sl.Kind == "untracked" {
				continue
			}
			if !users.CanSee(viewer, sl.Owner) {
				sl.JobID, sl.JobTitle, sl.Model, sl.Capability = "", "", "", ""
				sl.What = "another user"
				sl.OwnerName = "another user"
				another = true
				continue
			}
			if !seen[sl.Owner] {
				seen[sl.Owner] = true
				owners = append(owners, ResOwner{
					ID:     sl.Owner,
					Name:   ownerNameFor(us, sl.Owner),
					Colour: ownerColour(sl.Owner),
				})
			}
		}
	}
	for i := range view.Machines {
		for j := range view.Machines[i].Buckets {
			scope(view.Machines[i].Buckets[j].Slices)
			scope(view.Machines[i].Buckets[j].Queued)
		}
	}
	sort.SliceStable(owners, func(i, j int) bool {
		if owners[i].ID == users.DefaultOwner {
			return true
		}
		if owners[j].ID == users.DefaultOwner {
			return false
		}
		return owners[i].ID < owners[j].ID
	})
	if another {
		owners = append(owners, ResOwner{ID: "another", Name: "another user", Colour: ownerHidden})
	}
	return owners
}

// gpuBucket is the 4090's VRAM pool: slices are the leases on the gpu device
// (drawn against vram_mb), measured_mb is the nvidia exporter's live used
// MB, and a gap over the leased sum becomes an untracked slice. ok is false
// when there is neither a gpu device nor any gpu lease (resourced down).
func gpuBucket(st resources.State, byName map[string]resources.Device, gpu *machineVRAM, brainModel string, brainJob *agentjob.Job, us []users.User) (ResBucket, bool) {
	dev, hasDev := byName[resources.DeviceGPU]
	hasLease := false
	for _, l := range st.Leases {
		if l.Device == resources.DeviceGPU {
			hasLease = true
			break
		}
	}
	if !hasDev && !hasLease {
		return ResBucket{}, false
	}
	b := ResBucket{Device: resources.DeviceGPU, Kind: "vram", Label: "4090 VRAM", TotalMB: dev.VRAMTotalMB}
	var leased int64
	for _, l := range st.Leases {
		if l.Device != resources.DeviceGPU {
			continue
		}
		b.Slices = append(b.Slices, leaseToSlice(l, brainModel, brainJob, us, l.VRAMMB))
		leased += l.VRAMMB
	}
	for _, l := range st.Queued {
		if l.Device == resources.DeviceGPU {
			b.Queued = append(b.Queued, leaseToSlice(l, brainModel, nil, us, l.VRAMMB))
		}
	}
	b.UsedMB = leased
	if gpu != nil {
		b.MeasuredMB = gpu.UsedMB
		if gap := gpu.UsedMB - leased; gap > untrackedThresholdMB {
			b.Slices = append(b.Slices, ResSlice{
				What: "Not in the ledger",
				Kind: "untracked",
				MB:   gap,
			})
		}
	}
	sortSlices(b.Slices)
	return b, true
}

// ramBucket is the shared system RAM pool that the cpu and igpu devices both
// draw on — one bucket, never two, totalled off the cpu device. Slices are
// the leases on either device (drawn against ram_mb). ok is false when there
// is no cpu/igpu device and no lease on either.
func ramBucket(st resources.State, byName map[string]resources.Device, brainModel string, brainJob *agentjob.Job, us []users.User) (ResBucket, bool) {
	cpuDev, hasCPU := byName[resources.DeviceCPU]
	_, hasIGPU := byName[resources.DeviceIGPU]
	isRAM := func(d string) bool { return d == resources.DeviceCPU || d == resources.DeviceIGPU }
	hasLease := false
	for _, l := range st.Leases {
		if isRAM(l.Device) {
			hasLease = true
			break
		}
	}
	if !hasCPU && !hasIGPU && !hasLease {
		return ResBucket{}, false
	}
	var total int64
	if hasCPU {
		total = cpuDev.RAMTotalMB
	}
	b := ResBucket{Device: "cpu+igpu", Kind: "unified", Label: "System RAM (CPU + iGPU)", TotalMB: total}
	var used int64
	for _, l := range st.Leases {
		if !isRAM(l.Device) {
			continue
		}
		b.Slices = append(b.Slices, leaseToSlice(l, brainModel, nil, us, l.RAMMB))
		used += l.RAMMB
	}
	for _, l := range st.Queued {
		if isRAM(l.Device) {
			b.Queued = append(b.Queued, leaseToSlice(l, brainModel, nil, us, l.RAMMB))
		}
	}
	b.UsedMB = used
	sortSlices(b.Slices)
	return b, true
}

// leaseToSlice applies the slice rules to one ledger lease. mb is the figure
// the lease draws against its bucket (vram_mb for the gpu, ram_mb for the
// RAM pool). brainJob, when non-nil, names the running local round the brain
// lease stands for (its id, title and owner win over the lease's own owner).
func leaseToSlice(l resources.Lease, brainModel string, brainJob *agentjob.Job, us []users.User, mb int64) ResSlice {
	sl := ResSlice{LeaseID: l.ID, MB: mb, Since: l.Since, Preemptible: l.Preemptible}
	switch {
	case l.Holder == resources.BrainHolder:
		sl.Kind = "brain"
		if brainModel != "" {
			sl.What = "Brain: " + brainModel
		} else {
			sl.What = "Brain"
		}
		sl.Model = brainModel
		owner := l.Owner
		if brainJob != nil {
			sl.JobID = brainJob.ID
			sl.JobTitle = brainJob.Title
			owner = brainJob.Owner
		}
		sl.Owner = users.Resolve(owner)
		sl.OwnerName = ownerNameFor(us, sl.Owner)
	case isWorkerHolder(l.Holder):
		sl.Kind = "worker"
		cap, _, svc := parseWorkerHolder(l.Holder)
		sl.Capability = cap
		sl.What = svc
		sl.Owner = users.Resolve(l.Owner)
		sl.OwnerName = ownerNameFor(us, sl.Owner)
	default:
		sl.Kind = "job"
		sl.What = l.Holder
		sl.Owner = users.Resolve(l.Owner)
		sl.OwnerName = ownerNameFor(us, sl.Owner)
	}
	return sl
}

// isWorkerHolder reports whether a holder name is in the capability-worker
// form "<cap>@<device>/<service>" (as opposed to the brain or a bare job).
func isWorkerHolder(h string) bool {
	if h == resources.BrainHolder {
		return false
	}
	at := strings.Index(h, "@")
	if at < 0 {
		return false
	}
	return strings.Contains(h[at+1:], "/")
}

// parseWorkerHolder splits "<cap>@<device>/<service>" into its parts.
func parseWorkerHolder(h string) (cap, device, service string) {
	c, rest, _ := strings.Cut(h, "@")
	d, s, _ := strings.Cut(rest, "/")
	return c, d, s
}

// ownerNameFor is the display name for a resolved owner id, falling back to
// the id itself when the users store does not know it.
func ownerNameFor(us []users.User, id string) string {
	if u, ok := users.Get(us, id); ok {
		return u.DisplayName
	}
	return id
}

// singleLocalJob returns the one claimed/running local round (RanWith
// "local"), or nil when there is none or more than one — attribution needs
// exactly one, else the brain slice falls back to the lease's own owner.
func singleLocalJob(running []agentjob.Job) *agentjob.Job {
	var found *agentjob.Job
	n := 0
	for i := range running {
		j := running[i]
		if j.RanWith != "local" {
			continue
		}
		if j.Status != agentjob.Running && j.Status != agentjob.Claimed {
			continue
		}
		n++
		found = &running[i]
	}
	if n == 1 {
		return found
	}
	return nil
}

func sortSlices(s []ResSlice) {
	sort.SliceStable(s, func(i, j int) bool { return s[i].MB > s[j].MB })
}

// probeResourcesState reads the broker's /state into the ledger State, and
// the same body a second time into the per-device mac node fields (uix-9 —
// internal/resources.Device does not carry them yet). The last result is
// false when resourced is down or the body did not parse.
func (s *Server) probeResourcesState() (resources.State, map[string]macNode, bool) {
	body, err := s.getBody(s.resourcedURL + "/state")
	if err != nil {
		return resources.State{}, nil, false
	}
	var st resources.State
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		return resources.State{}, nil, false
	}
	return st, macNodesFromState([]byte(body)), true
}

// runningAgentJobs is the job store's claimed/running jobs — the candidates
// for naming the brain slice.
func (s *Server) runningAgentJobs() []agentjob.Job {
	st, err := s.openAgentJobStore()
	if err != nil {
		return nil
	}
	jobs, err := st.List()
	if err != nil {
		return nil
	}
	var out []agentjob.Job
	for _, j := range jobs {
		if j.Status == agentjob.Running || j.Status == agentjob.Claimed {
			out = append(out, j)
		}
	}
	return out
}

// handleResources serves GET /api/resources: the machines → buckets → slices
// tree. Every logged-in user may read it (it is registered inside
// requireLogin, not behind requireOwner); the slices are scoped to the
// viewer's session (uix-8) — what another user holds keeps its size, kind and
// since but loses its job, model and capability details. Sources are gathered
// in parallel; a failed one appends a line to errors and the rest still
// renders.
func (s *Server) handleResources(w http.ResponseWriter, r *http.Request) {
	var (
		st         resources.State
		nodes      map[string]macNode
		stOK       bool
		gpu        *machineVRAM
		brainModel string
		running    []agentjob.Job
		us         []users.User
	)
	var wg sync.WaitGroup
	wg.Add(5)
	go func() { defer wg.Done(); st, nodes, stOK = s.probeResourcesState() }()
	go func() { defer wg.Done(); gpu = s.probeVRAM() }()
	go func() { defer wg.Done(); _, brainModel = s.probeEngine(s.engineURL) }()
	go func() { defer wg.Done(); running = s.runningAgentJobs() }()
	go func() { defer wg.Done(); us, _ = users.Load(s.usersPath) }()
	wg.Wait()

	view := buildResources(st, gpu, brainModel, running, us, nodes, s.viewer(r))
	if !stOK {
		view.Errors = append(view.Errors, "resourced down")
	}
	if gpu == nil {
		view.Errors = append(view.Errors, "vram probe failed")
	}
	respondJSON(w, view)
}

// ResourcesHistory is the body of GET /api/resources/history (uix-10): the
// last hour of measured GPU memory for the sparkline under the GPU bar on
// /resources. Points are [unix seconds, MB] pairs at 60 s steps; total_mb is
// the gpu device's total from resourced's /state (0 when resourced is down).
type ResourcesHistory struct {
	Points  [][]int64 `json:"points"`
	TotalMB int64     `json:"total_mb"`
}

// prometheusRangeQuery runs one Prometheus /api/v1/query_range (through
// getBody, so the probe's 2 s timeout applies) and returns the first series'
// samples as [unix seconds, value] pairs. ok is false when Prometheus is down
// or the body is not a successful range result with a series.
func (s *Server) prometheusRangeQuery(query string, start, end time.Time, step string) ([][]int64, bool) {
	q := url.Values{}
	q.Set("query", query)
	q.Set("start", strconv.FormatInt(start.Unix(), 10))
	q.Set("end", strconv.FormatInt(end.Unix(), 10))
	q.Set("step", step)
	body, err := s.getBody(s.prometheusURL + "/api/v1/query_range?" + q.Encode())
	if err != nil {
		return nil, false
	}
	// The wire form is {"status":"success","data":{"resultType":"matrix",
	// "result":[{"metric":{...},"values":[["<unix>","<value>"],...]}}]}.
	// Sample components are strings on the wire; jsonNum also accepts
	// numbers so a fixture (or a future Prometheus) need not be pedantic.
	var resp struct {
		Status string `json:"status"`
		Data   struct {
			Result []struct {
				Values [][]any `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		return nil, false
	}
	if resp.Status != "success" || len(resp.Data.Result) == 0 {
		return nil, false
	}
	out := make([][]int64, 0, len(resp.Data.Result[0].Values))
	for _, v := range resp.Data.Result[0].Values {
		if len(v) != 2 {
			continue
		}
		ts, ok1 := jsonNum(v[0])
		val, ok2 := jsonNum(v[1])
		if !ok1 || !ok2 {
			continue
		}
		out = append(out, []int64{int64(ts), int64(math.Round(val))})
	}
	return out, true
}

// jsonNum reads a Prometheus sample component as a float64, from either a
// JSON string or a JSON number.
func jsonNum(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	}
	return 0, false
}

// handleResourcesHistory serves GET /api/resources/history?device=gpu (uix-10):
// the last hour of measured VRAM — the nvidia exporter's
// nvidia_gpu_mem_used_mb, one sample per 60 s — for the sparkline under the
// GPU bar on /resources, which refreshes it every 60 s rather than with the
// page's 5 s poll. total_mb comes from resourced's /state (the gpu device's
// total; 0 when resourced is down — the history still renders). 502 with
// {"error":"prometheus down"} when Prometheus does not answer.
func (s *Server) handleResourcesHistory(w http.ResponseWriter, r *http.Request) {
	device := r.URL.Query().Get("device")
	if device == "" {
		device = "gpu"
	}
	if device != "gpu" {
		respondJSONStatus(w, map[string]string{"error": "unsupported device — only gpu has a history metric"}, http.StatusBadRequest)
		return
	}
	end := time.Now()
	points, ok := s.prometheusRangeQuery("nvidia_gpu_mem_used_mb", end.Add(-time.Hour), end, "60")
	if !ok {
		respondJSONStatus(w, map[string]string{"error": "prometheus down"}, http.StatusBadGateway)
		return
	}
	var total int64
	if st, _, stOK := s.probeResourcesState(); stOK {
		for _, d := range st.Devices {
			if d.Name == resources.DeviceGPU {
				total = d.VRAMTotalMB
				break
			}
		}
	}
	respondJSON(w, ResourcesHistory{Points: points, TotalMB: total})
}
