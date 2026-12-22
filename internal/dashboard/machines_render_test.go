package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// machinesFixture is one desktop node (the box: a tower with four slots, one
// chat lease on the reserved slot) and one laptop node (a remote with an
// unknown-slot state and a VRAM bar carrying an unaccounted gap).
func machinesFixture() Machines {
	return Machines{
		Nodes: []Node{
			{
				ID: "homeai", Name: "homeai", Kind: "desktop", State: "up",
				Arch: "x86_64", GPU: "RTX 4090", PowerW: 87.5,
				Slots: []Slot{
					{ID: 0, Holder: "job-abc", Kind: "job", Link: "file:///var/lib/jarvis/job-abc", Tokens: 4096, Ctx: 262144},
					{ID: 1, Reserved: true, Holder: "hermes-chat", Kind: "chat", Link: "http://111.1.2.27:8642/", Tokens: 12000, Ctx: 262144},
					{ID: 2, Warm: "warm", Tokens: 0, Ctx: 262144},
					{ID: 3, Tokens: 0, Ctx: 0},
				},
			},
			{
				ID: "remote:mac", Name: "mac-studio", Kind: "laptop", State: "away", Away: true,
				Arch: "arm64", GPU: "M4 Max", LastReport: time.Now().Add(-40 * time.Minute),
				LastSeen: time.Now().Add(-40 * time.Minute).UTC().Format(time.RFC3339),
				Bars: []Bar{{
					Domain: "vram", TotalMB: 36864, LimitMB: 27648,
					Segments: []Seg{
						{Name: "brain", MB: 23142},
						{Name: "unaccounted", MB: 2048, Hatched: true},
					},
				}},
			},
		},
	}
}

// TestMachinesTemplateRender renders the machines page for a fixture and
// asserts the pieces the MVW card fixes: the tower chassis, the screen +
// trapezoid chassis, the CSS-class cube colours (never inline styles), the
// link gating, and the hatched unaccounted segment.
func TestMachinesTemplateRender(t *testing.T) {
	tmpl, err := parseTemplates(t)
	if err != nil {
		t.Fatalf("parse templates: %v", err)
	}
	var buf strings.Builder
	if err := tmpl.ExecuteTemplate(&buf, "machines.html", machinesFixture()); err != nil {
		t.Fatalf("execute machines.html: %v", err)
	}
	out := buf.String()

	for _, want := range []string{
		`<div id="machines">`,
		// desktop tower: a case rect and four cube positions
		`chassis--desktop`,
		`viewBox="0 0 120 160"`,
		// laptop: the screen plus the base trapezoid
		`chassis--laptop`,
		`<polygon class="case" points="2,104 158,104 140,88 20,88">`,
		// cube colour by class, not by inline style
		`cube--chat`,
		`cube--job`,
		`cube--warm`,
		`cube--idle`,
		// the reserved slot carries its chat tag, the away card is greyed
		`<span class="cube-tag">chat</span>`,
		`card--away`,
		// the hatched unaccounted segment, and the unified/limit tick
		`seg--hatched`,
		`class="tick"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("rendered page is missing %q", want)
		}
	}

	// The link is emitted as an anchor only for an http(s) scheme: the chat
	// slot's http link is an anchor, the job slot's file:// link is not.
	// Counted in the server-rendered part only — the poll script at the foot
	// of the page carries the same anchor markup as a JS string literal, not
	// as a rendered element.
	if !strings.Contains(out, `<a class="cube-link" href="http://111.1.2.27:8642/"`) {
		t.Error("the http lease link was not rendered as an anchor")
	}
	if strings.Contains(out, "file:///var/lib/jarvis/job-abc") {
		t.Error("a non-http(s) link leaked into the page")
	}
	rendered := out
	if i := strings.Index(out, "<script>"); i >= 0 {
		rendered = out[:i]
	}
	if n := strings.Count(rendered, `<a class="cube-link"`); n != 1 {
		t.Errorf("expected exactly one cube anchor in the rendered page, got %d", n)
	}

	// The thin token bar only appears where the engine answered n_ctx: slots
	// 0-2 get one, slot 3 (Ctx 0) gets neither bar nor numbers.
	if !strings.Contains(out, `tokens 12000 / 262144`) {
		t.Error("the token bar's tooltip is missing for a slot with Ctx")
	}
	if !strings.Contains(out, `style="width: calc(12000 / 262144 * 100%);"`) {
		t.Error("the token fill is not a CSS calc of tokens over n_ctx")
	}
	// (Searched in `rendered`, not the whole page: the poll script below
	// carries "cube-bar" as a JS string literal, not as a rendered element.)
	if i := strings.Index(rendered, `cube-slot pos-3`); i < 0 {
		t.Error("the fourth slot's cube position is missing")
	} else if strings.Contains(rendered[i:], "cube-bar") {
		t.Error("a slot with Ctx 0 still rendered a token bar")
	}
	// No cube colour is ever set inline.
	if strings.Contains(out, `style="background`) {
		t.Error("a cube/segment colour is set with an inline style")
	}
	// The wide segment is labelled, the narrow one keeps its label in a title.
	if !strings.Contains(out, `title="unaccounted — 2.0 GB"`) {
		t.Error("the narrow hatched segment lost its title tooltip")
	}
	if !strings.Contains(out, `<span class="seg-label">brain 22.6 GB</span>`) {
		t.Error("the wide segment is not labelled with its name and GB")
	}
}

