// client.go is the loopd API client the web shell pages read through
// (card ELR-126, M4.8c): the bearer token is added server side, so the
// browser never holds it. The Overview and Waiting types mirror the JSON
// of the read endpoints (card ELR-125, M4.8b); Events returns the
// /v1/events body as a stream (M4.1d).
package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// Slot is one warm engine slot of /v1/overview: the slot id and the job
// it serves ("" when the slot is idle).
type Slot struct {
	Slot int    `json:"slot"`
	Job  string `json:"job"`
}

// NextJob is one next-ready loop job of /v1/overview.
type NextJob struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Priority int    `json:"priority"`
}

// Model is one model the engine serves: the model name and the engine
// slot it is loaded in.
type Model struct {
	Name string `json:"name"`
	Slot int    `json:"slot"`
}

// Alert is one current problem /v1/overview reports: the display weight,
// the one line and the condition's start (RFC3339, empty when it has no
// known start).
type Alert struct {
	Level string `json:"level"`
	Text  string `json:"text"`
	Since string `json:"since"`
}

// Overview mirrors the JSON of GET /v1/overview (card ELR-125, M4.8b).
type Overview struct {
	Slots   []Slot      `json:"slots"`
	Waiting map[string]int `json:"waiting"`
	Next    []NextJob   `json:"next"`
	Models  []Model     `json:"models"`
	Alerts  []Alert     `json:"alerts"`
}

// Snapshot is the context snapshot a waiting job saved: the snapshot
// file, its size and which compression tier it is.
type Snapshot struct {
	File   string `json:"file"`
	Tokens int    `json:"tokens"`
	Bytes  int    `json:"bytes"`
	Tier   string `json:"tier"`
}

// WaitTask is one task row of /v1/waiting: the job, when it began waiting
// and for how many whole seconds, and its snapshot — nil when the job
// saved none.
type WaitTask struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	WaitingSince string    `json:"waiting_since"`
	Seconds      int       `json:"seconds"`
	Snapshot     *Snapshot `json:"snapshot"`
}

// WaitGroup is one group of /v1/waiting: a wait reason and its tasks
// (empty when none wait for it).
type WaitGroup struct {
	Reason string     `json:"reason"`
	Tasks  []WaitTask `json:"tasks"`
}

// Waiting mirrors the JSON of GET /v1/waiting (card ELR-125, M4.8b): one
// group per wait reason, in the fixed order, empty groups included.
type Waiting struct {
	Groups []WaitGroup `json:"groups"`
}

// httpClient is the Client backed by loopd's HTTP API.
type httpClient struct {
	base   string
	token  string
	http   *http.Client
}

// NewHTTPClient builds a Client for loopd's API at baseURL with the
// bearer token (card ELR-126, M4.8c). A nil hc uses http.DefaultClient.
func NewHTTPClient(baseURL, token string, hc *http.Client) Client {
	if hc == nil {
		hc = http.DefaultClient
	}
	return &httpClient{base: baseURL, token: token, http: hc}
}

func (c *httpClient) Overview(ctx context.Context) (Overview, error) {
	var ov Overview
	err := c.get(ctx, "/v1/overview", &ov)
	return ov, err
}

func (c *httpClient) Waiting(ctx context.Context) (Waiting, error) {
	var wt Waiting
	err := c.get(ctx, "/v1/waiting", &wt)
	return wt, err
}

// Events opens the /v1/events stream (card ELR-126, M4.8c) and returns
// its body — the proxy streams it to the browser unchanged. The caller
// closes the body; cancelling the context ends the upstream request.
func (c *httpClient) Events(ctx context.Context) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1/events", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
		return nil, fmt.Errorf("events: %s: %s", resp.Status, body)
	}
	return resp.Body, nil
}

// get does one GET of the loopd API with the bearer token and decodes
// the JSON body into out.
func (c *httpClient) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("GET %s: %s: %s", path, resp.Status, body)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
