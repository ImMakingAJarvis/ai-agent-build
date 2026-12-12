package web

import (
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// waitGroupTitles is the heading of each wait-reason group in the API's
// fixed order (card ELR-128, M4.8e), as in the approved mock-up:
// "Waiting on an operation (3)" and friends. A reason the map does not
// know falls back to "Waiting on <reason>" in the handler.
var waitGroupTitles = map[string]string{
	"operation": "Waiting on an operation",
	"approval":  "Waiting on an approval",
	"model":     "Waiting on a model",
	"child":     "Waiting on a child",
	"user":      "Waiting on the user",
}

// tierClass is the tag colour of a snapshot tier (card ELR-128, M4.8e),
// as in the approved mock-up: warm reads ok, cold reads warn, archived
// reads bad, anything else uncoloured.
func tierClass(tier string) string {
	switch tier {
	case "warm":
		return "ok"
	case "cold":
		return "warn"
	case "archived":
		return "bad"
	default:
		return ""
	}
}

// withCommas renders a non-negative integer with thousands separators
// (31204 -> "31,204"), the mock-up's number style (card ELR-128, M4.8e).
func withCommas(n int) string {
	if n < 0 {
		n = 0
	}
	s := strconv.Itoa(n)
	var b strings.Builder
	first := len(s) % 3
	if first > 0 {
		b.WriteString(s[:first])
	}
	for i := first; i < len(s); i += 3 {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// isoDuration renders whole seconds as an ISO-8601 duration (PT42S,
// PT12M34S, PT1H5M, PT1D2H) for the <time datetime> attribute — the
// machine-readable half of the "waited" cell (card ELR-128, M4.8e).
func isoDuration(seconds int) string {
	if seconds < 0 {
		seconds = 0
	}
	d, rem := seconds/(24*3600), seconds%(24*3600)
	h, rem := rem/3600, rem%3600
	m, s := rem/60, rem%60
	var b strings.Builder
	if d > 0 {
		fmt.Fprintf(&b, "P%dDT", d)
	} else {
		b.WriteString("PT")
	}
	if h > 0 {
		fmt.Fprintf(&b, "%dH", h)
	}
	if m > 0 {
		fmt.Fprintf(&b, "%dM", m)
	}
	if s > 0 || (d == 0 && h == 0 && m == 0) {
		fmt.Fprintf(&b, "%dS", s)
	}
	return b.String()
}

// humanDuration renders whole seconds the way the approved mock-up shows
// them (42 s, 12 min, 1 h 5 min, 1 d 2 h) — the visible text of the
// "waited" cell, the seconds fallback when the <time datetime> is not
// interpreted (card ELR-128, M4.8e).
func humanDuration(seconds int) string {
	if seconds < 0 {
		seconds = 0
	}
	d, rem := seconds/(24*3600), seconds%(24*3600)
	h, rem := rem/3600, rem%3600
	m, s := rem/60, rem%60
	switch {
	case d > 0:
		b := fmt.Sprintf("%d d", d)
		if h > 0 {
			b += fmt.Sprintf(" %d h", h)
		}
		return b
	case h > 0:
		b := fmt.Sprintf("%d h", h)
		if m > 0 {
			b += fmt.Sprintf(" %d min", m)
		}
		return b
	case m > 0:
		return fmt.Sprintf("%d min", m)
	default:
		return fmt.Sprintf("%d s", s)
	}
}

// waitingRow is one task row prepared for the template (card ELR-128,
// M4.8e): the id and title, the waited cell (ISO duration for the
// <time datetime> attribute, human rendering for the visible text) and
// the snapshot location — file, comma-formatted tokens and bytes and
// the tier's tag colour. NoSnapshot marks a task that saved no snapshot
// (the API answers snapshot: null); its row renders the placeholder.
type waitingRow struct {
	ID          string
	Title       string
	DurationISO string
	Duration    string
	Snapshot    string
	Tokens      string
	Bytes       string
	Tier        string
	TierClass   string
	NoSnapshot  bool
}

// waitingGroupData is one of the five fixed groups (card ELR-128,
// M4.8e): the section id and heading, the count shown in the heading and
// the rows — an empty group keeps its section and renders "none".
type waitingGroupData struct {
	Reason  string
	Heading string
	Count   int
	Rows    []waitingRow
}

// waitingData is what the Waiting page template receives (card ELR-128,
// M4.8e): the five groups in the API's fixed order (empty ones
// included, shown as "none") and APIError when the read failed — the
// page then renders a banner, not a 500.
type waitingData struct {
	PageData
	Groups   []waitingGroupData
	APIError string
}

// waitingTemplates is the layout with only the Waiting page (card
// ELR-128, M4.8e): the set's "content" is waiting.html's. The Overview
// and Waiting pages both redefine the layout's "content" block, and the
// last definition parsed wins, so each page keeps its own template set
// (pageTemplates in web.go is the Overview's).
var waitingTemplates = template.Must(template.ParseFS(assets,
	"templates/layout.html", "templates/waiting.html"))

// waitingPage serves GET /ui/waiting (card ELR-128, M4.8e): every
// non-running task, grouped by what it waits on — the five wait reasons
// in the API's fixed order, each a section with its count, empty ones
// shown as "none", and per task its id, title, how long it has waited
// (a <time datetime> element plus the human seconds fallback) and its
// snapshot location (file, tokens, bytes, tier). html/template
// auto-escapes every value. The page is read only — no forms.
// ?fragment=1 executes only the "content" template: the <main> block
// the page's script swaps in after every /ui/events event.
type waitingPage struct {
	client Client
}

func (p waitingPage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := waitingData{PageData: PageData{AsOf: time.Now().UTC().Format(time.RFC3339)}}
	wt, err := p.client.Waiting(r.Context())
	if err != nil {
		data.APIError = err.Error()
	} else {
		for _, g := range wt.Groups {
			gd := waitingGroupData{Reason: g.Reason, Heading: waitGroupTitles[g.Reason], Count: len(g.Tasks)}
			if gd.Heading == "" {
				gd.Heading = "Waiting on " + g.Reason
			}
			for _, t := range g.Tasks {
				row := waitingRow{
					ID:          t.ID,
					Title:       t.Title,
					DurationISO: isoDuration(t.Seconds),
					Duration:    humanDuration(t.Seconds),
				}
				if t.Snapshot != nil {
					row.Snapshot = t.Snapshot.File
					row.Tokens = withCommas(t.Snapshot.Tokens)
					row.Bytes = withCommas(t.Snapshot.Bytes)
					row.Tier = t.Snapshot.Tier
					row.TierClass = tierClass(t.Snapshot.Tier)
				} else {
					row.NoSnapshot = true
				}
				gd.Rows = append(gd.Rows, row)
			}
			data.Groups = append(data.Groups, gd)
		}
	}
	tpl := waitingTemplates
	if r.URL.Query().Get("fragment") == "1" {
		if frag := waitingTemplates.Lookup("content"); frag != nil {
			tpl = frag
		}
	}
	if err := tpl.Execute(w, data); err != nil {
		http.Error(w, "render: "+err.Error(), http.StatusInternalServerError)
	}
}
