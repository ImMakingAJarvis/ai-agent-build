// Package vllm is the vLLM backend for the engine.Engine interface
// (ELR-1, L3.2, card l3-2-vllm-client). This file covers the non-chat
// half: health, model info, virtual slot state, and the (unsupported)
// slot save/restore over vLLM's OpenAI-compatible HTTP API. The chat
// stream will add the Chat method in a later card, as with llamacpp.
//
// vLLM has no slot save/restore API, so Caps().SlotSave is false and
// SaveSlot/RestoreSlot return ErrNoSlotSave; the loop degrades to
// re-prefill (the existing behaviour when SlotSave is false). vLLM
// also exposes no sleep/wake or expert-offload API, so every cap is
// false.
package vllm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/runtime/engine"
)

// ErrNoSlotSave reports that the backend cannot save or restore a
// slot's KV cache. vLLM always returns it from SaveSlot and
// RestoreSlot.
var ErrNoSlotSave = errors.New("vllm: slot save is not supported")

// Client talks to one vLLM server. BaseURL has no trailing slash.
// Model is the model ID vLLM serves; the OpenAI API wants it in chat
// requests, and Info sets it from the first /v1/models entry.
type Client struct {
	BaseURL string
	HTTP    *http.Client
	Model   string
}

// New creates a Client for baseURL with a 10s client timeout,
// modelled on llamacpp.New. Callers that need different limits may
// override the HTTP or Model fields.
func New(baseURL string) *Client {
	return &Client{
		BaseURL: baseURL,
		HTTP:    &http.Client{Timeout: 10 * time.Second},
	}
}

// modelsResponse is the OpenAI /v1/models shape: a data list of
// objects with an id. vLLM fills in more fields, but this is all the
// client needs.
type modelsResponse struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
}

// Health reports whether the server is ready to serve: nil only when
// GET /health answers 200 (vLLM serves /health).
func (c *Client) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/health", nil)
	if err != nil {
		return fmt.Errorf("build /health request: %w", err)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("get /health: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode > 299 {
		return httpError(resp)
	}
	return nil
}

// Info reports the served model via GET /v1/models. vLLM reports no
// context size, KV type, model file or size, so those fields stay
// zero (the Fingerprint still changes with the ID). Sets c.Model to
// the first data id. An empty data list is an error.
func (c *Client) Info(ctx context.Context) (engine.ModelInfo, error) {
	var res modelsResponse
	if err := c.get(ctx, "/v1/models", &res); err != nil {
		return engine.ModelInfo{}, err
	}
	if len(res.Data) == 0 {
		return engine.ModelInfo{}, errors.New("vllm: /v1/models returned no models")
	}
	id := res.Data[0].ID
	c.Model = id
	return engine.ModelInfo{
		ID:    id,
		Build: "vllm",
	}, nil
}

// Slots reports one virtual slot. vLLM has no slots; returning a
// single idle slot lets the slot manager see one loadable slot.
func (c *Client) Slots(ctx context.Context) ([]engine.SlotState, error) {
	return []engine.SlotState{{ID: 0, Busy: false, Tokens: 0}}, nil
}

// Caps reports the optional behaviours this backend supports: none.
// vLLM exposes no slot-save, sleep/wake or expert-offload API, and
// the loop re-prefills when SlotSave is false (the existing
// degradation).
func (c *Client) Caps() engine.Caps {
	return engine.Caps{}
}

// SaveSlot always fails with ErrNoSlotSave: vLLM has no slot save API.
func (c *Client) SaveSlot(ctx context.Context, slot int, name string) (engine.SnapshotMeta, error) {
	return engine.SnapshotMeta{}, ErrNoSlotSave
}

// RestoreSlot always fails with ErrNoSlotSave: vLLM has no slot
// restore API.
func (c *Client) RestoreSlot(ctx context.Context, slot int, name string) error {
	return ErrNoSlotSave
}

// EraseSlot is a no-op: vLLM owns its KV cache, there is nothing to
// erase.
func (c *Client) EraseSlot(ctx context.Context, slot int) error {
	return nil
}

// get issues a GET to path and decodes the JSON reply into out (when
// out is non-nil), like the llama.cpp client's helper.
func (c *Client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return fmt.Errorf("build %s request: %w", path, err)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("get %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode > 299 {
		return httpError(resp)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return fmt.Errorf("decode %s: %w", path, err)
		}
	}
	return nil
}

// httpError describes a non-2xx reply: the status and the first 200
// bytes of the body.
func httpError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
	return fmt.Errorf("%s %s: HTTP %d: %s", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, body)
}