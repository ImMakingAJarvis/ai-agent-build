// connections.go is the topology feed (card m9-6d): GET
// /v1/connections answers the nodes and edges the Connections page
// renders — loopd itself, the engine, workspaces, stores and plugins.
// Deps.Conns is the hook cmd/loopd wires (card m9-6e); a server without
// the hook answers just the loopd node.
package api

import (
	"net/http"
)

// ConnNode is one node in the Connections graph. Type is one of "loopd",
// "engine", "workspace", "store" or "plugin". Since is RFC3339 (UTC)
// when the node has been up since, LastEvent is the event id the node
// last saw; both may be empty.
type ConnNode struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Name      string `json:"name"`
	Detail    string `json:"detail"`
	Since     string `json:"since"`
	LastEvent string `json:"last_event"`
}

// Edge is one link in the Connections graph, from node ID to node ID.
type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Conns is the GET /v1/connections answer: the graph's nodes and edges.
// Nodes is always an array, never null; Edges may be empty.
type Conns struct {
	Nodes []ConnNode `json:"nodes"`
	Edges []Edge     `json:"edges"`
}

// handleConnections serves GET /v1/connections: {"nodes":[...],
// "edges":[...]} — the topology snapshot. Deps.Conns builds it; a server
// without the hook answers the loopd node alone (id and type "loopd",
// name the loopd version). Every string passes the Redactor
// (writeJSON), so Name and Detail never leak a secret.
func (s *Server) handleConnections(w http.ResponseWriter, r *http.Request) {
	var c Conns
	if s.deps.Conns == nil {
		c = Conns{Nodes: []ConnNode{{
			ID:   "loopd",
			Type: "loopd",
			Name: s.deps.Version,
		}}}
	} else {
		c = s.deps.Conns()
	}
	if c.Nodes == nil {
		c.Nodes = []ConnNode{}
	}
	s.writeJSON(w, c)
}