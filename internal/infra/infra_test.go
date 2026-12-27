package infra

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/secrets"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// setup puts the test in a world of its own: a data dir with the
// settings document and the two secrets, a temp HOME for the infra cache,
// and every env override cleared so nothing leaks in from the round.
func setup(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", "")
	for _, k := range []string{"JARVIS_SETTINGS_FILE", "JARVIS_SETTINGS_URL", "JARVIS_PG_DSN",
		"RABBITMQ_URL", "JARVIS_PG_USER", "JARVIS_PG_PASSWORD_SECRET", "JARVIS_MQ_USER",
		"JARVIS_MQ_PASSWORD_SECRET", "JARVIS_CA_FILE",
		"JARVIS_PG_READER_USER", "JARVIS_PG_READER_PASSWORD_SECRET"} {
		t.Setenv(k, "")
	}
	st, err := secrets.Open(dir)
	if err != nil {
		t.Fatalf("secrets.Open: %v", err)
	}
	if err := st.Put("postgres-app", "pw:with/special"); err != nil {
		t.Fatalf("put postgres secret: %v", err)
	}
	if err := st.Put("postgres-reader", "reader-pw"); err != nil {
		t.Fatalf("put reader secret: %v", err)
	}
	if err := st.Put("rabbitmq-jarvis", "mq-pw"); err != nil {
		t.Fatalf("put rabbit secret: %v", err)
	}
	return dir
}

