// chat.go is the Chat page of the web shell (card m9-7f): GET /ui/chat
// where the owner talks to the runtime's own model — its engine, a
// dedicated slot, the reply streamed server side; no external LLM, the
// bearer token never reaches the browser (the Client adds it). The page
// follows the mock-up (docs/runtime/mockups/chat.html, card m9-7a) and
// the overview/waiting page pattern: its own template set (layout +
// chat.html), the state read through the Client (ChatSessions), and the
// session's events followed through the per-session proxy. When the
// owner hands the model a plan, the model's submit_task calls create
// real runtime tasks (card m9-7c) and each one lands in the page's task
// strip as a chip linked to its task page.
package web

import (
	"encoding/json"
	"html/template"
	"io"
	"net/http"
	"time"
)

// chatTemplates is the layout with only the Chat page (card m9-7f): the
// per-page template set the Overview and Waiting pages use — the set's
// "content" is chat.html's (see the package comment for the rule).
var chatTemplates = template.Must(template.ParseFS(assets,
	"templates/layout.html", "templates/chat.html"))

// chatData is what the Chat page template receives (card m9-7f): the
// sessions GET /v1/chat answered, Session the one the page restores
// (the last in the list — the API lists sessions oldest first; nil when
// there are none, the new-session state), and APIError when the read
// failed — the page then renders a banner, not a 500.
type chatData struct {
	PageData
	Sessions []ChatSession
	Session  *ChatSession
	APIError string
}

// chatPage serves GET /ui/chat (card m9-7f): the chat session the page
// restores with its messages (owner and model distinct, every stamp a
// <time datetime> the layout's moment snippet renders local), the tasks
// the session created as chips, and the input row. html/template
// auto-escapes every value. The send and the streaming are the page's
// inline script's doing (chat.html) — through POST /ui/chat/send and
// GET /ui/chat/events, never straight to loopd.
type chatPage struct {
	client Client
}

func (p chatPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := chatData{PageData: PageData{AsOf: time.Now().UTC().Format(time.RFC3339)}}
	sessions, err := p.client.ChatSessions(r.Context())
	if err != nil {
		data.APIError = err.Error()
	} else {
		data.Sessions = sessions
		if len(sessions) > 0 {
			data.Session = &sessions[len(sessions)-1]
		}
	}
	if err := chatTemplates.Execute(w, data); err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
	}
}

// chatSendAction serves POST /ui/chat/send (card m9-7f): the page's
// script posts the form {session, message} here (an empty session
// starts a new one) and the handler is thin — it forwards to
// Client.ChatSend, which adds the bearer token server side, and answers
// the JSON the script follows the stream with: {"session": "<id>"}. The
// cross-origin rule applies as with the queue forms (originOK); a
// missing message is a 400 and a failed send a 502, each as
// {"error": "..."} for the script to show.
type chatSendAction struct {
	client Client
}

func (p chatSendAction) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !originOK(r) {
		crossOrigin(w)
		return
	}
	if err := r.ParseForm(); err != nil {
		chatSendError(w, http.StatusBadRequest, "bad form")
		return
	}
	message := r.FormValue("message")
	if message == "" {
		chatSendError(w, http.StatusBadRequest, "missing message")
		return
	}
	id, err := p.client.ChatSend(r.Context(), r.FormValue("session"), message)
	if err != nil {
		chatSendError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		Session string `json:"session"`
	}{Session: id})
}

func chatSendError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(struct {
		Error string `json:"error"`
	}{Error: msg})
}

// chatEventsProxy streams one chat session's event stream to the
// browser unchanged (card m9-7f), the eventsProxy pattern: GET
// /ui/chat/events?session=<id> forwards the Client's
// /v1/chat/{session}/events body — the reply chunks, each task_created
// and the final chat_done — flushed per chunk, and ends when the
// browser leaves. A request without a session is a 400; a session the
// API does not know (or a loopd that is down) is a 502 with a one-line
// page, not a hang.
type chatEventsProxy struct {
	client Client
}

func (p chatEventsProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	session := r.URL.Query().Get("session")
	if session == "" {
		http.Error(w, "missing session", http.StatusBadRequest)
		return
	}
	body, err := p.client.ChatEvents(r.Context(), session)
	if err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		io.WriteString(w, "<!doctype html><title>chat stream down</title><p>The chat event stream is not available.</p>")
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