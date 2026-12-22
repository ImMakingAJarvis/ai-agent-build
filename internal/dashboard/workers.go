// Package dashboard: the Workers panel.
//
// The Queue section shows the ready jobs but never groups them by who runs
// them, so the owner could not see the sonnet/opus (cloud lane) workers or
// what any worker had claimed. The Workers panel answers that: one row per
// driver, showing what it is running now, what it has yielded and is waiting
// on, the ready jobs queued for it (in run order), and how many it is holding
// parked or paused. It reads the agent job store the same way the Queue
// section does (openAgentJobStore).
package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/brainlease"
)

// workerJob is one job as shown in the Workers panel.
type workerJob struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Class     string `json:"class,omitempty"`
	Priority  int    `json:"priority"`
	StartedAt string `json:"started_at,omitempty"` // running jobs: when the round started
}

// workerState is the state of one worker (driver): what it is running now,
// what it has yielded and is waiting on, the ready jobs queued for it, and
// how many it is holding out of the active queue.
type workerState struct {
	Driver  string      `json:"driver"`
	Lane    string      `json:"lane"` // local (agent-run) or cloud (agent-cloud)
	Running []workerJob `json:"running,omitempty"`
	Waiting []workerJob `json:"waiting,omitempty"`
	Queue   []workerJob `json:"queue,omitempty"`
	// QueueExtra is the number of queued jobs beyond the first three, which
	// the panel shows collapsed as "+N more" (a lane like local can have
	// hundreds of ready jobs; the full list is the Queue section).
	QueueExtra int `json:"queue_extra,omitempty"`
	Held       int `json:"held"`
	// CloudOff marks a paid cloud driver (sonnet, opus, haiku, fable)
	// while the owner's no-cloud flag ($JARVIS_CONF/no-cloud) is set:
	// agent-cloud idles on the flag, so the jobs queued here wait until
	// it is cleared or the jobs move to a local driver. The panel badges
	// the row; the queue plan marks the jobs themselves (driver_off).
	CloudOff bool `json:"cloud_off,omitempty"`
}

// workersResponse is the body of GET /api/workers.
type workersResponse struct {
	Workers []workerState `json:"workers"`
}

// alwaysShownDrivers are the model workers the panel always lists, even when
// idle, so the owner can always see the sonnet/opus workers and their (empty)
// queues. Any other driver that has live work (superagent, loop, photo, a new
// model) is appended after, alphabetically.
var alwaysShownDrivers = []string{"local", "igpu", "sonnet", "opus"}

// isLiveStatus reports whether a job is still in play (not done, failed or
// skipped): those are the only ones the Workers panel cares about.
func isLiveStatus(s string) bool {
	switch s {
	case agentjob.Ready, agentjob.Claimed, agentjob.Running, agentjob.Waiting, agentjob.Parked, agentjob.Paused:
		return true
	}
	return false
}

// effectiveDriver is the driver that runs (or will run) the job. A claimed or
// running job reports the driver it is actually running on (RanWith, set at
// claim — "photo" for the code executor, "loop" for loopd jobs); every other
// job reports its spec driver (what a dispatch honors), defaulting to local.
func effectiveDriver(j agentjob.Job) string {
	if (j.Status == agentjob.Claimed || j.Status == agentjob.Running) && j.RanWith != "" {
		return j.RanWith
	}
	if j.Driver != "" {
		return j.Driver
	}
	return "local"
}

// laneForDriver is the dispatch lane a driver belongs to: the paid API
// drivers run on the cloud lane (agent-cloud); everything that runs on this
// machine on the local lane (agent-run). Mirrors cmd/jarvis-jobs laneOf.
func laneForDriver(driver string) string {
	switch driver {
	case "haiku", "sonnet", "opus":
		return "cloud"
	default:
		return "local"
	}
}

