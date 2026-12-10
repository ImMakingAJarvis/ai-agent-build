// Package web is the web shell for the runtime pages (card ELR-126,
// M4.8c): the skeleton every page uses. It reads only the loopd API —
// through a Client, with the bearer token added server side, so the
// browser never holds it — and is loopback only: LoopbackOnly answers
// 403 for a RemoteAddr that is not 127.0.0.1 or ::1, and for any
// request carrying an X-Forwarded-For header. Templates and static
// files are embedded with go:embed (no Node build step, no CDN); every
// <time datetime> is rewritten client side with moment into the viewer's
// local timezone.
//
// Page templates build on templates/layout.html: the layout's header
// (title, the Overview | Waiting | Queue nav, the as-of stamp) wraps a
// "content"
// block it defines with a placeholder, and a page template redefines
// "content" (a template parsed later wins, so the page's content
// replaces the placeholder). Each page that redefines "content" keeps
// its own template set — pageTemplates here is the layout with the
// Overview page, waitingTemplates in waiting.go the layout with the
// Waiting page — because one shared set would end with the last page
// parsed. Executing the root renders the whole document, executing the
// "content" template renders a page's fragment — the <main> block a
// ?fragment=1 refresh swaps in, with no layout.
package web

import (
	"context"
	"embed"
	"html/template"
	"io"
	"io/fs"
	"net"
	"net/http"
)

//go:embed templates/*.html static/*
var assets embed.FS

// pageTemplates is the layout together with the Overview page template
// (see the package comment for the content-block rule and why each page
// that redefines "content" keeps its own set).
var pageTemplates = template.Must(template.ParseFS(assets,
	"templates/layout.html", "templates/overview.html"))

// staticFiles is the embedded static directory (ui.css, moment.min.js).
var staticFiles = mustSub(assets, "static")

func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		// The embed pattern is static in this package; this cannot fail.
		panic(err)
	}
	return sub
}

// Client is what the pages read from the loopd API (card ELR-126): the
// two one-shot read endpoints of card ELR-125 (M4.8b), the event stream
// (M4.1d), the queue read and the four queue writes (card m5-6l), and
// the topology feed (card m9-6d). The Task reads and Decide (card
// m9-6f) back the Task page and its approvals panel; History (card
// m9-6g) backs the History page; ConfigDoc and SaveConfig (card
// m9-6i) back the Config page; SecretsList, SecretsAdd and
// SecretsRemove (card m9-6l) back the Secrets page.
type Client interface {
	Overview(ctx context.Context) (Overview, error)
	Waiting(ctx context.Context) (Waiting, error)
	Events(ctx context.Context) (io.ReadCloser, error)
	Queue(ctx context.Context) (Queue, error)
	Order(ctx context.Context, ids []string) error
	Hold(ctx context.Context, id, reason string) error
	Release(ctx context.Context, id string) error
	SetClass(ctx context.Context, id, class string) error
	Connections(ctx context.Context) (Conns, error)
	Task(ctx context.Context, id string) (Task, error)
	TaskMessages(ctx context.Context, id string) ([]Message, error)
	TaskApprovals(ctx context.Context, id string) ([]Approval, error)
	Decide(ctx context.Context, id, approvalID, decision, hash string) error
	History(ctx context.Context, limit int) (History, error)
	ConfigDoc(ctx context.Context) (ConfigDoc, error)
	SaveConfig(ctx context.Context, yaml string) error
	SecretsList(ctx context.Context) ([]SecretInfo, error)
	SecretsAdd(ctx context.Context, name, value string) error
	SecretsRemove(ctx context.Context, name string) error
}

// PageData is what the shell templates receive: AsOf is the render time
// (RFC3339) the layout's stamp shows, rewritten client side into the
// viewer's local timezone.
type PageData struct {
	AsOf string
}

