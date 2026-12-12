package models

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// visionMaxTokens caps a picture answer. The camera prompts ask for one or
// two sentences; the cap is a backstop.
const visionMaxTokens = 300

// visionContentPart is one element of a multimodal message's content array
// (OpenAI-style): either text or an image_url (a data: URL).
type visionContentPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL *visionImageURL `json:"image_url,omitempty"`
}

type visionImageURL struct {
	URL string `json:"url"`
}

type visionMessage struct {
	Role    string              `json:"role"`
	Content []visionContentPart `json:"content"`
}

type visionRequest struct {
	Model              string          `json:"model"`
	Messages           []visionMessage `json:"messages"`
	Stream             bool            `json:"stream"`
	MaxTokens          int             `json:"max_tokens"`
	IDSlot             int             `json:"id_slot,omitempty"`
	ChatTemplateKwargs map[string]any  `json:"chat_template_kwargs,omitempty"`
}

// BuildVisionRequest builds the /v1/chat/completions body for one picture
// question: an optional system line, then a user turn with the question and
// the JPEG as a base64 data URL. Thinking is off so the answer stays short.
// idSlot > 0 pins the request to that llama.cpp slot (chat traffic stays on
// its own slot); 0 leaves it unpinned.
func BuildVisionRequest(model, system, question string, jpeg []byte, idSlot int) ([]byte, error) {
	if len(jpeg) == 0 {
		return nil, errors.New("vision request: empty image")
	}
	req := visionRequest{
		Model:     model,
		MaxTokens: visionMaxTokens,
		IDSlot:    idSlot,
		// Camera answers are one short sentence: thinking off.
		ChatTemplateKwargs: map[string]any{"enable_thinking": false},
	}
	if system != "" {
		req.Messages = append(req.Messages, visionMessage{
			Role:    "system",
			Content: []visionContentPart{{Type: "text", Text: system}},
		})
	}
	req.Messages = append(req.Messages, visionMessage{
		Role: "user",
		Content: []visionContentPart{
			{Type: "text", Text: question},
			{Type: "image_url", ImageURL: &visionImageURL{URL: "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpeg)}},
		},
	})
	return json.Marshal(req)
}

// ChatImage asks the engine one question about one JPEG and returns the
// answer text. It goes straight to the engine at the client's base URL (the
// Strata brain, vision on) — never through the runtime or the iGPU helper,
// neither of which reads pictures.
func (c *Client) ChatImage(model, system, question string, jpeg []byte, idSlot int) (string, error) {
	body, err := BuildVisionRequest(model, system, question, jpeg, idSlot)
	if err != nil {
		return "", err
	}
	httpReq, err := http.NewRequest(http.MethodPost, c.baseURL+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build vision request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	c.authorize(httpReq)
	resp, err := c.http.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("POST /v1/chat/completions: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", fmt.Errorf("/v1/chat/completions returned %d: %s", resp.StatusCode, b)
	}
	var cr ChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&cr); err != nil {
		return "", fmt.Errorf("decode vision response: %w", err)
	}
	if len(cr.Choices) == 0 {
		return "", errors.New("vision response had no choices")
	}
	return cr.Choices[0].Message.Content, nil
}
