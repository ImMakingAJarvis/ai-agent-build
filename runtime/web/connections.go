// connections.go is the Connections and Plugins pages (card m9-6e):
// GET /ui/connections renders the topology graph of GET
// /v1/connections as server-side SVG — the loopd node in the centre,
// the others on a ring, one edge line per Edges entry, every node
// labelled with its name, detail and since/last-event — and GET
// /ui/plugins the table of the plugin nodes of the same answer (id,
// since, last event, events, dropped). Both read the graph through the
// Client's Connections method, so the bearer token stays server-side.
package web

import (
	"fmt"
	"html/template"
	"math"
	"net/http"
	"time"
)

// connectionsTemplates is the layout with only the Connections page
// (card m9-6e): see the package comment in web.go for the content-block
// rule and why each page that redefines "content" keeps its own set.
var connectionsTemplates = template.Must(template.ParseFS(assets,
	"templates/layout.html", "templates/connections.html"))

// pluginsTemplates is the layout with only the Plugins page (card
// m9-6e).
var pluginsTemplates = template.Must(template.ParseFS(assets,
	"templates/layout.html", "templates/plugins.html"))

// Graph geometry (card m9-6e): the loopd node sits at the centre of an
// 800x720 viewBox and the other nodes on a ring of graphRadius around
// it, the first straight up and the rest clockwise; every node's label
// is a foreignObject under its circle.
const (
	graphWidth   = 800
	graphHeight  = 720
	graphCentreY = 340
	graphRadius  = 220
	graphNodeR   = 26
)

// graphNode is one node of the SVG with its computed centre.
type graphNode struct {
	ConnNode
	X, Y int
}

// graphEdge is one edge line of the SVG with its computed endpoints.
type graphEdge struct {
	From, To       string
	X1, Y1, X2, Y2 int
}

// connectionsData is what the Connections template receives (card
// m9-6e): the placed graph, or APIError when the read failed — the page
// then renders a banner, not a 500, like the Overview page.
type connectionsData struct {
	PageData
	Nodes    []graphNode
	Edges    []graphEdge
	APIError string
}

// pluginRow is one row of the Plugins table: the plugin node's id,
// since and last event, plus the delivered and dropped counters parsed
// back out of the node's Detail — the "<events> events, <dropped>
// dropped" text cmd/loopd's Conns hook writes from the broker's SubInfo.
type pluginRow struct {
	ID        string
	Since     string
	LastEvent string
	Events    int64
	Dropped   int64
}

// pluginsData is what the Plugins template receives: one row per plugin
// node of the Conns, in the feed's order, and APIError when the read
// failed.
type pluginsData struct {
	PageData
	Rows     []pluginRow
	APIError string
}

// connectionsPage serves GET /ui/connections (card m9-6e): the topology
// graph as server-side SVG. ?fragment=1 executes only the "content"
// template — the <main> block the page's script swaps in after every
// /ui/events event.
type connectionsPage struct {
	client Client
}

func (p connectionsPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := connectionsData{PageData: PageData{AsOf: time.Now().UTC().Format(time.RFC3339)}}
	c, err := p.client.Connections(r.Context())
	if err != nil {
		data.APIError = err.Error()
	} else {
		data.Nodes, data.Edges = layoutGraph(c)
	}
	tpl := connectionsTemplates
	if r.URL.Query().Get("fragment") == "1" {
		if frag := connectionsTemplates.Lookup("content"); frag != nil {
			tpl = frag
		}
	}
	if err := tpl.Execute(w, data); err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
	}
}

// pluginsPage serves GET /ui/plugins (card m9-6e): the table of the
// plugin nodes of GET /v1/connections, or the empty state when nobody
// is subscribed. ?fragment=1 works as on the Connections page.
type pluginsPage struct {
	client Client
}

func (p pluginsPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := pluginsData{PageData: PageData{AsOf: time.Now().UTC().Format(time.RFC3339)}}
	c, err := p.client.Connections(r.Context())
	if err != nil {
		data.APIError = err.Error()
	} else {
		for _, n := range c.Nodes {
			if n.Type != "plugin" {
				continue
			}
			row := pluginRow{ID: n.Name, Since: n.Since, LastEvent: n.LastEvent}
			// The Detail carries the counters as "<events> events,
			// <dropped> dropped" (the format cmd/loopd's Conns hook
			// writes); a Detail that does not match leaves them 0.
			fmt.Sscanf(n.Detail, "%d events, %d dropped", &row.Events, &row.Dropped)
			data.Rows = append(data.Rows, row)
		}
	}
	tpl := pluginsTemplates
	if r.URL.Query().Get("fragment") == "1" {
		if frag := pluginsTemplates.Lookup("content"); frag != nil {
			tpl = frag
		}
	}
	if err := tpl.Execute(w, data); err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
	}
}

// layoutGraph places the graph for the SVG (card m9-6e): the loopd node
// at the centre of the viewBox, every other node on the ring around it
// (the first straight up, the rest clockwise), and one line per Edges
// entry whose both endpoints are known nodes — an edge to a node the
// feed did not send draws nothing.
func layoutGraph(c Conns) ([]graphNode, []graphEdge) {
	cx := graphWidth / 2
	cy := graphCentreY
	var ring int
	for _, n := range c.Nodes {
		if n.Type != "loopd" {
			ring++
		}
	}
	nodes := make([]graphNode, 0, len(c.Nodes))
	positions := make(map[string][2]int, len(c.Nodes))
	at := 0
	for _, n := range c.Nodes {
		x, y := cx, cy
		if n.Type != "loopd" {
			ang := -math.Pi/2 + 2*math.Pi*float64(at)/float64(ring)
			x = int(math.Round(float64(cx) + graphRadius*math.Cos(ang)))
			y = int(math.Round(float64(cy) + graphRadius*math.Sin(ang)))
			at++
		}
		positions[n.ID] = [2]int{x, y}
		nodes = append(nodes, graphNode{ConnNode: n, X: x, Y: y})
	}
	edges := make([]graphEdge, 0, len(c.Edges))
	for _, e := range c.Edges {
		p1, ok1 := positions[e.From]
		p2, ok2 := positions[e.To]
		if !ok1 || !ok2 {
			continue
		}
		edges = append(edges, graphEdge{From: e.From, To: e.To,
			X1: p1[0], Y1: p1[1], X2: p2[0], Y2: p2[1]})
	}
	return nodes, edges
}