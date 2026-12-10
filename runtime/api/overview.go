// overview.go is the Overview and Waiting read endpoints (card ELR-125,
// M4.8b): GET /v1/overview answers the overview page in one redacted
// object — the warm slots, the waiting counts, the next ready loop jobs,
// the loaded models and the current alerts — and GET /v1/waiting answers
// the waiting page: one group per wait reason, in a fixed order, empty
// groups included.
package api

import (
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// ModelInfo is one model the engine serves (card ELR-125, M4.8b): the
// model name, the engine slot it is loaded in, and the measured tokens
// per second (card l3-7-wire-docs, L3.7) the rate table holds for it —
// 0, and the field omits, when the model has no measured rate yet.
type ModelInfo struct {
	Name string  `json:"name"`
	Slot int     `json:"slot"`
	TPS  float64 `json:"tps,omitempty"`
}

// Alert is one current problem the overview reports (card ELR-125,
// M4.8b). Level is the display weight ("error" or "warning"), Text the
// one line and Since when the condition began (RFC3339, empty when it has
// no known start).
type Alert struct {
	Level string `json:"level"`
	Text  string `json:"text"`
	Since string `json:"since"`
}

// waitReasons is the fixed order the wait reasons appear in — as the keys
// of the waiting counts on /v1/overview and as the groups of
// /v1/waiting (card ELR-125, M4.8b).
var waitReasons = []string{
	agentjob.WaitOperation,
	agentjob.WaitApproval,
	agentjob.WaitModel,
	agentjob.WaitChild,
	agentjob.WaitUser,
}

// handleOverview serves GET /v1/overview (card ELR-125, M4.8b):
// {slots:[{slot,job}], waiting:{operation,approval,model,child,user},
// next:[{id,title,priority}] (at most five), models:[{name,slot,tps}],
// alerts:[{level,text,since}]}. Slots come from Deps.Slots — the slot
// manager's warm map, sorted by slot id — nil answers the empty list;
// models from Deps.Models, nil answers the empty list; the alerts join
// the built-ins (draining, a lost op, an approval past its remind time)
// with Deps.Alerts, nil adds none. Every string passes the Redactor
// (writeJSON).
func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.deps.Store.List()
	if err != nil {
		httpError(w, http.StatusInternalServerError, "list jobs: %v", err)
		return
	}

	slots := []map[string]any{}
	if s.deps.Slots != nil {
		warm := s.deps.Slots()
		ids := make([]int, 0, len(warm))
		for id := range warm {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		for _, id := range ids {
			slots = append(slots, map[string]any{"slot": id, "job": warm[id]})
		}
	}

	waiting := map[string]int{}
	for _, reason := range waitReasons {
		waiting[reason] = 0
	}
	for _, j := range jobs {
		if j.Status == agentjob.Waiting {
			if _, ok := waiting[j.WaitReason]; ok {
				waiting[j.WaitReason]++
			}
		}
	}

	next := []map[string]any{}
	for _, j := range s.deps.Store.ListReadyLoop(5) {
		next = append(next, map[string]any{"id": j.ID, "title": j.Title, "priority": j.Priority})
	}

	models := []ModelInfo{}
	if s.deps.Models != nil {
		if m := s.deps.Models(r.Context()); m != nil {
			models = m
		}
	}

	alerts := s.builtinAlerts(jobs)
	if s.deps.Alerts != nil {
		alerts = append(alerts, s.deps.Alerts()...)
	}

	s.writeJSON(w, map[string]any{
		"slots":   slots,
		"waiting": waiting,
		"next":    next,
		"models":  models,
		"alerts":  alerts,
	})
}

// builtinAlerts is the alert set the API computes itself (card ELR-125,
// M4.8b, suspended model added in m6-2l): a started drain, a suspended
// model (when the Suspender is wired and reports one), every op with
// status lost, and every pending approval past its remind time. Since is
// the condition's start — the op's start, the approval's remind time —
// empty when there is none.
func (s *Server) builtinAlerts(jobs []agentjob.Job) []Alert {
	alerts := []Alert{}
	if s.Draining() {
		alerts = append(alerts, Alert{Level: "warning", Text: "draining"})
	}
	if s.deps.Suspender != nil && s.deps.Suspender.Suspended() {
		alerts = append(alerts, Alert{
			Level: "warning",
			Text:  fmt.Sprintf("model %s is suspended", s.deps.Suspender.ModelID()),
		})
	}
	now := time.Now().UTC()
	for _, j := range jobs {
		ops, err := s.deps.Store.Ops(j.ID)
		if err != nil {
			continue
		}
		for _, op := range ops {
			if op.Status != agentjob.OpLost {
				continue
			}
			since := ""
			if op.StartedAt != nil {
				since = op.StartedAt.UTC().Format(time.RFC3339)
			}
			alerts = append(alerts, Alert{
				Level: "error",
				Text:  fmt.Sprintf("op %s of job %s is lost", op.ID, j.ID),
				Since: since,
			})
		}
		appr, err := s.deps.Store.Approvals(j.ID)
		if err != nil {
			continue
		}
		for _, a := range appr {
			if a.Status != agentjob.ApprovalPending || a.RemindAt == nil || now.Before(*a.RemindAt) {
				continue
			}
			alerts = append(alerts, Alert{
				Level: "warning",
				Text:  fmt.Sprintf("approval %s of job %s pending past its remind time", a.ID, j.ID),
				Since: a.RemindAt.UTC().Format(time.RFC3339),
			})
		}
	}
	return alerts
}

// handleWaiting serves GET /v1/waiting (card ELR-125, M4.8b):
// {groups:[{reason,tasks:[{id,title,waiting_since,seconds,snapshot:
// {file,tokens,bytes,tier}}]}]} — one group per wait reason in the fixed
// order operation, approval, model, child, user, empty groups present.
// seconds is the whole seconds the job has waited; snapshot is null when
// the job saved none.
func (s *Server) handleWaiting(w http.ResponseWriter, _ *http.Request) {
	groups := []map[string]any{}
	for _, reason := range waitReasons {
		tasks := []map[string]any{}
		for _, j := range s.deps.Store.WaitingJobs() {
			if j.WaitReason != reason {
				continue
			}
			tasks = append(tasks, waitingTask(j))
		}
		groups = append(groups, map[string]any{"reason": reason, "tasks": tasks})
	}
	s.writeJSON(w, map[string]any{"groups": groups})
}

// waitingTask is one task row of /v1/waiting (card ELR-125).
func waitingTask(j agentjob.Job) map[string]any {
	seconds := 0
	if ts, err := time.Parse(time.RFC3339, j.WaitingSince); err == nil {
		if d := time.Since(ts); d > 0 {
			seconds = int(d.Seconds())
		}
	}
	var snapshot map[string]any
	if j.Snapshot != nil {
		snapshot = map[string]any{
			"file":   j.Snapshot.File,
			"tokens": j.Snapshot.Tokens,
			"bytes":  j.Snapshot.Bytes,
			"tier":   j.Snapshot.Tier,
		}
	}
	return map[string]any{
		"id":            j.ID,
		"title":         j.Title,
		"waiting_since": j.WaitingSince,
		"seconds":       seconds,
		"snapshot":      snapshot,
	}
}
