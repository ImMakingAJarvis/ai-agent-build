// history.go is the History page (card m9-6g): GET /ui/history renders
// the finished-jobs feed of GET /v1/history — the done and failed jobs,
// newest first — as a table (id, title, state, driver, finished as a
// <time datetime> the layout's script rewrites with moment) with every
// row linking to the task page for its id, and a limit input that caps
// how many rows the page asks the API for. The read goes through the
// Client's History method, so the bearer token stays server-side.
package web

import (
	"html/template"
	"net/http"
	"strconv"
	"time"
)

// The page's ?limit=: the default when the query carries none, and the
// cap when it asks for more (the API caps at 200 too — api/history.go).
const (
	historyDefaultLimit = 20
	historyMaxLimit     = 200
)

// historyTemplates is the layout with only the History page (card
// m9-6g): see the package comment in web.go for the content-block rule
// and why each page that redefines "content" keeps its own set.
var historyTemplates = template.Must(template.ParseFS(assets,
	"templates/layout.html", "templates/history.html"))

// historyData is what the History template receives (card m9-6g): the
// finished jobs in the feed's order (most recent first), the limit the
// page rendered for, and APIError when the read failed — the page then
// renders a banner, not a 500, like the Connections page.
type historyData struct {
	PageData
	Limit    int
	Jobs     []HistoryJob
	APIError string
}

// historyPage serves GET /ui/history (card m9-6g): the finished jobs,
// newest first, each row linking to /ui/task/{id}. ?limit= caps the rows
// (default 20, max 200; anything else falls back to the default).
// ?fragment=1 executes only the "content" template — the <main> block
// the page's script swaps in after every /ui/events tick.
type historyPage struct {
	client Client
}

func (p historyPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := historyData{PageData: PageData{AsOf: time.Now().UTC().Format(time.RFC3339)},
		Limit: historyDefaultLimit}
	if qs := r.URL.Query().Get("limit"); qs != "" {
		if n, err := strconv.Atoi(qs); err == nil && n > 0 {
			data.Limit = n
		}
	}
	if data.Limit > historyMaxLimit {
		data.Limit = historyMaxLimit
	}
	h, err := p.client.History(r.Context(), data.Limit)
	if err != nil {
		data.APIError = err.Error()
	} else {
		data.Jobs = h.Jobs
	}
	tpl := historyTemplates
	if r.URL.Query().Get("fragment") == "1" {
		if frag := historyTemplates.Lookup("content"); frag != nil {
			tpl = frag
		}
	}
	if err := tpl.Execute(w, data); err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
	}
}