// renderMachines renders the machines page for a fixture and returns the
// output, failing the test on a parse or execute error.
func renderMachines(t *testing.T, m Machines) string {
	t.Helper()
	tmpl, err := parseTemplates(t)
	if err != nil {
		t.Fatalf("parse templates: %v", err)
	}
	var buf strings.Builder
	if err := tmpl.ExecuteTemplate(&buf, "machines.html", m); err != nil {
		t.Fatalf("execute machines.html: %v", err)
	}
	return buf.String()
}

// TestMachinesTemplateTables renders a page whose leases carry one safe
// (https) link and one unsafe (javascript:) link, plus two waiting rows, and
// checks the leases table's column order, the link gating (the unsafe link is
// drawn as text, never as an href), and the waiting list's reason + behind.
func TestMachinesTemplateTables(t *testing.T) {
	m := machinesFixture()
	m.Leases = []Lease{
		// Sorted by node (where) then slot: cpu/igpu before gpu, slot 0 first.
		{Holder: "voice", Kind: "voice", Where: "igpu", Slot: "0", Mem: "2.7 GB", Since: "2026-12-20T10:00:00Z", Link: "https://111.1.2.27:8100/"},
		{Holder: "evil", Kind: "job", Where: "gpu", Slot: "1", Mem: "22.6 GB", Link: "javascript:alert(1)"},
	}
	m.Waiting = []Wait{
		{ID: "chat-1", Reason: "brain slot (any node)", Behind: "pf-4, Hermes", Position: 1},
		{ID: "img-1", Reason: "gpu 12 GB", Position: 2},
	}
	out := renderMachines(t, m)
	// Structural assertions run against the server-rendered part only: the
	// poll script at the foot of the page carries the same markup as JS
	// string literals, which must not count as rendered elements.
	rendered := out
	if s := strings.Index(out, "<script>"); s >= 0 {
		rendered = out[:s]
	}

	// The leases table exists with the plan's column order.
	i := strings.Index(rendered, `<table class="leases">`)
	if i < 0 {
		t.Fatal("the leases table is missing")
	}
	// Isolate the header row and check the <th> order verbatim.
	rest := rendered[i:]
	thead := rest[:strings.Index(rest, "</thead>")]
	wantCols := []string{"holder", "kind", "where", "slot", "mem", "since", "link"}
	prev := -1
	for _, c := range wantCols {
		k := strings.Index(thead, "<th>"+c+"</th>")
		if k < 0 {
			t.Errorf("leases table is missing the %q column", c)
			continue
		}
		if k < prev {
			t.Errorf("leases column %q is out of order", c)
		}
		prev = k
	}

	// The https link is an anchor; the javascript: link is plain text and
	// never becomes an href.
	if !strings.Contains(rendered, `<a href="https://111.1.2.27:8100/">https://111.1.2.27:8100/</a>`) {
		t.Error("the https lease link was not rendered as an anchor")
	}
	if strings.Contains(rendered, `href="javascript:`) {
		t.Error("a javascript: lease link became an href")
	}
	if !strings.Contains(rendered, ">javascript:alert(1)<") {
		t.Error("the unsafe lease link was not rendered as plain text")
	}

	// The waiting list prints each reason, and "behind <holders>" only when
	// the wait names them.
	if !strings.Contains(rendered, `<span class="wait-reason">brain slot (any node)</span>`) {
		t.Error("the waiting list is missing the first reason")
	}
	if !strings.Contains(rendered, `behind pf-4, Hermes`) {
		t.Error("the slot wait does not name the holders it is behind")
	}
	if !strings.Contains(rendered, `<span class="wait-reason">gpu 12 GB</span>`) {
		t.Error("the waiting list is missing the second reason")
	}
	// The second wait has no Behind, so it must not print an empty "behind".
	if n := strings.Count(rendered, `<span class="wait-behind">`); n != 1 {
		t.Errorf("expected exactly one 'behind' span, got %d", n)
	}
}

