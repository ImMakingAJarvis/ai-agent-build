package dashboard

import (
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
	if !strings.Contains(out, `<a class="cube-link" href="http://111.1.2.27:8642/"`) {
		t.Error("the http lease link was not rendered as an anchor")
	}
	if strings.Contains(out, "file:///var/lib/jarvis/job-abc") {
		t.Error("a non-http(s) link leaked into the page")
	}
	if n := strings.Count(out, `<a class="cube-link"`); n != 1 {
		t.Errorf("expected exactly one cube anchor, got %d", n)
	}

	// The thin token bar only appears where the engine answered n_ctx: slots
	// 0-2 get one, slot 3 (Ctx 0) gets neither bar nor numbers.
	if !strings.Contains(out, `tokens 12000 / 262144`) {
		t.Error("the token bar's tooltip is missing for a slot with Ctx")
	}
	if !strings.Contains(out, `style="width: calc(12000 / 262144 * 100%);"`) {
		t.Error("the token fill is not a CSS calc of tokens over n_ctx")
	}
	if i := strings.Index(out, `cube-slot pos-3`); i < 0 {
		t.Error("the fourth slot's cube position is missing")
	} else if strings.Contains(out[i:], "cube-bar") {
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
