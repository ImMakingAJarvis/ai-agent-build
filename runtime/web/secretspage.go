// secretspage.go is the Secrets page (card m9-6l): GET /ui/secrets lists
// loopd's stored secrets — name, bytes, updated — with a remove button
// per row and an add form (name + value). Values are write-only: the
// list carries metadata only, the add form posts the value once through
// client.SecretsAdd (POST /v1/secrets), and the page says so, because
// loopd never returns a stored value — to change a secret, remove it and
// add it again under the same name.
package web

import (
	"html/template"
	"net/http"
	"net/url"
	"time"
)

// secretsTemplates is the layout with only the Secrets page (card
// m9-6l): see the package comment in web.go for the content-block rule
// and why each page that redefines "content" keeps its own set.
var secretsTemplates = template.Must(template.ParseFS(assets,
	"templates/layout.html", "templates/secrets.html"))

// secretsData is what the Secrets template receives (card m9-6l): the
// rows from client.SecretsList, APIError when the read itself failed (a
// banner, not a 500, like the other pages), and ActionError for a failed
// add or remove carried back as ?error=.
type secretsData struct {
	PageData
	Secrets     []SecretInfo
	APIError    string
	ActionError string
}

// secretsPage serves GET /ui/secrets (card m9-6l): the metadata table,
// the write-only note, the add form and the per-row remove buttons, each
// posting to its own action route. ?fragment=1 executes only the
// "content" template, as the other pages do. Like Config, the page does
// not refresh on /ui/events — a live swap would drop what the owner is
// mid-type in the add form.
type secretsPage struct {
	client Client
}

func (p secretsPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := secretsData{
		PageData:    PageData{AsOf: time.Now().UTC().Format(time.RFC3339)},
		ActionError: r.URL.Query().Get("error"),
	}
	secrets, err := p.client.SecretsList(r.Context())
	if err != nil {
		data.APIError = err.Error()
	} else {
		data.Secrets = secrets
	}
	tpl := secretsTemplates
	if r.URL.Query().Get("fragment") == "1" {
		if frag := secretsTemplates.Lookup("content"); frag != nil {
			tpl = frag
		}
	}
	if err := tpl.Execute(w, data); err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
	}
}

// secretsAddAction answers POST /ui/secrets/add (card m9-6l): the add
// form's name and value fields, posted through client.SecretsAdd — the
// bearer token stays server side and the value never comes back. A value
// the API rejects (a bad name, an oversized value) answers 303 back to
// /ui/secrets carrying the error as ?error=; a stored secret answers 303
// back to the page, which re-reads the list.
type secretsAddAction struct {
	client Client
}

func (a secretsAddAction) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !originOK(r) {
		crossOrigin(w)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	target := "/ui/secrets"
	if err := a.client.SecretsAdd(r.Context(), r.FormValue("name"), r.FormValue("value")); err != nil {
		target += "?error=" + url.QueryEscape(err.Error())
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// secretsRemoveAction answers POST /ui/secrets/remove (card m9-6l): the
// per-row Remove button's name field, posted through
// client.SecretsRemove (DELETE /v1/secrets/{name}). A remove the API
// rejects (an unknown name) answers 303 back to /ui/secrets carrying the
// error as ?error=; a removed secret answers 303 back to the page, which
// re-reads the list.
type secretsRemoveAction struct {
	client Client
}

func (a secretsRemoveAction) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !originOK(r) {
		crossOrigin(w)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	target := "/ui/secrets"
	if err := a.client.SecretsRemove(r.Context(), r.FormValue("name")); err != nil {
		target += "?error=" + url.QueryEscape(err.Error())
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}