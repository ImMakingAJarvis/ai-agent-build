package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/specs"
)

// The endpoint is public on the LAN, so the contract it keeps is narrow:
// it carries secret NAMES and connection facts, never a password. These
// tests pin that down from two directions — the JSON keys that may
// appear, and the bytes that come back.

// infraJSONKeys marshals one endpoint and returns the JSON keys, so a
// field added later that could carry a value is a test failure rather
// than a quiet leak.
func infraJSONKeys(t *testing.T, e settings.Endpoint) map[string]bool {
	t.Helper()
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	keys := make(map[string]bool, len(m))
	for k := range m {
		keys[k] = true
	}
	return keys
}

func TestInfraEndpointCarriesNamesNotValues(t *testing.T) {
	keys := infraJSONKeys(t, settings.Default().Infra.Postgres)
	want := map[string]bool{
		"host": true, "port": true, "tls": true, "database": true,
		"user": true, "password_secret": true,
	}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("postgres endpoint keys = %v, want %v", keys, want)
	}

	// No field may be named like a value. password_secret is the only
	// credential-shaped key and it is a NAME; anything holding a secret
	// value would have to be a new key, which the comparison above
	// rejects.
	for k := range keys {
		lower := strings.ToLower(k)
		if strings.Contains(lower, "password") && lower != "password_secret" {
			t.Errorf("endpoint has key %q, which looks like a secret value", k)
		}
		if strings.Contains(lower, "dsn") || strings.Contains(lower, "url") {
			t.Errorf("endpoint has key %q, which could carry credentials", k)
		}
	}
}

func TestInfraAPIServesTheSavedBlock(t *testing.T) {
	s := newTestServer(t)
	settingsRegistry(t, s)

	// A distinctive port and secret name so we can tell the saved block
	// from the package defaults. The planner/executor keys satisfy the
	// registry check the PUT runs; infra is what is under test.
	body := `{"default_planner":"plan-full","default_executor":"plan-full",` +
		`"cloud_executor":"plan-full","cloud_tags":["benchmark"],` +
		`"planner_effort":"low",` +
		`"infra":{"postgres":{"host":"db.example","port":6432,` +
		`"tls":false,"database":"appdb","user":"appuser",` +
		`"password_secret":"pg-test"},"rabbitmq":{"host":"","port":5672,` +
		`"tls":false,"vhost":"/","user":"jarvis","password_secret":"mq-test"}}}`
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, settingsRequest("PUT", body))
	if w.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body %s", w.Code, w.Body.String())
	}

	w2 := httptest.NewRecorder()
	s.routes().ServeHTTP(w2, httptest.NewRequest("GET", "/api/infra", nil))
	if w2.Code != http.StatusOK {
		t.Fatalf("GET /api/infra status = %d, body %s", w2.Code, w2.Body.String())
	}

	var got settings.Infra
	if err := json.Unmarshal(w2.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Postgres.Host != "db.example" || got.Postgres.Port != 6432 ||
		got.Postgres.Database != "appdb" || got.Postgres.User != "appuser" ||
		got.Postgres.PasswordSecret != "pg-test" || got.Postgres.TLS {
		t.Errorf("postgres block = %+v, want the saved one", got.Postgres)
	}
	if got.RabbitMQ.PasswordSecret != "mq-test" || got.RabbitMQ.Host != "" {
		t.Errorf("rabbitmq block = %+v, want the saved one", got.RabbitMQ)
	}

	// The secret VALUE never appears. Nothing in this handler reads the
	// secrets store, so a planted value cannot come back — but assert it
	// anyway, since the route is public.
	for _, leak := range []string{"postgres-app-value", "mq-test-value"} {
		if strings.Contains(w2.Body.String(), leak) {
			t.Errorf("/api/infra body leaks %q: %s", leak, w2.Body.String())
		}
	}
}

// A settings file that cannot be read still answers: a node asking where
// postgres lives needs an answer, and the defaults are a safe one.
func TestInfraAPIWithoutSettingsFileReturnsDefaults(t *testing.T) {
	s := newTestServer(t)

	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/api/infra", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var got settings.Infra
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, settings.Default().Infra) {
		t.Fatalf("block = %+v, want the defaults %+v", got, settings.Default().Infra)
	}
}

