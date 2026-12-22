// queueplan.go — the queue plan view (card pq-3, parallel queue plan).
//
// The queue page answers "what runs, what can run, what waits and why"
// with three sections: Running (every claimed/running job with its lane
// and worker), Runnable now (the ready jobs the picker will offer, in
// the picker's own order — Store.PlanReady) and Waiting (every other
// ready job, each with structured reasons built from store state:
// unmet dependencies, a not_before back-off, the needs-brain tag, or a
// spec driver the owner's no-cloud flag has switched off).
// GET /api/queue/plan returns all three; the queue section renders the
// plan above the band view (which stays for drag-reorder and editing).
package dashboard

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// jarvisConfDir is the owner's config directory: $JARVIS_CONF, else
// ~/.config/jarvis. The dashboard container has it mounted (the Stop
// button writes its signal files there), so the no-cloud flag below is
// visible from inside the container.
func jarvisConfDir() string {
	if conf := os.Getenv("JARVIS_CONF"); conf != "" {
		return conf
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "jarvis")
}

// noCloudFlag reports the owner's kill switch: $JARVIS_CONF/no-cloud
// exists while the paid drivers are off (owner 2026-11-30; the same file
// cmd/jarvis-jobs, agent-run and agent-cloud read). While it is set, a
// ready job whose spec driver is a paid cloud driver has no lane that
// will run it: agent-cloud idles on the flag and agent-run's local lane
// excludes cloud drivers — so the queue plan marks it (driver_off).
func noCloudFlag() bool {
	_, err := os.Stat(filepath.Join(jarvisConfDir(), "no-cloud"))
	return err == nil
}

// cloudDriverOff reports whether the job's spec driver is a paid cloud
// driver the owner's no-cloud flag has switched off, and which one. A
// photo-tagged job never matches: it runs as code in the swap window
// whatever its spec driver says (agentjob.ResolveDriver checks photo
// first), so the flag does not strand it.
func cloudDriverOff(j agentjob.Job, cloudOff bool) (string, bool) {
	if !cloudOff || j.HasTag(agentjob.TagPhoto) {
		return "", false
	}
	d := strings.TrimSpace(j.Driver)
	if !agentjob.IsCloudDriver(d) {
		return "", false
	}
	return d, true
}

// planReason is one structured reason a ready job cannot run yet. The
// page renders the text (and a back-off's HH:MM in the viewer's
// timezone); kind is one of:
//
//   - "deps":       the job's IDs dependencies are not done yet.
//   - "backoff":    not_before is in the future (a resource skip); At is
//     the RFC3339 deadline, Why the store's skip reason.
//   - "brain":      the job is tagged needs-brain — it waits for the
//     brain to itself (the swap window / the brain hold).
//   - "driver-off": the job's spec driver is a paid cloud driver and
//     $JARVIS_CONF/no-cloud is set, so no lane runs it; Why carries the
//     driver name.
//   - "external":   the job is ready but never offered to the picker
//     (a Plane run_task entry the task-runner owns).
type planReason struct {
	Kind string   `json:"kind"`
	IDs  []string `json:"ids,omitempty"`
	At   string   `json:"at,omitempty"`
	Why  string   `json:"why,omitempty"`
}

// planJob is one job in the plan view.
type planJob struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Class     string `json:"class"`
	Priority  int    `json:"priority"`
	Driver    string `json:"driver"`
	Group     string `json:"group"` // the job's epic / round-robin group (pq-2)
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"` // RFC3339; the page renders it locally
	// Running only:
	Lane      string `json:"lane,omitempty"`       // "" renders as "local"
	Worker    int    `json:"worker,omitempty"`     // worker index within the lane
	StartedAt string `json:"started_at,omitempty"` // RFC3339
	// Waiting only:
	Reasons []planReason `json:"reasons,omitempty"`
	Reason  string       `json:"reason,omitempty"` // server-rendered text (HH:MM box-local)
	// DriverOff marks a ready job whose spec driver is a paid cloud
	// driver while the owner's no-cloud flag is set: nothing picks it up
	// until the flag is cleared or the job moves to a local driver. Set
	// on runnable rows (the page words it as a warning) and carried as a
	// "driver-off" reason on waiting rows.
	DriverOff bool `json:"driver_off,omitempty"`
	// Blocked only: the dependency that parked this job (the store's
	// dep_block field) — the link below it in its cascade.
	BlockedBy string `json:"blocked_by,omitempty"`
}

