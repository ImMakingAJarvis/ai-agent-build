// models_test.go covers the Models and memory page (card m9-6h): a stub
// Client with two models, one warm slot and three finished jobs renders
// the models table, the warm slots table, the alerts and the memory rows
// with their /ui/task/{id} links. It reuses the historyBody helper and
// the sampleHistory feed from history_test.go (same package; the Client
// interface did not grow with this card, so no compatibility methods
// were needed here).
package web

import (
	"context"
	"io"
	"strings"
	"testing"
)

// modelsClient is a Client whose Overview and History answers the test
// controls; the other reads answer empty (the page does not use them).
type modelsClient struct {
	ov     Overview
	h      History
	ovErr  error
	hErr   error
	limits []int
}

func (c *modelsClient) Overview(context.Context) (Overview, error) { return c.ov, c.ovErr }
func (c *modelsClient) Waiting(context.Context) (Waiting, error)   { return Waiting{}, nil }
func (c *modelsClient) Events(context.Context) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
func (c *modelsClient) Queue(context.Context) (Queue, error)           { return Queue{}, nil }
func (c *modelsClient) Order(context.Context, []string) error          { return nil }
func (c *modelsClient) Hold(context.Context, string, string) error     { return nil }
func (c *modelsClient) Release(context.Context, string) error          { return nil }
func (c *modelsClient) SetClass(context.Context, string, string) error { return nil }
func (c *modelsClient) Connections(context.Context) (Conns, error)     { return Conns{}, nil }
func (c *modelsClient) Task(context.Context, string) (Task, error)     { return Task{}, nil }
func (c *modelsClient) TaskMessages(context.Context, string) ([]Message, error) {
	return nil, nil
}
func (c *modelsClient) TaskApprovals(context.Context, string) ([]Approval, error) {
	return nil, nil
}
func (c *modelsClient) Decide(context.Context, string, string, string, string) error {
	return nil
}
func (c *modelsClient) History(_ context.Context, limit int) (History, error) {
	c.limits = append(c.limits, limit)
	return c.h, c.hErr
}

// sampleModels is the page's stub Overview: two models (one in each of
// two slots), one warm slot serving a job, and one warning alert with a
// start.
func sampleModels() Overview {
	return Overview{
		Models: []Model{
			// Neutral ids: the page test is about rendering, not about
			// any real model (specs/facts.md).
			{Name: "test-model-1", Slot: 0},
			{Name: "qwen2.5-3b-q4_k_m", Slot: 2},
		},
		Slots:  []Slot{{Slot: 1, Job: "elr-m9-6h-models-page"}},
		Alerts: []Alert{{Level: "warning", Text: "draining", Since: "2026-12-09T18:00:00Z"}},
	}
}

// TestModelsPage checks the card's stub: two models, one warm slot and
// three finished jobs render both tables and the memory rows with their
// links.
func TestModelsPage(t *testing.T) {
	c := &modelsClient{ov: sampleModels(), h: sampleHistory()}
	body := historyBody(t, c, "/ui/models")
	for _, want := range []string{
		// The models table: name and slot of both models.
		"test-model-1",
		"qwen2.5-3b-q4_k_m",
		// The warm slots table: the slot and its job.
		"elr-m9-6h-models-page",
		// The alerts section.
		"draining",
		`<time datetime="2026-12-09T18:00:00Z">`,
		// The memory panel: the done/failed counts of the three jobs
		// (two done, one failed) and the recent rows.
		"<b>2</b>done jobs",
		"<b>1</b>failed jobs",
		"elr-m9-5i-docs",
		"spec and docs for the two MCP roles",
		"rac-camera-2",
		`<span class="tag ok">done</span>`,
		`<span class="tag bad">failed</span>`,
		`<time datetime="2026-12-09T15:47:10Z">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("models page missing %q", want)
		}
	}
	// The section ids the mock-up and the checker name.
	for _, id := range []string{"models", "warm", "alerts", "memory"} {
		if !strings.Contains(body, `<section id="`+id+`"`) {
			t.Errorf("models page missing section %s", id)
		}
	}
	// Every memory row links to the task page: one id link and one
	// "open" link per job (sampleHistory's three jobs).
	for _, id := range []string{"elr-m9-5i-docs", "elr-m9-5h-mount", "rac-camera-2"} {
		if n := strings.Count(body, `/ui/task/`+id); n != 2 {
			t.Errorf("models page: %d links to /ui/task/%s, want 2", n, id)
		}
	}
	// The nav link the layout carries.
	if !strings.Contains(body, `<a href="/ui/models">Models</a>`) {
		t.Errorf("layout nav missing the Models link")
	}
	// The memory read asks for the count window (the API's cap).
	if len(c.limits) != 1 || c.limits[0] != modelsMemoryLimit {
		t.Errorf("History called with limits %v, want [%d]", c.limits, modelsMemoryLimit)
	}
}

// TestModelsPageEmpty checks the empty states: no models, no slots and
// no finished jobs render the notes, not tables.
func TestModelsPageEmpty(t *testing.T) {
	body := historyBody(t, &modelsClient{}, "/ui/models")
	for _, want := range []string{"no-models", "no-slots", "no-alerts", "no-memory"} {
		if !strings.Contains(body, want) {
			t.Errorf("empty models page missing %q", want)
		}
	}
	if strings.Contains(body, "<table") {
		t.Errorf("empty models page rendered a table")
	}
}