// TestMachinesTemplatePolling asserts the page carries the 3 s fetch-redraw:
// a setInterval of 3000 ms and a fetch of /api/machines.
func TestMachinesTemplatePolling(t *testing.T) {
	out := renderMachines(t, machinesFixture())
	if !strings.Contains(out, "setInterval(poll, 3000)") {
		t.Error("the page does not poll on a 3000 ms interval")
	}
	if !strings.Contains(out, "fetch('/api/machines')") {
		t.Error("the page does not fetch /api/machines")
	}
}

// TestMachinesPage drives the GET /machines handler end to end with a stub
// prober: one desktop node (the box, state ok), one chat lease on it
// (holder hermes) and one queued waiter. The first paint must be complete
// without any JS round, and everything the probes returned goes through
// html/template — including a holder that carries markup, which must come
// out escaped and never raw.
func TestMachinesPage(t *testing.T) {
	dir := t.TempDir()
	since := time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339)
	state := `{
	  "devices":[{"name":"gpu","present":true,"vram_total_mb":24576}],
	  "leases":[
	    {"id":"l1","holder":"hermes","device":"gpu","vram_mb":2048,"slot":1,"kind":"chat","link":"https://example.invalid/x","since":"` + since + `"}],
	  "queued":[
	    {"id":"q1","holder":"photo-batch","device":"gpu","vram_mb":12000,"queued_at":"` + since + `"}],
	  "stream_active":false}`
	slots := `[
	 {"id":0,"is_processing":false,"id_task":0,"n_ctx":262144,"n_prompt_tokens":0},
	 {"id":1,"is_processing":false,"id_task":0,"n_ctx":262144,"n_prompt_tokens":0}]`
	hub := hubServer(t, state, slots, `{"slots":[]}`, "")
	runtimeYAML := writeTempFile(t, dir, "runtime.yaml", "slots: [0, 1]\nchat_slot: 1\n")
	// swap-window.json absent = the window is closed; nodes.yaml absent = no
	// remote devices to probe; WarmURL unset = no warm state, never an error.
	p := Prober{
		ResourcedURL: hub.URL,
		BrainURL:     hub.URL,
		NVIDIAURL:    hub.URL,
		WindowPath:   filepath.Join(dir, "swap-window.json"),
		RuntimePath:  runtimeYAML,
		NodesPath:    filepath.Join(dir, "nodes.yaml"),
	}
	tmpl, err := parseTemplates(t)
	if err != nil {
		t.Fatalf("parse templates: %v", err)
	}
	s := &Server{tmpl: tmpl, prober: p}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /machines", s.handleMachinesPage)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/machines", nil))
	if rec.Code != 200 {
		t.Fatalf("status %d, body %.400s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	body := rec.Body.String()
	// The first paint carries the whole view: the container, the node and the
	// lease (holder, kind and its https link as an anchor) — no JS needed.
	for _, want := range []string{
		`<div id="machines">`,
		"homeai",
		"hermes",
		"chat",
		`<a href="https://example.invalid/x">https://example.invalid/x</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the first paint is missing %q", want)
		}
	}

	// The holder is drawn through html/template, never raw: point the same
	// stub at a lease whose holder carries markup and assert the escaped
	// form lands in the page while the markup itself does not.
	evil := strings.Replace(state, `"holder":"hermes"`, `"holder":"hermes<script>alert(1)</script>"`, 1)
	evilHub := hubServer(t, evil, slots, `{"slots":[]}`, "")
	s.prober.ResourcedURL = evilHub.URL
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/machines", nil))
	if rec.Code != 200 {
		t.Fatalf("escaping pass: status %d", rec.Code)
	}
	body = rec.Body.String()
	if !strings.Contains(body, "hermes&lt;script&gt;") {
		t.Error("the holder did not come out html/template-escaped")
	}
	if strings.Contains(body, "hermes<script>") {
		t.Error("raw markup from the lease holder reached the page")
	}
}

// TestMachinesRoutes drives both MVW routes through the real router
// (s.routes(), no auth — Serve applies requireLogin around it): the stub
// prober answers with one desktop node and one lease; GET /api/machines must
// hand back the Machines struct as JSON with the errors array always present,
// and GET /machines must serve the rendered page.
func TestMachinesRoutes(t *testing.T) {
	dir := t.TempDir()
	since := time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339)
	state := `{
	  "devices":[{"name":"gpu","present":true,"vram_total_mb":24576}],
	  "leases":[
	    {"id":"l1","holder":"hermes","device":"gpu","vram_mb":2048,"slot":1,"kind":"chat","link":"https://example.invalid/x","since":"` + since + `"}],
	  "stream_active":false}`
	slots := `[
	 {"id":0,"is_processing":false,"id_task":0,"n_ctx":262144,"n_prompt_tokens":0},
	 {"id":1,"is_processing":false,"id_task":0,"n_ctx":262144,"n_prompt_tokens":0}]`
	hub := hubServer(t, state, slots, `{"slots":[]}`, "")
	runtimeYAML := writeTempFile(t, dir, "runtime.yaml", "slots: [0, 1]\nchat_slot: 1\n")
	// swap-window.json and nodes.yaml absent: window closed, no remotes.
	// WarmURL unset: no warm state, never an error.
	tmpl, err := parseTemplates(t)
	if err != nil {
		t.Fatalf("parse templates: %v", err)
	}
	s := &Server{
		tmpl: tmpl,
		prober: Prober{
			ResourcedURL: hub.URL,
			BrainURL:     hub.URL,
			NVIDIAURL:    hub.URL,
			WindowPath:   filepath.Join(dir, "swap-window.json"),
			RuntimePath:  runtimeYAML,
			NodesPath:    filepath.Join(dir, "nodes.yaml"),
		},
	}

	// GET /api/machines: 200, JSON, one node and one lease — and the errors
	// key present even though every probe answered.
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/api/machines", nil))
	if rec.Code != 200 {
		t.Fatalf("GET /api/machines: status %d, body %.300s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("body is not JSON: %v (%.200s)", err, rec.Body.String())
	}
	if _, ok := raw["errors"]; !ok {
		t.Error(`the JSON body has no "errors" key — it must always be present (empty array when no probe failed)`)
	}
	var m Machines
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("body does not unmarshal into Machines: %v", err)
	}
	if len(m.Nodes) != 1 || m.Nodes[0].ID != "homeai" {
		t.Errorf("Nodes = %+v, want exactly one homeai node", m.Nodes)
	}
	if len(m.Leases) != 1 {
		t.Fatalf("Leases = %+v, want exactly one lease", m.Leases)
	}
	if m.Leases[0].Holder != "hermes" || m.Leases[0].Kind != "chat" || m.Leases[0].Slot != "1" {
		t.Errorf("Leases[0] = %+v, want the hermes chat lease on slot 1", m.Leases[0])
	}
	if len(m.Errors) != 0 {
		t.Errorf("Errors = %v, want empty (every probe answered)", m.Errors)
	}

	// GET /machines: 200, text/html, the rendered view's mount point.
	rec = httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/machines", nil))
	if rec.Code != 200 {
		t.Fatalf("GET /machines: status %d, body %.300s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	if !strings.Contains(rec.Body.String(), `id="machines"`) {
		t.Error(`the page is missing the id="machines" mount point`)
	}
}
