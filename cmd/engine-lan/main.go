// engine-lan is the LAN gateway in front of the brain (compose service
// engine-lan, host port 11440). The Strata engine only speaks
// OpenAI-shaped /v1/* behind a Bearer key and is published on the host
// loopback only (127.0.0.1:11434), so nothing off-box can reach the
// current local model. This gateway opens that surface on the LAN
// (111.1.2.27:11440) for direct clients (e.g. Hermes on the Mac):
//
//   - /v1/*      proxied to the engine verbatim; the Bearer key is
//                injected server-side, replacing any client-supplied
//                Authorization header (the gateway is the auth
//                boundary — see proxy()).
//   - /api/*     an Ollama-shaped surface translated onto the engine's
//                OpenAI API: version, tags, ps, show, chat, generate.
//                Streaming works in both dialects (SSE upstream,
//                NDJSON to the client).
//   - /health    gateway liveness + the engine's /health payload.
//
// The gateway never restarts or stops the engine; it tolerates the
// brain being down (photo swap windows) and reports that honestly.
//
// Configuration (env):
//
//	LISTEN_ADDR     listen address. Default ":11440".
//	ENGINE_URL      upstream engine base URL. Default
//	                "http://jarvis-engine:8080".
//	API_KEY_FILE    file holding the engine's Bearer key. Default
//	                "/opt/strata-key/strata-api-key".
//	GATEWAY_VERSION version string reported by /api/version. Default
//	                "strata-0.2.29".
//	MODEL_FAMILY / MODEL_QUANT / MODEL_PARAM_SIZE
//	                cosmetic details for /api/tags and /api/show.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

type gateway struct {
	upstream *url.URL
	client   *http.Client
	apiKey   string
	version  string

	family string
	quant  string
	params string

	mu        sync.Mutex
	modelID   string
	modelSeen time.Time

	healthImages   bool
	healthSeen     time.Time
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	listen := envOr("LISTEN_ADDR", ":11440")
	upRaw := envOr("ENGINE_URL", "http://jarvis-engine:8080")
	keyFile := envOr("API_KEY_FILE", "/opt/strata-key/strata-api-key")

	up, err := url.Parse(upRaw)
	if err != nil {
		log.Fatalf("engine-lan: bad ENGINE_URL %q: %v", upRaw, err)
	}

	var apiKey string
	if b, err := os.ReadFile(keyFile); err == nil {
		apiKey = strings.TrimSpace(string(b))
	} else {
		// Not fatal: /health and the ollama error paths still work, and
		// the engine rejects keyless /v1/* with a clear 401 either way.
		log.Printf("engine-lan: cannot read API_KEY_FILE %s: %v (continuing without an injected key)", keyFile, err)
	}

	gw := &gateway{
		upstream: up,
		client:   &http.Client{}, // no overall timeout: generations are long
		apiKey:   apiKey,
		version:  envOr("GATEWAY_VERSION", "strata-0.2.29"),
		family:   os.Getenv("MODEL_FAMILY"),
		quant:    os.Getenv("MODEL_QUANT"),
		params:   os.Getenv("MODEL_PARAM_SIZE"),
	}

	srv := &http.Server{
		Addr:              listen,
		Handler:           gw.routes(),
		ReadHeaderTimeout: 30 * time.Second,
	}

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}()

	log.Printf("engine-lan: listening on %s, upstream %s, injected key: %v",
		listen, up, apiKey != "")
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("engine-lan: %v", err)
	}
}

func (g *gateway) routes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", g.log(h(gwIndex)))
	mux.Handle("/health", g.log(h(g.gwHealth)))
	mux.Handle("/api/version", g.log(h(g.gwOllamaVersion)))
	mux.Handle("/api/tags", g.log(h(g.gwOllamaTags)))
	mux.Handle("/api/ps", g.log(h(g.gwOllamaPS)))
	mux.Handle("/api/show", g.log(h(g.gwOllamaShow)))
	mux.Handle("/api/chat", g.log(h(g.gwOllamaChat)))
	mux.Handle("/api/generate", g.log(h(g.gwOllamaGenerate)))
	mux.Handle("/api/embed", g.log(h(gwNotSupported("embeddings are not served by the Strata engine"))))
	mux.Handle("/api/embeddings", g.log(h(gwNotSupported("embeddings are not served by the Strata engine"))))
	mux.Handle("/api/pull", g.log(h(gwNoModelMgmt)))
	mux.Handle("/api/push", g.log(h(gwNoModelMgmt)))
	mux.Handle("/api/copy", g.log(h(gwNoModelMgmt)))
	mux.Handle("/api/delete", g.log(h(gwNoModelMgmt)))
	// Any other /api/* is an ollama-ism this gateway does not translate.
	mux.Handle("/api/", g.log(h(gwOllama404)))
	// OpenAI-shaped passthrough; the path is preserved.
	mux.Handle("/v1/", g.log(g.proxy()))
	return mux
}

