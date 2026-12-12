// configpage.go is the Config page (card m9-6j): GET /ui/config edits
// loopd's YAML — a textarea prefilled with the file's current yaml, the
// valid/error line the GET answers, and a Save form that posts the
// textarea through client.SaveConfig (POST /v1/config, card m9-6i),
// which validates before it replaces the file. A saved change applies
// on restart: the page says so, because the running daemon keeps the
// config it loaded.
package web

import (
	"html/template"
	"net/http"
	"net/url"
	"time"
)

// configTemplates is the layout with only the Config page (card
// m9-6j): see the package comment in web.go for the content-block rule
// and why each page that redefines "content" keeps its own set.
var configTemplates = template.Must(template.ParseFS(assets,
	"templates/layout.html", "templates/config.html"))

// configData is what the Config template receives (card m9-6j): the
// yaml, verdict and error of the ConfigDoc read, APIError when the read
// itself failed (a banner, not a 500, like the other pages), and
// ActionError for a failed save carried back as ?error=.
type configData struct {
	PageData
	Yaml        string
	Valid       bool
	Err         string
	APIError    string
	ActionError string
}

// configPage serves GET /ui/config (card m9-6j): the textarea prefills
// with the current yaml, the line under the heading reports whether the
// file parses and validates (with the API's error when it does not),
// and the Save button posts the textarea to /ui/config/save. ?fragment=1
// executes only the "content" template, as the other pages do. The page
// does not refresh on /ui/events — a live swap would drop whatever the
// owner is mid-edit in the textarea.
type configPage struct {
	client Client
}

func (p configPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := configData{
		PageData:    PageData{AsOf: time.Now().UTC().Format(time.RFC3339)},
		ActionError: r.URL.Query().Get("error"),
	}
	cd, err := p.client.ConfigDoc(r.Context())
	if err != nil {
		data.APIError = err.Error()
	} else {
		data.Yaml, data.Valid, data.Err = cd.Yaml, cd.Valid, cd.Err
	}
	tpl := configTemplates
	if r.URL.Query().Get("fragment") == "1" {
		if frag := configTemplates.Lookup("content"); frag != nil {
			tpl = frag
		}
	}
	if err := tpl.Execute(w, data); err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
	}
}

// configSaveAction answers POST /ui/config/save (card m9-6j): the Save
// form's textarea (the yaml field), posted through client.SaveConfig —
// the bearer token stays server side. A save the API rejects (a parse
// or validation failure) answers 303 back to /ui/config carrying the
// error as ?error=; a saved file answers 303 back to the page, which
// re-reads it and shows the new yaml with its verdict.
type configSaveAction struct {
	client Client
}

func (a configSaveAction) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !originOK(r) {
		crossOrigin(w)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	target := "/ui/config"
	if err := a.client.SaveConfig(r.Context(), r.FormValue("yaml")); err != nil {
		target += "?error=" + url.QueryEscape(err.Error())
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}