// planChain is one dependency cascade: the jobs the dependency sweep
// parked behind a single blocking root, nearest the root first. Root is
// where the dep_block walk ends — a failed, skipped or missing dep, or
// (transiently, until the next sweep unparks the chain) a dep that
// already left the broken state. RootStatus is the root's current
// status in the store, "missing" when it has no entry at all.
type planChain struct {
	Root       string    `json:"root"`
	RootStatus string    `json:"root_status"`
	RootTitle  string    `json:"root_title,omitempty"`
	Jobs       []planJob `json:"jobs"`
}

// queuePlanResponse is the body of GET /api/queue/plan.
type queuePlanResponse struct {
	Running  []planJob   `json:"running"`
	Runnable []planJob   `json:"runnable"`
	Waiting  []planJob   `json:"waiting"`
	Blocked  []planChain `json:"blocked"`
}

// planBase fills the fields every plan row shares.
func planBase(j agentjob.Job) planJob {
	return planJob{
		ID:        j.ID,
		Title:     j.Title,
		Class:     agentjob.EffectiveClass(j.Class, j.Source),
		Priority:  j.Priority,
		Driver:    j.Driver,
		Group:     j.Group(),
		Status:    j.Status,
		CreatedAt: j.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// planReasonText renders one reason the way the card words it:
// "after <ids>", "retry HH:MM: <reason>", "waits for the brain",
// "driver X is off (no-cloud flag)", "not offered to the picker".
// HH:MM uses the box's local time here; the page renders the viewer's
// own timezone from the structured form.
func planReasonText(r planReason) string {
	switch r.Kind {
	case "deps":
		return "after " + joinIDs(r.IDs)
	case "backoff":
		txt := "retry "
		if t, err := time.Parse(time.RFC3339, r.At); err == nil {
			txt += t.Local().Format("15:04")
		} else {
			txt += r.At
		}
		if r.Why != "" {
			txt += ": " + r.Why
		}
		return txt
	case "brain":
		return "waits for the brain"
	case "driver-off":
		return "driver " + r.Why + " is off (no-cloud flag)"
	default:
		return "not offered to the picker"
	}
}

func joinIDs(ids []string) string {
	out := ""
	for i, id := range ids {
		if i > 0 {
			out += ", "
		}
		out += id
	}
	return out
}

// planReasonsFor lists why a ready job cannot run, most binding first:
// unmet dependencies, then a not_before back-off, then the needs-brain
// tag. A ready job with no reasons is runnable (unless the picker
// never offers it — then "external").
func planReasonsFor(j agentjob.Job, status map[string]string, now time.Time) []planReason {
	var reasons []planReason
	var unmet []string
	for _, d := range j.DependsOn {
		if status[d] != agentjob.Done {
			unmet = append(unmet, d)
		}
	}
	if len(unmet) > 0 {
		reasons = append(reasons, planReason{Kind: "deps", IDs: unmet})
	}
	if t, ok := j.NotBeforeTime(); ok && now.Before(t) {
		reasons = append(reasons, planReason{Kind: "backoff", At: j.NotBefore, Why: j.NotBeforeReason})
	}
	if j.HasTag(agentjob.TagNeedsBrain) {
		reasons = append(reasons, planReason{Kind: "brain"})
	}
	return reasons
}

// handleQueuePlan returns the four plan sections. Running lists every
// claimed or running job (oldest start first) with its lane and worker;
// Runnable now lists Store.PlanReady in picker order; Waiting lists the
// remaining ready jobs with their reasons; Blocked lists the parked
// dependency cascades — every parked job the sweep left out of the
// queue with DepBlock set, grouped under the card that unblocks it.
// Other parked (nightly, manual stop), waiting and held jobs are not
// part of this view — the page's other panels cover them.
func (s *Server) handleQueuePlan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	st, err := s.openAgentJobStore()
	if err != nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	jobs, err := st.List()
	if err != nil {
		http.Error(w, "load queue: "+err.Error(), http.StatusInternalServerError)
		return
	}
	now := time.Now().UTC()
	cloudOff := noCloudFlag()
	status := make(map[string]string, len(jobs))
	for _, j := range jobs {
		status[j.ID] = j.Status
	}

	resp := queuePlanResponse{Running: []planJob{}, Runnable: []planJob{}, Waiting: []planJob{}, Blocked: []planChain{}}

	// Running: claimed/running, oldest start first (jobs without a start
	// time keep List order and sort last).
	var running []agentjob.Job
	for _, j := range jobs {
		if j.Status == agentjob.Claimed || j.Status == agentjob.Running {
			running = append(running, j)
		}
	}
	// stable sort by StartedAt; empty starts last
	for i := 1; i < len(running); i++ {
		for k := i; k > 0; k-- {
			a, b := running[k-1].StartedAt, running[k].StartedAt
			if a == "" || (b != "" && a > b) {
				running[k-1], running[k] = running[k], running[k-1]
			} else {
				break
			}
		}
	}
	for _, j := range running {
		pj := planBase(j)
		pj.Lane = j.Lane
		pj.Worker = j.Worker
		pj.Driver = j.RanWith
		if pj.Driver == "" {
			pj.Driver = j.Driver
		}
		pj.StartedAt = j.StartedAt
		resp.Running = append(resp.Running, pj)
	}

	// Runnable now: the picker's order, minus needs-brain jobs — the plan
	// view always lists those under Waiting ("waits for the brain"). The
	// brain hold and swap window are stack-managed state this endpoint
	// does not track, and the card words needs-brain as a waiting reason.
	runnable, err := st.PlanReady()
	if err != nil {
		http.Error(w, "plan: "+err.Error(), http.StatusInternalServerError)
		return
	}
	runnableSet := make(map[string]bool, len(runnable))
	for _, j := range runnable {
		if j.HasTag(agentjob.TagNeedsBrain) {
			continue
		}
		runnableSet[j.ID] = true
		pj := planBase(j)
		if _, off := cloudDriverOff(j, cloudOff); off {
			pj.DriverOff = true
		}
		resp.Runnable = append(resp.Runnable, pj)
	}

	// Waiting: every other ready job, with its reasons.
	for _, j := range jobs {
		if j.Status != agentjob.Ready || runnableSet[j.ID] {
			continue
		}
		pj := planBase(j)
		pj.Reasons = planReasonsFor(j, status, now)
		if len(pj.Reasons) == 0 {
			// Ready but never offered to the picker: a Plane run_task
			// entry the task-runner owns (the only silent exclusion).
			pj.Reasons = []planReason{{Kind: "external"}}
		}
		// The no-cloud flag strands a cloud-driver job on top of any
		// other reason it waits on; the picker's exclusion stays first.
		if d, off := cloudDriverOff(j, cloudOff); off {
			pj.Reasons = append(pj.Reasons, planReason{Kind: "driver-off", Why: d})
		}
		texts := make([]string, 0, len(pj.Reasons))
		for _, r := range pj.Reasons {
			texts = append(texts, planReasonText(r))
		}
		pj.Reason = joinReasons(texts)
		resp.Waiting = append(resp.Waiting, pj)
	}

	// Blocked: the dependency cascades. Every parked job the sweep left
	// out of the queue (DepBlock "<dep>:<reason>") is walked up its
	// dep_block links to the root that blocks it — the failed, skipped or
	// missing dep at the head of the cascade, or (transiently) a dep that
	// already left the broken state, which the next sweep unparks. Jobs
	// are grouped by root; within a chain they run nearest-root first.
	byID := make(map[string]agentjob.Job, len(jobs))
	for _, j := range jobs {
		byID[j.ID] = j
	}
	type chainEntry struct {
		job   planJob
		depth int // links from the job down to its chain root
	}
	chains := map[string][]chainEntry{}
	rootStatus := map[string]string{}
	rootTitle := map[string]string{}
	for _, j := range jobs {
		if j.Status != agentjob.Parked || j.DepBlock == "" {
			continue
		}
		dep, _, _ := strings.Cut(j.DepBlock, ":")
		root, status, depth := dep, "", 1
		visited := map[string]bool{j.ID: true, dep: true}
		for {
			dj, ok := byID[root]
			if !ok {
				status = "missing"
				break
			}
			if dj.Status != agentjob.Parked || dj.DepBlock == "" {
				status = dj.Status
				break
			}
			// The root is itself dep-blocked: follow one link further,
			// guarded against a corrupt cycle or a pathological depth.
			next, _, _ := strings.Cut(dj.DepBlock, ":")
			if visited[next] || depth > 64 {
				status = dj.Status
				break
			}
			visited[next] = true
			root = next
			depth++
		}
		pj := planBase(j)
		pj.BlockedBy = dep
		chains[root] = append(chains[root], chainEntry{pj, depth})
		if _, ok := rootStatus[root]; !ok {
			rootStatus[root] = status
			if rj, ok := byID[root]; ok {
				rootTitle[root] = rj.Title
			}
		}
	}
	for root, entries := range chains {
		sort.SliceStable(entries, func(i, k int) bool {
			if entries[i].depth != entries[k].depth {
				return entries[i].depth < entries[k].depth
			}
			return entries[i].job.ID < entries[k].job.ID
		})
		ch := planChain{
			Root:       root,
			RootStatus: rootStatus[root],
			RootTitle:  rootTitle[root],
			Jobs:       make([]planJob, 0, len(entries)),
		}
		for _, e := range entries {
			ch.Jobs = append(ch.Jobs, e.job)
		}
		resp.Blocked = append(resp.Blocked, ch)
	}
	// Biggest cascade first, then by root id — the page shows the damage
	// an operator should look at first.
	sort.SliceStable(resp.Blocked, func(i, k int) bool {
		if len(resp.Blocked[i].Jobs) != len(resp.Blocked[k].Jobs) {
			return len(resp.Blocked[i].Jobs) > len(resp.Blocked[k].Jobs)
		}
		return resp.Blocked[i].Root < resp.Blocked[k].Root
	})

	respondJSON(w, resp)
}

func joinReasons(texts []string) string {
	out := ""
	for i, t := range texts {
		if i > 0 {
			out += " · "
		}
		out += t
	}
	return out
}

// handleCloudWorkers reads (GET) or sets (POST) the cloud-lane worker
// count — the pq-1 setting (1..6, default 1) that tells the agent-cloud
// supervisor how many parallel rounds to run. The queue page's Cloud
// workers switch drives it; lowering the count never stops a running
// round (a worker above the cap exits after its round).
func (s *Server) handleCloudWorkers(w http.ResponseWriter, r *http.Request) {
	st, err := s.openAgentJobStore()
	if err != nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodGet {
		n, _ := st.CloudWorkers() // unreadable file falls back to the default
		respondJSON(w, map[string]int{"workers": n, "min": 1, "max": 6, "default": agentjob.DefaultCloudWorkers})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Workers int `json:"workers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := st.SetCloudWorkers(req.Workers); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	n, _ := st.CloudWorkers()
	respondJSON(w, map[string]int{"workers": n, "min": 1, "max": 6, "default": agentjob.DefaultCloudWorkers})
}