type logFn func(http.ResponseWriter, *http.Request)

// log wraps a handler with request logging (method, path, status, duration).
func (g *gateway) log(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRec{ResponseWriter: w, status: 200}
		next.ServeHTTP(rec, r)
		log.Printf("engine-lan: %s %s -> %d (%s)", r.Method, r.URL.Path,
			rec.status, time.Since(start).Round(time.Millisecond))
	})
}

// h adapts a bare handler func to http.Handler for log().
func h(fn logFn) http.Handler { return http.HandlerFunc(fn) }

type statusRec struct {
	http.ResponseWriter
	status int
}

func (r *statusRec) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// ---------------------------------------------------------------- generic --

func gwIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, 200, map[string]any{
		"service": "engine-lan",
		"openai":  "same host with the /v1 prefix (chat/completions, models)",
		"ollama":  "same host under /api (chat, generate, tags, ps, show, version)",
		"health":  "/health",
	})
}

func (g *gateway) gwHealth(w http.ResponseWriter, r *http.Request) {
	body, err := g.upstreamGet(r.Context(), "/health", 5*time.Second, "")
	upstream := any("unreachable")
	if err == nil {
		var h any
		if json.Unmarshal(body, &h) == nil {
			upstream = h
		}
	}
	writeJSON(w, 200, map[string]any{
		"status":    "ok",
		"service":   "engine-lan",
		"upstream":  upstream,
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	})
}

// proxy passes /v1/* through to the engine, always replacing the
// Authorization header with the engine's key.
//
// The gateway is the auth boundary — it is deliberately open on the LAN
// and has exactly one upstream — so a client-supplied token can only
// ever be wrong (the engine answers 401) or identical to the key we hold.
// Overwriting unconditionally is what makes ordinary clients work: plenty
// of them send a placeholder bearer (Ollama-compatible clients commonly
// send "Authorization: Bearer ollama") and would otherwise be rejected
// before reaching the model.
func (g *gateway) proxy() http.Handler {
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(g.upstream)
			pr.Out.Host = g.upstream.Host
			if g.apiKey != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+g.apiKey)
			}
		},
		FlushInterval: -1, // stream SSE straight through
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			writeOllamaError(w, http.StatusBadGateway, fmt.Sprintf("engine unreachable: %v", err))
		},
	}
	return rp
}

// ------------------------------------------------------------- ollama ------

func (g *gateway) gwOllamaVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]string{"version": g.version})
}

func (g *gateway) modelDetails() map[string]any {
	d := map[string]any{"format": "gguf"}
	if g.family != "" {
		d["family"] = g.family
		d["families"] = []string{g.family}
	}
	if g.quant != "" {
		d["quantization_level"] = g.quant
	}
	if g.params != "" {
		d["parameter_size"] = g.params
	}
	return d
}

type ollamaModel struct {
	Name       string         `json:"name"`
	Model      string         `json:"model"`
	Size       int64          `json:"size"`
	Digest     string         `json:"digest"`
	ModifiedAt string         `json:"modified_at"`
	Details    map[string]any `json:"details"`
}

