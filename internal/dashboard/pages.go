package dashboard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// First-paint page size for unbounded dashboard lists.
const listPageSize = 25

// ListPage is one window over a larger on-disk list. History is not deleted.
type ListPage struct {
	Offset     int
	Limit      int
	Total      int
	Shown      int
	NextOffset int
	HasMore    bool
	Hidden     int
}

func parseOffset(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if n < 0 {
		return 0
	}
	return n
}

func window[T any](all []T, offset, limit int) (page []T, info ListPage) {
	if limit <= 0 {
		limit = listPageSize
	}
	if offset < 0 {
		offset = 0
	}
	total := len(all)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	page = all[offset:end]
	info = ListPage{
		Offset:     offset,
		Limit:      limit,
		Total:      total,
		Shown:      end,
		NextOffset: end,
		HasMore:    end < total,
		Hidden:     total - end,
	}
	return page, info
}

func slimAgentJob(j agentjob.Job) agentjob.Job {
	j.Instructions = ""
	j.Summary = ""
	return j
}

// JobCounts is the at-a-glance tally of the agent job store, shown above the
// recent-jobs table: the queue's live state in one row, so "how much work is
// waiting and how much is broken" does not need the Workers panel or the CLI.
type JobCounts struct {
	Ready   int `json:"ready"`
	Running int `json:"running"`
	Waiting int `json:"waiting"`
	Held    int `json:"held"` // parked + paused
	// Parked and Paused split Held. The pile out of the active queue is not
	// one thing: a dep-blocked or nightly job clears on its own schedule, a
	// held one waits for the owner. Held stays for the total and for callers
	// that only need "out of the queue".
	Parked  int `json:"parked"`
	Paused  int `json:"paused"`
	Failed  int `json:"failed"`
	Done    int `json:"done"`
	Skipped int `json:"skipped"`
}

// Total is the number of jobs the tally covers.
func (c JobCounts) Total() int {
	return c.Ready + c.Running + c.Waiting + c.Held + c.Failed + c.Done + c.Skipped
}

// countAgentJobs tallies the store by status.
func countAgentJobs(jobs []agentjob.Job) JobCounts {
	var c JobCounts
	for _, j := range jobs {
		switch j.Status {
		case agentjob.Ready:
			c.Ready++
		case agentjob.Running, agentjob.Claimed:
			c.Running++
		case agentjob.Waiting:
			c.Waiting++
		case agentjob.Parked:
			c.Held++
			c.Parked++
		case agentjob.Paused:
			c.Held++
			c.Paused++
		case agentjob.Failed:
			c.Failed++
		case agentjob.Done:
			c.Done++
		case agentjob.Skipped:
			c.Skipped++
		}
	}
	return c
}

func rankAgentStatus(status string) int {
	switch status {
	case agentjob.Running:
		return 0
	case agentjob.Claimed:
		return 1
	case agentjob.Waiting:
		// In flight, parked on external work — above the not-yet-started.
		return 2
	case agentjob.Ready:
		return 3
	case agentjob.Paused:
		return 4
	case agentjob.Failed:
		return 5
	default:
		return 6
	}
}

func orderAgentJobs(jobs []agentjob.Job) []agentjob.Job {
	out := make([]agentjob.Job, len(jobs))
	copy(out, jobs)
	for i := range out {
		out[i] = slimAgentJob(out[i])
	}
	// insertion sort is fine for a few hundred rows
	for i := 1; i < len(out); i++ {
		j := i
		for j > 0 && agentLess(out[j], out[j-1]) {
			out[j], out[j-1] = out[j-1], out[j]
			j--
		}
	}
	return out
}

func agentLess(a, b agentjob.Job) bool {
	ra, rb := rankAgentStatus(a.Status), rankAgentStatus(b.Status)
	if ra != rb {
		return ra < rb
	}
	if a.StartedAt != b.StartedAt {
		return a.StartedAt > b.StartedAt
	}
	return a.ID < b.ID
}

