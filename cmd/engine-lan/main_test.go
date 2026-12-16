package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// strataStub mimics the parts of the Strata engine the gateway uses:
// /health, /v1/models and /v1/chat/completions (stream + non-stream).
func strataStub(t *testing.T, gotAuth *string, gotBody *map[string]any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			writeJSON(w, 200, map[string]any{"status": "ok", "model": "test-model", "loaded": true})
		case "/v1/models":
			if gotAuth != nil {
				*gotAuth = r.Header.Get("Authorization")
			}
			writeJSON(w, 200, map[string]any{"data": []map[string]any{{"id": "test-model"}}})
		case "/v1/chat/completions":
			if gotAuth != nil {
				*gotAuth = r.Header.Get("Authorization")
			}
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			if gotBody != nil {
				*gotBody = body
			}
			stream, _ := body["stream"].(bool)
			if stream {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\n\n")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2}}\n\n")
				fmt.Fprint(w, "data: [DONE]\n\n")
			} else {
				writeJSON(w, 200, map[string]any{
					"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": "Hello"}}},
					"usage":   map[string]int{"prompt_tokens": 3, "completion_tokens": 2},
				})
			}
		default:
			http.NotFound(w, r)
		}
	}))
}

func testGateway(t *testing.T, upstream string) *gateway {
	t.Helper()
	up, err := url.Parse(upstream)
	if err != nil {
		t.Fatal(err)
	}
	return &gateway{upstream: up, client: &http.Client{}, apiKey: "testkey", version: "test"}
}

func do(t *testing.T, gw *gateway, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd *strings.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	} else {
		rd = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	gw.routes().ServeHTTP(rec, req)
	return rec
}

func TestProxyInjectsKey(t *testing.T) {
	var auth string
	up := strataStub(t, &auth, nil)
	defer up.Close()
	gw := testGateway(t, up.URL)

	rec := do(t, gw, "GET", "/v1/models", nil)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if auth != "Bearer testkey" {
		t.Errorf("upstream auth = %q, want Bearer testkey", auth)
	}
	if !strings.Contains(rec.Body.String(), "test-model") {
		t.Errorf("body = %s", rec.Body.String())
	}
}

// TestProxyReplacesClientAuth: Ollama-compatible clients often send a
// placeholder bearer ("Authorization: Bearer ollama"). The gateway is the
// auth boundary, so it swaps the engine key in rather than passing a token
// the engine would reject with 401 before the model is ever reached.
func TestProxyReplacesClientAuth(t *testing.T) {
	var auth string
	up := strataStub(t, &auth, nil)
	defer up.Close()
	gw := testGateway(t, up.URL)

	req := httptest.NewRequest("GET", "/v1/models", strings.NewReader(""))
	req.Header.Set("Authorization", "Bearer ollama")
	rec := httptest.NewRecorder()
	gw.routes().ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if auth != "Bearer testkey" {
		t.Errorf("upstream auth = %q, want Bearer testkey", auth)
	}
}

func TestOllamaTags(t *testing.T) {
	up := strataStub(t, nil, nil)
	defer up.Close()
	gw := testGateway(t, up.URL)

	rec := do(t, gw, "GET", "/api/tags", nil)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Models []ollamaModel `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Models) != 1 || out.Models[0].Name != "test-model" {
		t.Errorf("models = %+v", out.Models)
	}
}

func TestChatNonStream(t *testing.T) {
	var body map[string]any
	up := strataStub(t, nil, &body)
	defer up.Close()
	gw := testGateway(t, up.URL)

	rec := do(t, gw, "POST", "/api/chat", map[string]any{
		"model":    "some-other-name",
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
		"stream":   false,
		"options":  map[string]any{"num_predict": 8, "temperature": 0.5},
	})
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if body["model"] != "test-model" {
		t.Errorf("upstream model = %v, want test-model (resolved)", body["model"])
	}
	if body["max_tokens"] != float64(8) {
		t.Errorf("max_tokens = %v, want 8", body["max_tokens"])
	}
	if body["temperature"] != 0.5 {
		t.Errorf("temperature = %v", body["temperature"])
	}
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	msg, _ := out["message"].(map[string]any)
	if msg == nil || msg["content"] != "Hello" {
		t.Errorf("message = %v", out["message"])
	}
	if out["done"] != true {
		t.Errorf("done = %v", out["done"])
	}
	if out["eval_count"] != float64(2) || out["prompt_eval_count"] != float64(3) {
		t.Errorf("stats = %v", out)
	}
}

func TestChatStream(t *testing.T) {
	up := strataStub(t, nil, nil)
	defer up.Close()
	gw := testGateway(t, up.URL)

	rec := do(t, gw, "POST", "/api/chat", map[string]any{
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
		"stream":   true,
	})
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	lines := strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 3 NDJSON lines, got %d: %q", len(lines), rec.Body.String())
	}
	var first map[string]any
	json.Unmarshal([]byte(lines[0]), &first)
	msg, _ := first["message"].(map[string]any)
	if msg == nil || msg["content"] != "Hel" || first["done"] != false {
		t.Errorf("first chunk = %s", lines[0])
	}
	var last map[string]any
	json.Unmarshal([]byte(lines[2]), &last)
	if last["done"] != true || last["eval_count"] != float64(2) {
		t.Errorf("last chunk = %s", lines[2])
	}
}

func TestGenerateStreamUsesResponseKey(t *testing.T) {
	up := strataStub(t, nil, nil)
	defer up.Close()
	gw := testGateway(t, up.URL)

	rec := do(t, gw, "POST", "/api/generate", map[string]any{
		"prompt": "hi",
		"stream": true,
	})
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"response":"Hel"`) {
		t.Errorf("body = %s", rec.Body.String())
	}
}

