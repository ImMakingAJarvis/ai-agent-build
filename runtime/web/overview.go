package web

import (
	"net/http"
	"time"
)

// waitReasonOrder is the fixed order the API sends waiting counts in
// (card ELR-127 mirrors runtime/api's waitReasons): the page always
// shows the five reasons, with 0 for the ones the API sent none of.
var waitReasonOrder = []string{"operation", "approval", "model", "child", "user"}

// WaitingCount is one waiting count by reason, in the API's fixed order
// (card ELR-127).
type WaitingCount struct {
	Reason string
	Count  int
}

// NextRow is one "next five" row: the task, numbered from 1 for the
// table (card ELR-127).
type NextRow struct {
	Num     int
	NextJob
}

// overviewData is what the Overview page template receives (card
// ELR-127, M4.8d): the live Overview of card ELR-125 (embedded, so the
// template reads .Slots, .Models and .Alerts directly and .AsOf from
// the layout's stamp), the waiting counts and the numbered next rows
// prepared here, and APIError when the read failed — the page then
// renders a banner, not a 500.
type overviewData struct {
	PageData
	Overview
	WaitingCounts []WaitingCount
	NextRows      []NextRow
	APIError      string
}

// overviewPage serves GET /ui/ (card ELR-127, M4.8d): the Overview page
// — a card per slot, the waiting counts by reason, the next five ready
// tasks, the loaded models and the alerts, live from GET /v1/overview.
// html/template auto-escapes every value (a job title carrying a
// <script> tag renders as text). The page is read only — no forms, no
// approve button. ?fragment=1 executes only the "content" template: the
// <main> block the page's script swaps in after every /ui/events event.
type overviewPage struct {
	client Client
}

func (p overviewPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := overviewData{PageData: PageData{AsOf: time.Now().UTC().Format(time.RFC3339)}}
	ov, err := p.client.Overview(r.Context())
	if err != nil {
		data.APIError = err.Error()
	} else {
		data.Overview = ov
		for _, reason := range waitReasonOrder {
			data.WaitingCounts = append(data.WaitingCounts, WaitingCount{Reason: reason, Count: ov.Waiting[reason]})
		}
		for i, n := range ov.Next {
			data.NextRows = append(data.NextRows, NextRow{Num: i + 1, NextJob: n})
		}
	}
	tpl := pageTemplates
	if r.URL.Query().Get("fragment") == "1" {
		if frag := pageTemplates.Lookup("content"); frag != nil {
			tpl = frag
		}
	}
	if err := tpl.Execute(w, data); err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
	}
}