// settingsPageData is the template data for GET /settings (pf-2, the
// plan-flow upgrades): the plan-flow defaults form. The dropdown
// options are the enabled registry models with each field's role, read
// per request; Current is the saved document the form preselects.
type settingsPageData struct {
	Planners    []modelOption     // enabled registry models, planner role
	Designers   []modelOption     // enabled registry models, designer role
	Executors   []modelOption     // enabled registry models, executor role
	Clouds      []modelOption     // enabled cloud models, executor role
	Fixers      []modelOption     // error fixers (eq-2): executor models + cloud models
	Efforts     []string          // settings.Efforts, in order
	Downloaded  []downloadedModel // model files on the drives, newest first
	Current     settings.Settings
	TagsText    string            // Current.CloudTags joined with ", " for the text box
	RegistryErr string            // non-empty when the registry could not be read
	LoadErr     string            // non-empty when the settings file could not be parsed
	Users       []settingsUserRow // mu-8: the per-user priority / GPU-preempt rows
	UsersErr    string            // non-empty when users.json could not be read

	// Plugins (plg-7): PluginsData is the JSON payload the page's JS
	// renders the Plugins section from — {"plugins": the manifests and
	// live status fetched from plugind, "current": the stored settings.
	// plugins map, "modelRoles": role → dropdown options}. PluginsErr is
	// non-empty when the host was unreachable at render time; the section
	// then shows one banner line and no cards.
	PluginsData string
	PluginsErr  string
	// pgq-3: the shared endpoints and what has to be restarted when one
	// moves. The restart lists come from the embedded specs, so they name
	// the services that actually declare the dependency.
	Infra    settings.Infra
	InfraPG  []restartRow
	InfraMQ  []restartRow
	InfraErr string // non-empty when the specs could not be read

	// InfraAdvertised is the broker endpoint remote/LAN clients are told
	// to use ("111.1.2.27:5671, tls on"). Read-only: it is a fact about
	// this box's listener, not an editable setting (JDB t10).
	InfraAdvertised string
}

// settingsUserRow is one row of the /settings per-user table (mu-8,
// docs/multi-user.md §5): the record from users.json plus its effective
// values. Priority holds the settings override when there is one (nil =
// the input stays empty = "no override, role default") — the effective
// value is shown as a hint either way.
type settingsUserRow struct {
	ID          string
	DisplayName string
	Role        string
	Effective   int  // users.Effective's priority (the bump base)
	CanPreempt  bool // users.Effective's GPU-preempt right
	Priority    *int // the settings override, when set (nil = no override)
}