// New builds the web shell's root handler (card ELR-126): a mux for the
// Overview page (/ui/, card ELR-127), the Waiting page (/ui/waiting,
// card ELR-128), the Queue page (/ui/queue, card m5-6m) and its write
// forms (POST /ui/queue/hold, /release, /class and /move, card m5-6n, plus
// /order and /unpin for the drag re-order, card m5-6o), the Connections
// and Plugins pages (/ui/connections, /ui/plugins, card m9-6e), the Task
// page and its approvals form (/ui/task/{id} and
// /ui/task/{id}/approvals, card m9-6f), the History page (/ui/history,
// card m9-6g), the Models and memory page (/ui/models, card m9-6h), the
// Config page and its save form (/ui/config and /ui/config/save, card
// m9-6j), the Secrets page and its add and remove forms (/ui/secrets,
// /ui/secrets/add, /ui/secrets/remove, card m9-6l), the embedded
// static files (/ui/static/) and the event proxy (/ui/events), wrapped in
// LoopbackOnly. The more specific /ui/waiting,
// /ui/queue and /ui/queue/* patterns win over the /ui/ subtree.
func New(c Client) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /ui/", overviewPage{client: c})
	mux.Handle("GET /ui/waiting", waitingPage{client: c})
	mux.Handle("GET /ui/queue", queuePage{client: c})
	mux.Handle("GET /ui/connections", connectionsPage{client: c})
	mux.Handle("GET /ui/plugins", pluginsPage{client: c})
	mux.Handle("GET /ui/task/{id}", taskPage{client: c})
	mux.Handle("POST /ui/queue/hold", holdAction{client: c})
	mux.Handle("POST /ui/queue/release", releaseAction{client: c})
	mux.Handle("POST /ui/queue/class", classAction{client: c})
	mux.Handle("POST /ui/queue/move", moveAction{client: c})
	mux.Handle("POST /ui/queue/order", orderAction{client: c})
	mux.Handle("POST /ui/queue/unpin", unpinAction{client: c})
	mux.Handle("POST /ui/task/{id}/approvals", taskApprovalsAction{client: c})
	mux.Handle("GET /ui/history", historyPage{client: c})
	mux.Handle("GET /ui/models", modelsPage{client: c})
	mux.Handle("GET /ui/config", configPage{client: c})
	mux.Handle("POST /ui/config/save", configSaveAction{client: c})
	mux.Handle("GET /ui/secrets", secretsPage{client: c})
	mux.Handle("POST /ui/secrets/add", secretsAddAction{client: c})
	mux.Handle("POST /ui/secrets/remove", secretsRemoveAction{client: c})
	mux.Handle("GET /ui/static/", http.StripPrefix("/ui/static/", http.FileServerFS(staticFiles)))
	mux.HandleFunc("GET /ui/events", eventsProxy{client: c}.ServeHTTP)
	return LoopbackOnly(mux)
}

// eventsProxy streams the loopd event stream to the browser unchanged
// (card ELR-126): GET /ui/events forwards the Client's /v1/events body —
// Content-Type text/event-stream, flushed per chunk — and ends when the
// browser leaves. A loopd that is down gives 502 with a one-line page,
// not a hang.
type eventsProxy struct {
	client Client
}

func (p eventsProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := p.client.Events(r.Context())
	if err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		io.WriteString(w, "<!doctype html><title>event stream down</title><p>The event stream is not available: loopd is down.</p>")
		return
	}
	defer body.Close()
	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	buf := make([]byte, 32<<10)
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return // the browser left
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rerr != nil {
			return // the stream ended: loopd closed it, or the context went away
		}
	}
}

// LoopbackOnly answers 403 when the request does not come from the box
// itself (card ELR-126): a RemoteAddr that is not 127.0.0.1 or ::1, or
// any X-Forwarded-For header — the shell is not behind a proxy, and one
// that claims to be gets no page.
func LoopbackOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header["X-Forwarded-For"] != nil {
			forbidden(w)
			return
		}
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !isLoopback(host) {
			forbidden(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func forbidden(w http.ResponseWriter) {
	http.Error(w, "loopback only", http.StatusForbidden)
}