// loadWorkers groups the store's live jobs by driver. The always-shown model
// workers are listed even when idle; any other driver with live work is
// appended, alphabetically. Each driver's Queue keeps run order (it is the
// subsequence of Store.List's order).
func (s *Server) loadWorkers(st *agentjob.Store) (workersResponse, error) {
	jobs, err := st.List()
	if err != nil {
		return workersResponse{}, err
	}
	byDriver := make(map[string]*workerState)
	getWS := func(d string) *workerState {
		ws, ok := byDriver[d]
		if !ok {
			ws = &workerState{Driver: d, Lane: laneForDriver(d)}
			byDriver[d] = ws
		}
		return ws
	}
	for _, j := range jobs {
		if !isLiveStatus(j.Status) {
			continue
		}
		ws := getWS(effectiveDriver(j))
		wj := workerJob{
			ID:       j.ID,
			Title:    displayTitle(j.Title, j.ID),
			Status:   j.Status,
			Class:    agentjob.EffectiveClass(j.Class, j.Source),
			Priority: j.Priority,
		}
		switch j.Status {
		case agentjob.Claimed, agentjob.Running:
			wj.StartedAt = queueTime(j.StartedAt)
			ws.Running = append(ws.Running, wj)
		case agentjob.Waiting:
			ws.Waiting = append(ws.Waiting, wj)
		case agentjob.Ready:
			ws.Queue = append(ws.Queue, wj)
		case agentjob.Parked, agentjob.Paused:
			ws.Held++
		}
	}

	always := make(map[string]bool, len(alwaysShownDrivers))
	for _, d := range alwaysShownDrivers {
		always[d] = true
	}
	var order []string
	order = append(order, alwaysShownDrivers...)
	var extra []string
	for d, ws := range byDriver {
		if always[d] {
			continue
		}
		// Only append a driver that actually has live work.
		if len(ws.Running)+len(ws.Waiting)+len(ws.Queue) > 0 || ws.Held > 0 {
			extra = append(extra, d)
		}
	}
	sort.Strings(extra)
	order = append(order, extra...)

	// The paid drivers' off state is owner config, not store state: read
	// the no-cloud flag once per request so the panel can badge a cloud
	// driver whose queued jobs nothing will run while it is set.
	cloudOff := noCloudFlag()
	workers := make([]workerState, 0, len(order))
	for _, d := range order {
		ws, ok := byDriver[d]
		if !ok {
			// An always-shown driver with no live work was never grouped:
			// emit an idle row so the owner still sees the worker.
			ws = &workerState{Driver: d, Lane: laneForDriver(d)}
		}
		w := *ws
		w.QueueExtra = max(0, len(w.Queue)-3)
		if cloudOff && agentjob.IsCloudDriver(w.Driver) {
			w.CloudOff = true
		}
		workers = append(workers, w)
	}
	return workersResponse{Workers: workers}, nil
}

// handleWorkers returns the per-worker state as JSON.
func (s *Server) handleWorkers(w http.ResponseWriter, r *http.Request) {
	st, err := s.openAgentJobStore()
	if err != nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	resp, err := s.loadWorkers(st)
	if err != nil {
		http.Error(w, "load workers: "+err.Error(), http.StatusInternalServerError)
		return
	}
	respondJSON(w, resp)
}

// handleWorkersHTML renders the Workers panel as an HTML fragment for the
// page's periodic refresh.
func (s *Server) handleWorkersHTML(w http.ResponseWriter, r *http.Request) {
	st, err := s.openAgentJobStore()
	if err != nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	resp, err := s.loadWorkers(st)
	if err != nil {
		http.Error(w, "load workers: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.renderPage(w, "workers-section", resp)
}

// localWorkersResponse is the body of GET /api/local-workers: the setting,
// the engine's build slots (what the setting is clamped to), how many local
// rounds are running now, and how many build slots are free (card lw-4).
// max_slots is 0 when resourced has no pool (broker down, no runtime
// config) — then the setting's own hard max is the ceiling.
type localWorkersResponse struct {
	Workers  int `json:"workers"`
	MaxSlots int `json:"max_slots"`
	Running  int `json:"running"`
	Free     int `json:"free"`
	Leased   int `json:"leased"`
	// PoolOK is false when resourced did not answer: the numbers above are
	// the count of running local rounds alone, and max_slots is the hard max.
	PoolOK bool `json:"pool_ok"`
}

// handleLocalWorkers serves GET /api/local-workers.
func (s *Server) handleLocalWorkers(w http.ResponseWriter, r *http.Request) {
	st, err := s.openAgentJobStore()
	if err != nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	respondLocalWorkers(w, st, r.Context())
}

func respondLocalWorkers(w http.ResponseWriter, st *agentjob.Store, ctx context.Context) {
	c := &brainlease.Client{}
	pool := c.Pool(ctx)
	maxSlots := 0
	if pool.OK {
		maxSlots = pool.Total
	}
	n, err := st.LocalWorkers(maxSlots)
	if err != nil {
		http.Error(w, "local_workers: "+err.Error(), http.StatusInternalServerError)
		return
	}
	rounds, _ := st.LocalRounds()
	respondJSON(w, localWorkersResponse{
		Workers:  n,
		MaxSlots: maxSlots,
		Running:  len(rounds),
		Free:     pool.Free(),
		Leased:   pool.Leased,
		PoolOK:   pool.OK,
	})
}

// localWorkersRequest is the body of POST /api/local-workers.
type localWorkersRequest struct {
	Workers int `json:"workers"`
}

// handleLocalWorkersPost sets the local_workers setting (card lw-4). It
// never stops a running round: a lower count simply means no new local
// round starts until the count is under the cap (the rounds in flight keep
// their build slots).
func (s *Server) handleLocalWorkersPost(w http.ResponseWriter, r *http.Request) {
	st, err := s.openAgentJobStore()
	if err != nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	var req localWorkersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad body: "+err.Error(), http.StatusBadRequest)
		return
	}
	c := &brainlease.Client{}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	pool := c.Pool(ctx)
	maxSlots := 0
	if pool.OK {
		maxSlots = pool.Total
	}
	if err := st.SetLocalWorkers(req.Workers, maxSlots); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	respondLocalWorkers(w, st, ctx)
}