// handleSettingsPage renders GET /settings: the plan-flow defaults form
// (pf-2). Saving posts the form to PUT /api/settings (pf-1), which
// validates the document against the same registry. A broken registry or
// a corrupt settings file does not take the page down: it renders with
// a banner and whatever the other store still offers. The per-user
// section (mu-8) reads users.json the same way — a corrupt file renders
// a banner and no rows.
func (s *Server) handleSettingsPage(w http.ResponseWriter, r *http.Request) {
	data := settingsPageData{Efforts: settings.Efforts}
	st, err := settings.Load(s.settingsPath)
	if err != nil {
		data.LoadErr = err.Error()
		st = settings.Default()
	}
	data.TagsText = strings.Join(st.CloudTags, ", ")

	// pgq-3: the shared endpoints, and the services that must be restarted
	// when one moves. A spec-read failure is a banner, not a page failure.
	data.Infra = st.Infra
	data.InfraAdvertised = settings.AdvertisedRabbitMQ()
	data.InfraPG, err = restartList("postgres")
	if err != nil {
		data.InfraErr = err.Error()
	}
	data.InfraMQ, err = restartList("rabbitmq")
	if err != nil && data.InfraErr == "" {
		data.InfraErr = err.Error()
	}

	reg, err := registry.Load(s.modelsPath)
	if err != nil {
		data.RegistryErr = err.Error()
	} else {
		st = canonicalModels(reg, st)
		data.Planners = roleOptions(reg, "planner", st.DefaultPlanner)
		data.Designers = roleOptions(reg, "designer", st.DefaultDesigner)
		data.Executors = roleOptions(reg, "executor", st.DefaultExecutor)
		data.Clouds = cloudExecutorOptions(reg, st.CloudExecutor)
		data.Fixers = fixerOptions(reg, st.ErrorFixer)
	}

	data.Current = st
	data.Downloaded = downloadedModels(loadModelLibrary(modelFetchDir()).Models)

	// plg-7: the Plugins section. The manifests come from the plugin host
	// (the one declaration source — a new plugin needs no dashboard
	// change); when the host is down the section renders as one banner and
	// no switches, because nothing is running to switch. Model-typed fields
	// get their dropdown options from the same registry the page already
	// reads, keyed by the field's role.
	statuses, perr := s.fetchPlugins(r.Context())
	if perr != nil {
		data.PluginsErr = perr.Error()
	} else {
		roles := map[string]bool{}
		for _, st := range statuses {
			for _, f := range st.Settings {
				if f.Type == plugin.TypeModel && f.Role != "" {
					roles[f.Role] = true
				}
			}
		}
		modelRoles := map[string][]modelOption{}
		if reg != nil {
			for role := range roles {
				models, rerr := reg.ByRole(role)
				if rerr != nil {
					continue // ByRole only errors on an unknown role; an empty select is honest
				}
				opts := make([]modelOption, 0, len(models))
				for _, m := range models {
					if m.AliasOf != "" {
						continue
					}
					opts = append(opts, modelOption{Value: m.ID, Label: modelLabel(m)})
				}
				modelRoles[role] = opts
			}
		}
		payload, merr := json.Marshal(map[string]any{
			"plugins":    statuses,
			"current":    st.Plugins,
			"modelRoles": modelRoles,
		})
		if merr != nil {
			data.PluginsErr = merr.Error()
		} else {
			// json.Marshal escapes <, > and &, so the payload is safe
			// inside the page's <script type="application/json"> tag.
			data.PluginsData = string(payload)
		}
	}

	// mu-8: the per-user rows. A missing users.json yields the default
	// owner (users.Load); a corrupt one is a banner, not a page failure.
	if us, uerr := users.Load(s.usersPath); uerr != nil {
		data.UsersErr = uerr.Error()
	} else {
		for _, u := range us {
			row := settingsUserRow{ID: u.ID, DisplayName: u.DisplayName, Role: u.Role}
			if row.DisplayName == "" {
				row.DisplayName = u.ID
			}
			row.Effective, row.CanPreempt = users.Effective(u.ID, us, st.Users)
			if ov, has := st.Users[u.ID]; has {
				row.Priority = ov.Priority
			}
			data.Users = append(data.Users, row)
		}
	}

	s.renderPage(w, "settings.html", data)
}

// handleResourcesPage renders the resources page (uix-7): one card per
// machine with the VRAM/RAM bars, slice lists and tooltips. The server
// sends no data — the page fetches GET /api/resources (uix-6) every 5 s
// and draws the view itself, so a dead source shows the last good view
// with a "stale" badge instead of an error page.
func (s *Server) handleResourcesPage(w http.ResponseWriter, r *http.Request) {
	s.renderPage(w, "resources.html", nil)
}

// handleMachinesPage renders GET /machines: the Machines view (MVW) from
// gatherMachines, server-side, so the first paint is complete and the page
// works without JS — the template's 3 s poll then redraws from /api/machines.
// A failing probe is not a render failure: gatherMachines reports each one in
// the returned errors slice, the handler passes it through to the payload
// (the template draws one banner line per error), and whatever the other
// probes answered still renders.
func (s *Server) handleMachinesPage(w http.ResponseWriter, r *http.Request) {
	machines, probeErrs := gatherMachines(r.Context(), s.prober)
	machines.Errors = probeErrs
	s.renderPage(w, "machines.html", machines)
}

// handleMachinesAPI answers GET /api/machines: the whole Machines view as
// one JSON body, the feed the /machines page's 3 s poll redraws from. The
// errors array is always present — empty when every probe answered — so a
// client can tell "no probe failures" from a missing field (the wire tag
// carries no omitempty for exactly this reason).
func (s *Server) handleMachinesAPI(w http.ResponseWriter, r *http.Request) {
	machines, probeErrs := gatherMachines(r.Context(), s.prober)
	if probeErrs == nil {
		probeErrs = []string{}
	}
	machines.Errors = probeErrs
	respondJSON(w, machines)
}