func (g *gateway) gwOllamaTags(w http.ResponseWriter, r *http.Request) {
	body, err := g.upstreamGet(r.Context(), "/v1/models", 10*time.Second, g.apiKey)
	if err != nil {
		writeOllamaError(w, http.StatusBadGateway, "engine unreachable: "+err.Error())
		return
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		writeOllamaError(w, http.StatusBadGateway, "bad engine /v1/models response")
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	models := make([]ollamaModel, 0, len(list.Data))
	for _, m := range list.Data {
		models = append(models, ollamaModel{
			Name: m.ID, Model: m.ID, ModifiedAt: now,
			Details: g.modelDetails(),
		})
	}
	writeJSON(w, 200, map[string]any{"models": models})
}

func (g *gateway) gwOllamaPS(w http.ResponseWriter, r *http.Request) {
	loaded, model := false, ""
	if body, err := g.upstreamGet(r.Context(), "/health", 5*time.Second, ""); err == nil {
		var h struct {
			Loaded bool   `json:"loaded"`
			Model  string `json:"model"`
		}
		if json.Unmarshal(body, &h) == nil {
			loaded, model = h.Loaded, h.Model
		}
	}
	out := map[string]any{"models": []any{}}
	if loaded && model != "" {
		out["models"] = []any{map[string]any{
			"name":    model,
			"model":   model,
			"size":    0,
			"details": g.modelDetails(),
		}}
	}
	writeJSON(w, 200, out)
}

func (g *gateway) gwOllamaShow(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Model string `json:"model"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body)
	model, _ := g.resolveModel(r.Context(), body.Model)
	writeJSON(w, 200, map[string]any{
		"modelfile":  "",
		"template":   "",
		"parameters": "",
		"details":    g.modelDetails(),
		"model_info": map[string]any{"general.name": model},
	})
}

func gwNotSupported(msg string) logFn {
	return func(w http.ResponseWriter, r *http.Request) {
		writeOllamaError(w, http.StatusNotImplemented, msg)
	}
}

func gwNoModelMgmt(w http.ResponseWriter, r *http.Request) {
	writeOllamaError(w, http.StatusNotFound,
		"model management is not available through the gateway (single-model service)")
}

func gwOllama404(w http.ResponseWriter, r *http.Request) {
	writeOllamaError(w, http.StatusNotFound, "unknown route")
}

// ------------------------------------------------------------------ chat ----

type ollamaMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Images  []any  `json:"images,omitempty"`
}

type ollamaChatReq struct {
	Model    string         `json:"model"`
	Messages []ollamaMessage `json:"messages"`
	Stream   *bool          `json:"stream"`
	Format   string         `json:"format"`
	Options  map[string]any `json:"options"`
}

type ollamaGenerateReq struct {
	Model   string         `json:"model"`
	Prompt  string         `json:"prompt"`
	System  string         `json:"system"`
	Images  []any          `json:"images"`
	Stream  *bool          `json:"stream"`
	Format  string         `json:"format"`
	Options map[string]any `json:"options"`
}

type usageStats struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

// toOpenAIContent converts an ollama message's content+images into the
// shape the OpenAI /v1/chat/completions endpoint expects: a plain string
// when there are no images, or an array of content parts when images are
// present (multimodal).
func toOpenAIContent(content string, images []any) any {
	if len(images) == 0 {
		return content
	}
	parts := make([]map[string]any, 0, len(images)+1)
	if content != "" {
		parts = append(parts, map[string]any{"type": "text", "text": content})
	}
	for _, img := range images {
		s, ok := img.(string)
		if !ok {
			continue
		}
		url := s
		if !strings.HasPrefix(url, "data:") {
			url = "data:image/png;base64," + s
		}
		parts = append(parts, map[string]any{
			"type":      "image_url",
			"image_url": map[string]string{"url": url},
		})
	}
	return parts
}

func (g *gateway) gwOllamaChat(w http.ResponseWriter, r *http.Request) {
	var req ollamaChatReq
	if err := decodeJSON(r, &req); err != nil {
		writeOllamaError(w, http.StatusBadRequest, err.Error())
		return
	}
	hasImages := false
	for _, m := range req.Messages {
		if len(m.Images) > 0 {
			hasImages = true
			break
		}
	}
	if hasImages && !g.hasVision(r.Context()) {
		writeOllamaError(w, http.StatusBadRequest,
			"vision is not available on this engine (upstream reports images:false)")
		return
	}
	if len(req.Messages) == 0 {
		writeOllamaError(w, http.StatusBadRequest, "messages is required")
		return
	}
	model, _ := g.resolveModel(r.Context(), req.Model)
	stream := req.Stream == nil || *req.Stream

	msgs := make([]map[string]any, 0, len(req.Messages))
	for _, m := range req.Messages {
		msgs = append(msgs, map[string]any{
			"role":    m.Role,
			"content": toOpenAIContent(m.Content, m.Images),
		})
	}
	openai := map[string]any{
		"model":    model,
		"messages": msgs,
		"stream":   stream,
	}
	applyOptions(openai, req.Options)
	if req.Format == "json" {
		openai["response_format"] = map[string]string{"type": "json_object"}
	}
	g.translate(w, r, model, openai, stream, "message")
}

func (g *gateway) gwOllamaGenerate(w http.ResponseWriter, r *http.Request) {
	var req ollamaGenerateReq
	if err := decodeJSON(r, &req); err != nil {
		writeOllamaError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(req.Images) > 0 && !g.hasVision(r.Context()) {
		writeOllamaError(w, http.StatusBadRequest,
			"vision is not available on this engine (upstream reports images:false)")
		return
	}
	if req.Prompt == "" {
		writeOllamaError(w, http.StatusBadRequest, "prompt is required")
		return
	}
	model, _ := g.resolveModel(r.Context(), req.Model)
	stream := req.Stream == nil || *req.Stream

	msgs := make([]map[string]any, 0, 2)
	if req.System != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": req.System})
	}
	msgs = append(msgs, map[string]any{
		"role":    "user",
		"content": toOpenAIContent(req.Prompt, req.Images),
	})

	openai := map[string]any{
		"model":    model,
		"messages": msgs,
		"stream":   stream,
	}
	applyOptions(openai, req.Options)
	if req.Format == "json" {
		openai["response_format"] = map[string]string{"type": "json_object"}
	}
	// /api/generate answers {"response": ...} chunks, not {"message": ...}.
	g.translate(w, r, model, openai, stream, "response")
}

// applyOptions maps the ollama `options` bag onto OpenAI chat fields.
func applyOptions(dst map[string]any, opts map[string]any) {
	if opts == nil {
		return
	}
	if v, ok := num(opts, "temperature"); ok {
		dst["temperature"] = v
	}
	if v, ok := num(opts, "top_p"); ok {
		dst["top_p"] = v
	}
	if v, ok := num(opts, "num_predict"); ok && v > 0 {
		dst["max_tokens"] = int(v)
	}
	if s, ok := opts["stop"]; ok {
		switch t := s.(type) {
		case string:
			dst["stop"] = []string{t}
		case []any:
			var stops []string
			for _, x := range t {
				if str, ok := x.(string); ok {
					stops = append(stops, str)
				}
			}
			if len(stops) > 0 {
				dst["stop"] = stops
			}
		}
	}
}

func num(m map[string]any, key string) (float64, bool) {
	switch t := m[key].(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	}
	return 0, false
}

// translate runs an OpenAI-shaped completion upstream and writes the
// answer back in the ollama dialect. contentKey is "message" for
// /api/chat and "response" for /api/generate.
func (g *gateway) translate(w http.ResponseWriter, r *http.Request, model string,
	body map[string]any, stream bool, contentKey string,
) {
	start := time.Now()
	buf, err := json.Marshal(body)
	if err != nil {
		writeOllamaError(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
		g.upstream.String()+"/v1/chat/completions", bytes.NewReader(buf))
	if err != nil {
		writeOllamaError(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if g.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+g.apiKey)
	}
	resp, err := g.client.Do(httpReq)
	if err != nil {
		writeOllamaError(w, http.StatusBadGateway, "engine unreachable: "+err.Error())
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		writeOllamaError(w, resp.StatusCode, strings.TrimSpace(string(errBody)))
		return
	}

	if !stream {
		var out struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
			Usage *usageStats `json:"usage"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			writeOllamaError(w, http.StatusBadGateway, "bad engine response: "+err.Error())
			return
		}
		content := ""
		if len(out.Choices) > 0 {
			content = out.Choices[0].Message.Content
		}
		final := map[string]any{
			"model":       model,
			"created_at":  nowNano(),
			"done":        true,
			"done_reason": "stop",
		}
		setContent(final, contentKey, content)
		addStats(final, out.Usage, start)
		writeJSON(w, 200, final)
		return
	}

	// Streaming: upstream SSE in, ollama NDJSON out.
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	fl := newFlusher(w)
	enc := json.NewEncoder(w)

	br := bufio.NewReaderSize(resp.Body, 1<<20)
	var usage *usageStats
	sawDone := false
	for {
		line, readErr := br.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 && bytes.HasPrefix(line, []byte("data:")) {
			data := bytes.TrimSpace(line[len("data:"):])
			if bytes.Equal(data, []byte("[DONE]")) {
				sawDone = true
			} else {
				var chunk struct {
					Choices []struct {
						Delta struct {
							Content string `json:"content"`
						} `json:"delta"`
					} `json:"choices"`
					Usage *usageStats `json:"usage"`
					Error *struct {
						Message string `json:"message"`
					} `json:"error"`
				}
				if json.Unmarshal(data, &chunk) == nil {
					if chunk.Error != nil && chunk.Error.Message != "" {
						enc.Encode(map[string]any{"error": chunk.Error.Message})
						fl.Flush()
						return
					}
					if chunk.Usage != nil {
						usage = chunk.Usage
					}
					if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
						out := map[string]any{
							"model":      model,
							"created_at": nowNano(),
							"done":       false,
						}
						setContent(out, contentKey, chunk.Choices[0].Delta.Content)
						enc.Encode(out)
						fl.Flush()
					}
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	final := map[string]any{
		"model":       model,
		"created_at":  nowNano(),
		"done":        true,
		"done_reason": "stop",
	}
	setContent(final, contentKey, "")
	addStats(final, usage, start)
	enc.Encode(final)
	fl.Flush()
	if !sawDone {
		log.Printf("engine-lan: upstream stream ended without [DONE] for model %q", model)
	}
}

func setContent(dst map[string]any, contentKey, content string) {
	if contentKey == "message" {
		dst["message"] = ollamaMessage{Role: "assistant", Content: content}
	} else {
		dst["response"] = content
	}
}

func addStats(dst map[string]any, usage *usageStats, start time.Time) {
	dst["total_duration"] = time.Since(start).Nanoseconds()
	dst["load_duration"] = 0
	if usage != nil {
		dst["prompt_eval_count"] = usage.PromptTokens
		dst["eval_count"] = usage.CompletionTokens
	}
}

// ------------------------------------------------------------- upstream -----

func (g *gateway) upstreamGet(ctx context.Context, path string, timeout time.Duration, key string) ([]byte, error) {
	c := &http.Client{Timeout: timeout}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.upstream.String()+path, nil)
	if err != nil {
		return nil, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upstream %s: %d %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

// upstreamHealth fetches the engine /health and caches the result
// (model name + vision flag) for 5 minutes. Always fetches fresh; the
// caller decides whether to use the cache first.
func (g *gateway) upstreamHealth(ctx context.Context) ([]byte, error) {
	body, err := g.upstreamGet(ctx, "/health", 5*time.Second, "")
	if err != nil {
		return nil, err
	}
	var h struct {
		Model  string `json:"model"`
		Loaded bool   `json:"loaded"`
		Images bool   `json:"images"`
	}
	if json.Unmarshal(body, &h) == nil {
		g.mu.Lock()
		g.modelID, g.modelSeen = h.Model, time.Now()
		g.healthImages = h.Images
		g.mu.Unlock()
	}
	return body, nil
}

// healthFresh reports whether the cached /health result is still valid
// (less than 5 minutes old and carries a model name).
func (g *gateway) healthFresh() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.modelID != "" && time.Since(g.modelSeen) < 5*time.Minute
}

// hasVision reports whether the upstream engine declares image input.
// Uses the cached health result when fresh; otherwise fetches. Defaults
// to false when the engine is unreachable or does not report the field.
func (g *gateway) hasVision(ctx context.Context) bool {
	if g.healthFresh() {
		g.mu.Lock()
		v := g.healthImages
		g.mu.Unlock()
		return v
	}
	if _, err := g.upstreamHealth(ctx); err != nil {
		log.Printf("engine-lan: vision check: /health failed (%v), assuming no vision", err)
		return false
	}
	g.mu.Lock()
	v := g.healthImages
	g.mu.Unlock()
	return v
}

// resolveModel maps a client-requested model name onto the model the
// engine actually serves. The gateway is single-model: any name (or an
// empty one) resolves to the loaded model, which is what ollama clients
// get from /api/tags anyway.
func (g *gateway) resolveModel(ctx context.Context, requested string) (string, error) {
	g.mu.Lock()
	cached, seen := g.modelID, g.modelSeen
	g.mu.Unlock()
	if cached != "" && time.Since(seen) < 5*time.Minute {
		return cached, nil
	}
	body, err := g.upstreamHealth(ctx)
	if err != nil {
		if cached != "" {
			log.Printf("engine-lan: /health failed (%v), using cached model %q", err, cached)
			return cached, nil
		}
		if requested != "" {
			return requested, fmt.Errorf("engine unreachable: %v", err)
		}
		return "", fmt.Errorf("engine unreachable: %v", err)
	}
	var h struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(body, &h) == nil && h.Model != "" {
		if requested != "" && requested != h.Model {
			log.Printf("engine-lan: mapping requested model %q -> loaded %q", requested, h.Model)
		}
		return h.Model, nil
	}
	if cached != "" {
		return cached, nil
	}
	return requested, nil
}

// -------------------------------------------------------------- helpers -----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeOllamaError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 8<<20))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("bad JSON body: %v", err)
	}
	return nil
}

func nowNano() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

type flusher struct{ w http.ResponseWriter }

func newFlusher(w http.ResponseWriter) *flusher { return &flusher{w: w} }

func (f *flusher) Flush() {
	if fl, ok := f.w.(http.Flusher); ok {
		fl.Flush()
	}
}