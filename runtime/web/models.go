// models.go is the Models and memory page (card m9-6h): GET /ui/models
// renders what the engine serves and what the store remembers — the
// models table (name, slot), the warm slots table (slot, job), the
// current alerts, and the memory panel (the done/failed counts plus the
// last ten finished jobs, each linking to /ui/task/{id}). No new API:
// the page reads Overview (models, slots, alerts) and History (the
// memory panel) through the Client, so the bearer token stays
// server-side.
package web

import (
	"html/template"
	"net/http"
	"time"
)

// The memory panel's reads (card m9-6h): how many finished jobs one
// History call asks for to count them (the API caps at 200 too —
// api/history.go), and how many of them the panel's table lists (the
// last ten, most recent first).
const (
	modelsMemoryLimit = 200
	modelsRecentLimit = 10
)

// modelsTemplates is the layout with only the Models page (card
// m9-6h): see the package comment in web.go for the content-block rule
// and why each page that redefines "content" keeps its own set.
var modelsTemplates = template.Must(template.ParseFS(assets,
	"templates/layout.html", "templates/models.html"))

// modelsData is what the Models template receives (card m9-6h): the
// models, warm slots and alerts of the Overview read, the done/failed
// counts and the recent jobs of the History read, and the two reads'
// errors — the page renders a banner per failed read, not a 500, like
// the History page.
type modelsData struct {
	PageData
	Models        []Model
	Slots         []Slot
	Alerts        []Alert
	OverviewError string
	Done          int
	Failed        int
	Recent        []HistoryJob
	HistoryError  string
}

// modelsPage serves GET /ui/models (card m9-6h): the models table, the
// warm slots table, the alerts and the memory panel. ?fragment=1
// executes only the "content" template — the <main> block the page's
// script swaps in after every /ui/events tick.
type modelsPage struct {
	client Client
}

func (p modelsPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := modelsData{PageData: PageData{AsOf: time.Now().UTC().Format(time.RFC3339)}}
	ov, err := p.client.Overview(r.Context())
	if err != nil {
		data.OverviewError = err.Error()
	} else {
		data.Models, data.Slots, data.Alerts = ov.Models, ov.Slots, ov.Alerts
	}
	h, err := p.client.History(r.Context(), modelsMemoryLimit)
	if err != nil {
		data.HistoryError = err.Error()
	} else {
		for _, j := range h.Jobs {
			switch j.Status {
			case "done":
				data.Done++
			case "failed":
				data.Failed++
			}
		}
		if len(h.Jobs) > modelsRecentLimit {
			data.Recent = h.Jobs[:modelsRecentLimit]
		} else {
			data.Recent = h.Jobs
		}
	}
	tpl := modelsTemplates
	if r.URL.Query().Get("fragment") == "1" {
		if frag := modelsTemplates.Lookup("content"); frag != nil {
			tpl = frag
		}
	}
	if err := tpl.Execute(w, data); err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
	}
}