// The restart list is drawn from the embedded specs, so a spec declaring
// a dependency on an endpoint shows up with its compose services and
// units.
func TestRestartListComesFromSpecs(t *testing.T) {
	// rabbitmq has a spec (specs/rabbitmq.md) and dependents declare it,
	// so the list must name at least the agent loop.
	mq, err := restartList("rabbitmq")
	if err != nil {
		t.Fatal(err)
	}
	if len(mq) == 0 {
		t.Fatal("no spec declares a dependency on rabbitmq")
	}
	found := false
	for _, r := range mq {
		if r.Spec == "" || r.Name == "" {
			t.Errorf("row %+v has no spec id or name", r)
		}
		// A host service that depends on rabbitmq owns something to
		// restart; a CLI spec that links the client owns nothing, which
		// is fine — it just contributes no restart command.
		if r.Spec == "agent-run" {
			found = true
			if len(r.Units) == 0 && len(r.Compose) == 0 {
				t.Errorf("agent-run depends on rabbitmq but names nothing to restart")
			}
		}
	}
	if !found {
		t.Errorf("agent-run does not appear in the rabbitmq list: %+v", mq)
	}

	// specs/postgres.md exists, and the pgq-6 dependency sweep named
	// dependents; a host service among them must name its units or
	// compose services. A CLI spec owns nothing to restart — the same
	// allowance the rabbitmq loop above makes — the next invocation of
	// the CLI picks the new endpoint up.
	pg, err := restartList("postgres")
	if err != nil {
		t.Fatal(err)
	}
	all, err := specs.All()
	if err != nil {
		t.Fatal(err)
	}
	kind := map[string]string{}
	for _, sp := range all {
		kind[sp.ID] = sp.Kind
	}
	for _, r := range pg {
		if kind[r.Spec] == "cli" {
			continue
		}
		if len(r.Compose) == 0 && len(r.Units) == 0 {
			t.Errorf("row %s depends on postgres but names nothing to restart", r.Spec)
		}
	}

	// An endpoint nothing depends on is empty, not an error.
	none, err := restartList("nothing-depends-on-this")
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("unknown endpoint returned %d rows: %+v", len(none), none)
	}
}
// TestInfraAdvertisesBrokerEndpoint pins JDB t10: GET /api/infra answers
// the endpoint remote/LAN clients are told to use, rendered by the one
// renderer in internal/settings, alongside the endpoints this box itself
// dials. The advertised line is a deployment fact, never a stored setting,
// so a settings document that names another broker cannot move it.
func TestInfraAdvertisesBrokerEndpoint(t *testing.T) {
	s := newTestServer(t)
	t.Setenv("JARVIS_SETTINGS_FILE", filepath.Join(t.TempDir(), "settings.json"))

	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/api/infra", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/infra = %d, want 200", rec.Code)
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := settings.AdvertisedRabbitMQ()
	if got, _ := body["advertised_rabbitmq"].(string); got != want {
		t.Errorf("advertised_rabbitmq = %q, want %q", got, want)
	}
	// The advertised endpoint is the AMQPS listener on the LAN address —
	// not the local one the box dials, and not a plaintext port.
	if want != "111.1.2.27:5671, tls on" {
		t.Errorf("advertised endpoint = %q, want %q", want, "111.1.2.27:5671, tls on")
	}
	// The stored block still answers under its own keys: adding the
	// advertised line did not restructure the answer internal/infra reads.
	for _, k := range []string{"postgres", "rabbitmq"} {
		if _, ok := body[k].(map[string]any); !ok {
			t.Errorf("response lost the %q block", k)
		}
	}
}

// TestSettingsPageAdvertisesBrokerEndpoint: the /settings form shows the
// same advertised line, read-only, above the editable rabbitmq fields.
func TestSettingsPageAdvertisesBrokerEndpoint(t *testing.T) {
	s := newTestServer(t)
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/settings", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /settings = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, settings.AdvertisedRabbitMQ()) {
		t.Errorf("/settings does not advertise %q", settings.AdvertisedRabbitMQ())
	}
	if !strings.Contains(body, "111.1.2.27:5671") {
		t.Errorf("/settings does not name the advertised host:port")
	}
}
