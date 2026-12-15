// Board outbox surface (improve-board-outbox-retry-audit): the local queue
// of Plane writes that plane-bridge's syncer delivers (jarvis-board
// comment/state/done, boardnote). The dashboard only reads the directory —
// retrying stays with `jarvis-board outbox requeue` — but a dead letter
// that has sat for days (an aged write buried after a single transient
// failure) is visible here instead of silent on a host path.
package dashboard

import (
	"net/http"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/boardoutbox"
)

// boardOutboxResp is GET /api/board-outbox: the outbox directory, its
// depth, and the pending and dead-lettered writes (oldest first). The
// lists are [] when empty, never null — the Dead Letters section iterates
// them in JS.
type boardOutboxResp struct {
	Dir     string              `json:"dir"`
	Depth   boardoutbox.Depth   `json:"depth"`
	Pending []boardoutbox.Write `json:"pending"`
	Dead    []boardoutbox.Write `json:"dead"`
}

func (s *Server) handleBoardOutbox(w http.ResponseWriter, r *http.Request) {
	dir := boardoutbox.Dir()
	resp := boardOutboxResp{Dir: dir, Pending: []boardoutbox.Write{}, Dead: []boardoutbox.Write{}}
	ob, err := boardoutbox.Open(dir)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	pending, err := ob.Pending()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	dead, err := ob.Dead()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// nil → [] : the section iterates these in JS (the kanban null bug).
	if pending == nil {
		pending = []boardoutbox.Write{}
	}
	if dead == nil {
		dead = []boardoutbox.Write{}
	}
	resp.Pending, resp.Dead = pending, dead
	if resp.Depth, err = ob.Depth(time.Now()); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	respondJSON(w, resp)
}