// roleOptions lists the enabled registry models with role as dropdown
// options, in file order. The saved value is appended when it is no
// longer offered (disabled or removed since it was saved) so re-saving
// the untouched form round-trips the current document — and the PUT's
// 400 names the problem — instead of silently switching to the first
// option.
func roleOptions(reg *registry.File, role, current string) []modelOption {
	models, err := reg.ByRole(role)
	if err != nil {
		return nil // ByRole only errors on an unknown role; both callers pass constants
	}
	opts := make([]modelOption, 0, len(models)+1)
	for _, m := range models {
		if m.AliasOf != "" {
			continue
		}
		opts = append(opts, modelOption{Value: m.ID, Label: modelLabel(m)})
	}
	return withCurrent(opts, reg, current)
}

// cloudExecutorOptions is roleOptions narrowed to location cloud: the
// cloud executor is what the task policy (pf-4) falls back to when a
// task must not run on a local model, so a local model is not offered.
func cloudExecutorOptions(reg *registry.File, current string) []modelOption {
	models, err := reg.ByRole("executor")
	if err != nil {
		return nil
	}
	var opts []modelOption
	for _, m := range models {
		if m.Location == "cloud" && m.AliasOf == "" {
			opts = append(opts, modelOption{Value: m.ID, Label: modelLabel(m)})
		}
	}
	return withCurrent(opts, reg, current)
}

// fixerOptions lists the error-fixer dropdown (eq-2): the enabled
// registry models with the executor role, plus the enabled cloud models
// — the cloud drivers. A fixer may be a model without the executor role
// (the default claude-opus-5-5 is planner-only); errq.FixerDriver maps
// every id offered here to its driver. The saved value is appended when
// the registry no longer offers it (withCurrent), so re-saving the
// untouched form round-trips the document.
func fixerOptions(reg *registry.File, current string) []modelOption {
	opts := roleOptions(reg, "executor", "")
	seen := make(map[string]bool, len(opts))
	for _, o := range opts {
		seen[o.Value] = true
	}
	for _, m := range reg.Models {
		if !m.Enabled || m.AliasOf != "" || m.Location != "cloud" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		opts = append(opts, modelOption{Value: m.ID, Label: modelLabel(m)})
	}
	if current == "local" { // a driver name, not a registry id (errq.FixerDriver)
		return append(opts, modelOption{Value: current, Label: "Local brain, whichever model it runs (local)"})
	}
	return withCurrent(opts, reg, current)
}

// canonicalModels replaces old model names in the saved settings with the
// model they stand for (alias_of), so the form selects what really runs and
// the next save stores it.
func canonicalModels(reg *registry.File, st settings.Settings) settings.Settings {
	st.DefaultPlanner = reg.Canonical(st.DefaultPlanner)
	st.DefaultDesigner = reg.Canonical(st.DefaultDesigner)
	st.DefaultExecutor = reg.Canonical(st.DefaultExecutor)
	st.CloudExecutor = reg.Canonical(st.CloudExecutor)
	st.ErrorFixer = reg.Canonical(st.ErrorFixer)
	return st
}

// withCurrent appends current to opts when no option carries it, so a
// saved value the registry no longer offers stays visible (and
// round-trippable) on the form.
func withCurrent(opts []modelOption, reg *registry.File, current string) []modelOption {
	if current == "" {
		return opts
	}
	for _, o := range opts {
		if o.Value == current {
			return opts
		}
	}
	label := current + " — currently set, not offered"
	if m, ok := reg.Get(current); ok {
		label = modelLabel(m) + " — currently set, not offered"
	}
	return append(opts, modelOption{Value: current, Label: label})
}

// modelLabel renders one registry model for a dropdown: the display
// name first, the id next to it — the owner cross-references ids from
// job specs and logs.
func modelLabel(m registry.Model) string {
	return fmt.Sprintf("%s (%s)", m.DisplayName, m.ID)
}