func TestHealthUpstreamDown(t *testing.T) {
	gw := testGateway(t, "http://127.0.0.1:1") // nothing listening
	rec := do(t, gw, "GET", "/health", nil)
	if rec.Code != 200 {
		t.Fatalf("gateway must stay up when the engine is down: %d", rec.Code)
	}
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	if out["upstream"] != "unreachable" {
		t.Errorf("upstream = %v", out["upstream"])
	}
}

func TestImagesRejected(t *testing.T) {
	up := strataStub(t, nil, nil)
	defer up.Close()
	gw := testGateway(t, up.URL)
	rec := do(t, gw, "POST", "/api/chat", map[string]any{
		"messages": []map[string]any{{"role": "user", "content": "hi", "images": []string{"abc"}}},
	})
	if rec.Code != 400 {
		t.Fatalf("status %d, want 400 (vision off)", rec.Code)
	}
}

// strataStubWithImages is like strataStub but reports images:true in
// /health, enabling the vision path.
func strataStubWithImages(t *testing.T, gotBody *map[string]any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			writeJSON(w, 200, map[string]any{"status": "ok", "model": "test-model", "loaded": true, "images": true})
		case "/v1/models":
			writeJSON(w, 200, map[string]any{"data": []map[string]any{{"id": "test-model"}}})
		case "/v1/chat/completions":
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			if gotBody != nil {
				*gotBody = body
			}
			writeJSON(w, 200, map[string]any{
				"choices": []map[string]any{{"message": map[string]string{"role": "assistant", "content": "I see a red square"}}},
				"usage":   map[string]int{"prompt_tokens": 10, "completion_tokens": 5},
			})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestImagesTranslatedWhenVisionEnabled(t *testing.T) {
	var body map[string]any
	up := strataStubWithImages(t, &body)
	defer up.Close()
	gw := testGateway(t, up.URL)

	rec := do(t, gw, "POST", "/api/chat", map[string]any{
		"messages": []map[string]any{{
			"role":    "user",
			"content": "what is this?",
			"images":  []string{"iVBORw0KGgoAAAANSUhEUg=="},
		}},
		"stream": false,
	})
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	// Verify the upstream received multimodal content parts
	msgs, ok := body["messages"].([]any)
	if !ok || len(msgs) != 1 {
		t.Fatalf("upstream messages = %v", body["messages"])
	}
	msg, ok := msgs[0].(map[string]any)
	if !ok {
		t.Fatalf("message is not a map: %v", msgs[0])
	}
	content, ok := msg["content"].([]any)
	if !ok {
		t.Fatalf("content should be an array for multimodal, got %T: %v", msg["content"], msg["content"])
	}
	if len(content) != 2 {
		t.Fatalf("expected 2 content parts (text + image), got %d: %v", len(content), content)
	}
	// First part should be text
	if content[0].(map[string]any)["text"] != "what is this?" {
		t.Errorf("first part = %v", content[0])
	}
	// Second part should be image_url
	imgPart, ok := content[1].(map[string]any)
	if !ok || imgPart["type"] != "image_url" {
		t.Errorf("second part should be image_url, got %v", content[1])
	}
	// Verify the output
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	msgOut, _ := out["message"].(map[string]any)
	if msgOut == nil || msgOut["content"] != "I see a red square" {
		t.Errorf("message = %v", out["message"])
	}
}