// writeSettings saves an infra block as the dashboard would.
func writeSettings(t *testing.T, dir string, infra settings.Infra) {
	t.Helper()
	if err := settings.Save(filepath.Join(dir, "settings.json"),
		settings.Settings{Infra: infra}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
}

func pgInfra(tls bool) settings.Infra {
	e := settings.DefaultPostgres()
	e.TLS = tls
	return settings.Infra{Postgres: e}
}

func TestPostgresDSNWithTLS(t *testing.T) {
	dir := setup(t)
	writeSettings(t, dir, pgInfra(true))
	ca := filepath.Join(dir, "tls", "jarvis-ca.crt")
	if err := os.MkdirAll(filepath.Dir(ca), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ca, []byte("ca"), 0o600); err != nil {
		t.Fatal(err)
	}
	dsn, err := PostgresDSNFor("jarvis-test")
	if err != nil {
		t.Fatalf("PostgresDSNFor: %v", err)
	}
	// url.PathEscape leaves ":" alone in a path segment; "/" is escaped.
	want := "postgres://jarvis_app:pw:with%2Fspecial@111.1.2.27:5432/jarvis" +
		"?application_name=jarvis-test&sslmode=verify-full&sslrootcert=" + ca
	if dsn != want {
		t.Errorf("dsn =\n%s\nwant\n%s", Redact(dsn), Redact(want))
	}
	if strings.Contains(dsn, "with/special") {
		t.Error("the raw password leaked into the DSN")
	}
}

func TestPostgresDSNWithoutTLS(t *testing.T) {
	dir := setup(t)
	writeSettings(t, dir, pgInfra(false))
	dsn, err := PostgresDSNFor("x")
	if err != nil {
		t.Fatalf("PostgresDSNFor: %v", err)
	}
	if !strings.Contains(dsn, "sslmode=disable") || strings.Contains(dsn, "sslrootcert") {
		t.Errorf("tls off dsn = %s", Redact(dsn))
	}
}

func TestPostgresDSNEnvWins(t *testing.T) {
	setup(t)
	t.Setenv("JARVIS_PG_DSN", "postgres://other/ignore-me")
	dsn, err := PostgresDSN()
	if err != nil {
		t.Fatalf("PostgresDSN: %v", err)
	}
	if dsn != "postgres://other/ignore-me" {
		t.Errorf("dsn = %s, want the env value even with no settings file", dsn)
	}
}

func TestPostgresDSNOwnerAndSecretOverrides(t *testing.T) {
	dir := setup(t)
	writeSettings(t, dir, pgInfra(false))
	t.Setenv("JARVIS_PG_USER", "round_user")
	t.Setenv("JARVIS_PG_PASSWORD_SECRET", "rabbitmq-jarvis")
	dsn, err := PostgresDSNFor("x")
	if err != nil {
		t.Fatalf("PostgresDSNFor: %v", err)
	}
	if !strings.Contains(dsn, "round_user:mq-pw@") {
		t.Errorf("dsn = %s, want the overridden user and secret", Redact(dsn))
	}
}

func TestPostgresDSNNeedsACAWHENtlsIsOn(t *testing.T) {
	dir := setup(t)
	writeSettings(t, dir, pgInfra(true)) // no CA file anywhere
	if _, err := PostgresDSNFor("x"); err == nil {
		t.Fatal("PostgresDSNFor accepted tls with no CA file")
	}
}

func TestPostgresReaderDSN(t *testing.T) {
	dir := setup(t)
	writeSettings(t, dir, pgInfra(false))
	dsn, err := PostgresReaderDSN()
	if err != nil {
		t.Fatalf("PostgresReaderDSN: %v", err)
	}
	if !strings.Contains(dsn, "jarvis_reader:reader-pw@111.1.2.27:5432/jarvis") {
		t.Errorf("dsn = %s, want the reader role on the configured endpoint", Redact(dsn))
	}
	if !strings.Contains(dsn, "application_name=jarvis-reader") {
		t.Errorf("dsn = %s, want the reader app name", Redact(dsn))
	}
}

func TestPostgresReaderDSNEnvWins(t *testing.T) {
	setup(t)
	t.Setenv("JARVIS_PG_DSN", "postgres://other/ignore-me")
	dsn, err := PostgresReaderDSN()
	if err != nil {
		t.Fatalf("PostgresReaderDSN: %v", err)
	}
	if dsn != "postgres://other/ignore-me" {
		t.Errorf("dsn = %s, want the env value", dsn)
	}
}

func TestRabbitURL(t *testing.T) {
	dir := setup(t)
	infra := settings.Default().Infra
	infra.RabbitMQ.Host = "111.1.2.27"
	writeSettings(t, dir, infra)
	u, err := RabbitURL()
	if err != nil {
		t.Fatalf("RabbitURL: %v", err)
	}
	if want := "amqp://jarvis:mq-pw@111.1.2.27:5672/"; u != want {
		t.Errorf("url = %s, want %s", Redact(u), Redact(want))
	}
	if Redact(u) != "amqp://jarvis:***@111.1.2.27:5672/" {
		t.Errorf("redact = %s", Redact(u))
	}
}

func TestRabbitURLUnsetHostIsEmpty(t *testing.T) {
	dir := setup(t)
	writeSettings(t, dir, settings.Default().Infra) // host "" is the default
	u, err := RabbitURL()
	if err != nil {
		t.Fatalf("RabbitURL: %v", err)
	}
	if u != "" {
		t.Errorf("url = %q, want empty until pgq-27 sets a host", u)
	}
}

func TestRabbitURLEnvWins(t *testing.T) {
	setup(t)
	t.Setenv("RABBITMQ_URL", "amqp://env-host/")
	u, err := RabbitURL()
	if err != nil {
		t.Fatalf("RabbitURL: %v", err)
	}
	if u != "amqp://env-host/" {
		t.Errorf("url = %s", u)
	}
}

func TestRedact(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"postgres://u:pw@h:5432/db?sslmode=disable", "postgres://u:***@h:5432/db?sslmode=disable"},
		{"amqps://jarvis:s3cr3t@111.1.2.27:5672/vh", "amqps://jarvis:***@111.1.2.27:5672/vh"},
		{"postgres://u@h/db", "postgres://u@h/db"},         // no password: unchanged
		{"postgres://h/db", "postgres://h/db"},             // no userinfo: unchanged
		// A password in a URL is percent-encoded, so the first "@" is
		// the end of the userinfo; a raw "@" after it belongs to the host.
		{"postgres://u:pw@h/db", "postgres://u:***@h/db"},
	} {
		if got := Redact(tc.in); got != tc.want {
			t.Errorf("Redact(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestLoadPrefersSettingsFile covers resolution steps 1 and 2.
func TestLoadPrefersSettingsFile(t *testing.T) {
	dir := setup(t)
	writeSettings(t, dir, settings.Default().Infra)
	other := t.TempDir()
	infra := settings.Default().Infra
	infra.Postgres.Host = "10.0.0.9"
	writeSettings(t, other, infra)
	t.Setenv("JARVIS_SETTINGS_FILE", filepath.Join(other, "settings.json"))

	got, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Postgres.Host != "10.0.0.9" {
		t.Errorf("host = %s, want the JARVIS_SETTINGS_FILE endpoint", got.Postgres.Host)
	}
}

// TestLoadFallsBackToCacheWhenFetchFails: a node whose settings endpoint
// is down keeps working off the last answer it saw.
func TestLoadFallsBackToCacheWhenFetchFails(t *testing.T) {
	setup(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	t.Setenv("JARVIS_SETTINGS_URL", srv.URL)

	// Seed the cache by hand — the file the last good fetch wrote.
	home, _ := os.UserHomeDir()
	cacheDir := filepath.Join(home, ".cache", "jarvis")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cached := settings.Default().Infra
	cached.Postgres.Host = "cached-host"
	data, _ := json.Marshal(cached)
	if err := os.WriteFile(filepath.Join(cacheDir, "infra.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Postgres.Host != "cached-host" {
		t.Errorf("host = %s, want the cached endpoint", got.Postgres.Host)
	}
}

// TestLoadWritesCacheOnFetch: a successful fetch is cached for the next
// offline round.
func TestLoadWritesCacheOnFetch(t *testing.T) {
	setup(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/infra" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(settings.Default().Infra)
	}))
	defer srv.Close()
	t.Setenv("JARVIS_SETTINGS_URL", srv.URL)

	got, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Postgres.Host != "111.1.2.27" {
		t.Errorf("host = %s", got.Postgres.Host)
	}
	home, _ := os.UserHomeDir()
	if !fileExists(filepath.Join(home, ".cache", "jarvis", "infra.json")) {
		t.Error("a successful fetch wrote no cache file")
	}
}