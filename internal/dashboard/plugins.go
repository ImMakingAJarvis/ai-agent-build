package dashboard

// The plugin host endpoints (plg-7, docs/work-board/plugins-plan.md):
// GET /api/plugins proxies the host's manifest+status list, and
// PUT /api/settings/plugins/{id} stores one plugin's switch and field
// values in settings.json. The dashboard holds no manifests of its own —
// plugind's /plugins is the single declaration source, so a new plugin
// needs no dashboard change (the settings page renders whatever the
// manifests carry, one generic JS renderer per field type).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/registry"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// plugindTimeout bounds every request to the plugin host — the proxy,
// the manifest fetch inside the config PUT and the settings page's
// manifest fetch. The plan (plg-7) names 2 s.
const plugindTimeout = 2 * time.Second

// pluginStatus is one entry of plugind's GET /plugins: a plugin's
// manifest plus its live state (the host's Status, plg-4). The JSON
// contract is snake_case; the nested Settings fields keep plugin.Field's
// own (untagged) names, which is what the host marshals too.
type pluginStatus struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Summary     string         `json:"summary"`
	Listens     []string       `json:"listens"`
	Settings    []plugin.Field `json:"settings"`
	Enabled     bool           `json:"enabled"`
	Values      map[string]any `json:"values"`
	State       string         `json:"state"`
	Handled     int64          `json:"handled"`
	Failed      int64          `json:"failed"`
	Skipped     int64          `json:"skipped"`
	LastEventAt time.Time      `json:"last_event_at"`
	LastError   string         `json:"last_error"`
}

// fetchPlugins reads the host's manifest+status list with the 2 s
// deadline. An unset PLUGIND_URL, an unreachable host and a host that
// answers with an error or malformed JSON are all errors — the callers
// turn them into a 502 or a page banner.
func (s *Server) fetchPlugins(ctx context.Context) ([]pluginStatus, error) {
	if s.plugindURL == "" {
		return nil, errors.New("PLUGIND_URL is not set")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.plugindURL+"/plugins", nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: plugindTimeout}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("plugin host unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("plugin host returned %s", resp.Status)
	}
	var out []pluginStatus
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("plugin host sent invalid JSON: %w", err)
	}
	return out, nil
}

// handlePluginsProxy serves GET /api/plugins (plg-7): plugind's
// /plugins passthrough under the 2 s deadline. With PLUGIND_URL unset or
// the host unreachable it answers 502 {"error":"plugin host down"}; any
// other status the host produces is passed through as-is (a 404 from the
// host stays a 404 here).
func (s *Server) handlePluginsProxy(w http.ResponseWriter, r *http.Request) {
	if s.plugindURL == "" {
		respondJSONStatus(w, map[string]string{"error": "plugin host down"}, http.StatusBadGateway)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), plugindTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.plugindURL+"/plugins", nil)
	if err != nil {
		respondJSONStatus(w, map[string]string{"error": "plugin host down"}, http.StatusBadGateway)
		return
	}
	resp, err := (&http.Client{}).Do(req) // the request context is the deadline
	if err != nil {
		respondJSONStatus(w, map[string]string{"error": "plugin host down"}, http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

// pluginConfigRequest is the PUT /api/settings/plugins/{id} body (plg-7):
// the switch (a pointer — absent means "not set here", the manifest
// default rules) and the field values (absent or null means no values
// stored for the plugin).
type pluginConfigRequest struct {
	Enabled *bool          `json:"enabled"`
	Values  map[string]any `json:"values"`
}

// handlePluginConfigPut serves PUT /api/settings/plugins/{id}: it takes
// {"enabled": bool, "values": {...}}, validates the values against the
// plugin's manifest — plugin.ValidateValues, the one implementation, so
// unknown keys, wrong types, ints outside Min/Max, enums outside their
// options and model ids without the field's role all answer 400 — then
// stores the config in settings.json (Load → SetPlugin → Save, atomic)
// and announces plugin.<id>.configured. The announcement is best-effort:
// a broker that is down logs one line and never fails the save.
func (s *Server) handlePluginConfigPut(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req pluginConfigRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON body: "+err.Error(), http.StatusBadRequest)
		return
	}

	// The manifest comes from the host — the plan forbids a second source
	// of truth. 502 when the host is down, 404 when the id is not there.
	ctx, cancel := context.WithTimeout(r.Context(), plugindTimeout)
	defer cancel()
	statuses, err := s.fetchPlugins(ctx)
	if err != nil {
		respondJSONStatus(w, map[string]string{"error": "plugin host down"}, http.StatusBadGateway)
		return
	}
	var fields []plugin.Field
	found := false
	for _, st := range statuses {
		if st.ID == id {
			fields = st.Settings
			found = true
			break
		}
	}
	if !found {
		respondJSONStatus(w, map[string]string{"error": "no such plugin: " + id}, http.StatusNotFound)
		return
	}

	// Validate the submitted values against the manifest. Model fields
	// check through settings.CheckRole (inside ValidateValues), the one
	// definition the plan requires.
	reg, err := registry.Load(s.modelsPath)
	if err != nil {
		http.Error(w, "model registry unavailable: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if err := plugin.ValidateValues(fields, req.Values, reg); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Store. A settings file that exists but does not parse is an error,
	// not a reset (settings.Load).
	st, err := settings.Load(s.settingsPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	st.SetPlugin(id, req.Enabled, req.Values)
	if err := settings.Save(s.settingsPath, st); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Announce, best-effort.
	s.publishPluginConfigured(id, req.Enabled)

	respondJSON(w, map[string]any{"id": id, "enabled": req.Enabled, "values": req.Values})
}

// pluginEvents publishes plugin.<id>.configured. Nil means the default
// (publishPluginConfigured's broker path); the tests install a stub so
// the save's happy path runs without one.
type pluginEvents func(id string, enabled *bool) error

// publishPluginConfigured puts plugin.<id>.configured on the events
// exchange (Data {"enabled": …}). A failure is logged and swallowed —
// the event is for the record; the host reloads settings.json on the
// next delivery and never needs it (plg-7).
func (s *Server) publishPluginConfigured(id string, enabled *bool) {
	publish := s.pluginEvents
	if publish == nil {
		publish = s.brokerPluginEvents
	}
	if err := publish(id, enabled); err != nil {
		fmt.Fprintf(os.Stderr, "dashboard: plugin %s: publish plugin.%s.configured: %v\n", id, id, err)
	}
}

// brokerPluginEvents is the default publisher: the dashboard's
// persistent RabbitMQ connection, a fresh channel per save (a config
// PUT is rare), the events exchange declared idempotently.
func (s *Server) brokerPluginEvents(id string, enabled *bool) error {
	conn := s.rabbit()
	if conn == nil {
		return errors.New("rabbitmq is not connected")
	}
	ch, err := conn.NewChannel()
	if err != nil {
		return err
	}
	defer ch.Close()
	if err := ch.ExchangeDeclare(queue.EventsExchange, "topic", true, false, false, false, nil); err != nil {
		return err
	}
	ev := queue.Event{
		Kind:    queue.PluginKind,
		Subject: id,
		State:   "configured",
		Source:  "dashboard",
		At:      time.Now().UTC(),
		Data:    map[string]any{"enabled": enabled},
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	return ch.PublishWithContext(context.Background(), queue.EventsExchange, ev.RoutingKey(),
		false, false, amqp.Publishing{
			ContentType:  "application/json",
			Body:         body,
			DeliveryMode: amqp.Persistent,
			Timestamp:    time.Now(),
		})
}
