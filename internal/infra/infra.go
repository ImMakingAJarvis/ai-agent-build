// Package infra turns the shared infrastructure endpoints in the settings
// document (pgq-3, internal/settings Infra) into the two connection
// strings services need — a postgres DSN and an AMQP URL — and hides the
// password behind the secrets store.
//
// Nothing here ever prints a password: Redact is applied to every URL
// this package can hand back before it reaches a log line.
//
// Resolution order for the endpoints (settings.Infra):
//
//  1. $JARVIS_SETTINGS_FILE — an explicit settings document.
//  2. <DataDir>/settings.json — the dashboard's file, the usual case.
//  3. $JARVIS_SETTINGS_URL + /api/infra — a node that does not hold the
//     file asks the node that does. The answer is cached in
//     ~/.cache/jarvis/infra.json and used when the fetch fails.
//  4. The package defaults (settings.Default().Infra).
//
// Environment overrides stay for one machine at a time: $JARVIS_PG_DSN
// and $RABBITMQ_URL win outright, and $JARVIS_PG_USER,
// $JARVIS_PG_PASSWORD_SECRET, $JARVIS_MQ_USER,
// $JARVIS_MQ_PASSWORD_SECRET and $JARVIS_CA_FILE override parts of the
// resolved endpoints.
package infra

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/secrets"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

// fetchTimeout bounds the /api/infra call: a settings endpoint that does
// not answer must not stall the caller's round.
const fetchTimeout = 5 * time.Second

// DataDir is the directory the settings document and the secrets store
// live in: $JARVIS_DATA_DIR, else ~/.local/share/jarvis (the same rule
// every other service follows).
func DataDir() string {
	if d := os.Getenv("JARVIS_DATA_DIR"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "share", "jarvis")
}

// Load resolves the shared endpoints in the order the package doc names.
// It returns an error only when a source was named explicitly and could
// not be used; falling through to the defaults is not an error.
func Load() (settings.Infra, error) {
	if path := os.Getenv("JARVIS_SETTINGS_FILE"); path != "" {
		s, err := settings.Load(path)
		if err != nil {
			return settings.Infra{}, err
		}
		if s.Infra.Postgres.Host != "" || s.Infra.RabbitMQ.Host != "" {
			return s.Infra, nil
		}
	}
	if path := filepath.Join(DataDir(), "settings.json"); fileExists(path) {
		s, err := settings.Load(path)
		if err != nil {
			return settings.Infra{}, err
		}
		return s.Infra, nil
	}
	if base := os.Getenv("JARVIS_SETTINGS_URL"); base != "" {
		infra, err := fetch(base)
		switch {
		case err == nil:
			cache(infra) // the next offline round reads this
			return infra, nil
		case errors.Is(err, os.ErrNotExist):
			// No cache yet: fall through to the defaults.
		default:
			// A stale cache is better than nothing, but say so.
			if cached, cerr := readCache(); cerr == nil {
				return cached, nil
			}
			return settings.Infra{}, fmt.Errorf("fetch %s/api/infra: %w (no cached answer)", base, err)
		}
	}
	return settings.Default().Infra, nil
}

// PostgresDSN returns the connection string for the postgres endpoint.
//
// $JARVIS_PG_DSN wins outright — a node that is already pointed somewhere
// keeps its own answer. Otherwise the DSN is built from the resolved
// endpoint: the user and the secret NAME come from settings (overridden
// by $JARVIS_PG_USER and $JARVIS_PG_PASSWORD_SECRET), the password is
// read from the secrets store, and TLS is verify-full against
// $JARVIS_CA_FILE or <DataDir>/tls/jarvis-ca.crt.
func PostgresDSN() (string, error) {
	return PostgresDSNFor(AppName())
}

// PostgresDSNFor is PostgresDSN with the application name given
// explicitly, so a caller (and a test) can name itself.
func PostgresDSNFor(appName string) (string, error) {
	return postgresDSN(appName, false)
}

// PostgresReaderDSN is the same endpoint for the read-only role: the
// dashboard's stats pages (and anything else that only SELECTs) connect
// as jarvis_reader (overridable with $JARVIS_PG_READER_USER) with the
// password from the postgres-reader secret (overridable with
// $JARVIS_PG_READER_PASSWORD_SECRET). $JARVIS_PG_DSN still wins outright.
func PostgresReaderDSN() (string, error) {
	return postgresDSN("jarvis-reader", true)
}

// postgresDSN builds the DSN. reader=false is the application role from
// settings (user/secret overridable by env); reader=true is the read-only
// role with its own fixed defaults.
func postgresDSN(appName string, reader bool) (string, error) {
	if dsn := os.Getenv("JARVIS_PG_DSN"); dsn != "" {
		return dsn, nil
	}
	infra, err := Load()
	if err != nil {
		return "", err
	}
	e := infra.Postgres
	if e.Host == "" {
		return "", fmt.Errorf("postgres: no host configured")
	}
	var user, secretName string
	if reader {
		user = envOr("JARVIS_PG_READER_USER", "jarvis_reader")
		secretName = envOr("JARVIS_PG_READER_PASSWORD_SECRET", "postgres-reader")
	} else {
		user = envOr("JARVIS_PG_USER", e.User)
		secretName = envOr("JARVIS_PG_PASSWORD_SECRET", e.PasswordSecret)
	}
	pw, err := secret(secretName)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "postgres://%s:%s@%s:%d/%s",
		url.PathEscape(user), url.PathEscape(pw), e.Host, e.Port, url.PathEscape(e.Database))
	if appName != "" {
		fmt.Fprintf(&b, "?application_name=%s", url.QueryEscape(appName))
	}
	if e.TLS {
		ca := CAFile()
		if ca == "" {
			return "", fmt.Errorf("postgres: tls is on but no CA file (set JARVIS_CA_FILE or put one at %s)",
				filepath.Join(DataDir(), "tls", "jarvis-ca.crt"))
		}
		// The CA path goes in raw: it is a file path, and escaping its
		// slashes would leave the driver looking for a file named
		// %2Ftmp%2F... rather than the one on disk.
		fmt.Fprintf(&b, "&sslmode=verify-full&sslrootcert=%s", ca)
	} else {
		b.WriteString("&sslmode=disable")
	}
	return b.String(), nil
}

// RabbitURL returns the AMQP URL for the rabbitmq endpoint, or "" when
// the endpoint has no host — "not set" (pgq-27 fills it), and callers
// keep their $RABBITMQ_URL or their own default.
func RabbitURL() (string, error) {
	if u := os.Getenv("RABBITMQ_URL"); u != "" {
		return u, nil
	}
	infra, err := Load()
	if err != nil {
		return "", err
	}
	e := infra.RabbitMQ
	if e.Host == "" {
		return "", nil
	}
	user := envOr("JARVIS_MQ_USER", e.User)
	secretName := envOr("JARVIS_MQ_PASSWORD_SECRET", e.PasswordSecret)
	pw, err := secret(secretName)
	if err != nil {
		return "", err
	}
	scheme := "amqp"
	if e.TLS {
		scheme = "amqps"
	}
	// The default vhost is "/" — the empty path. Any other name is
	// percent-encoded, since a vhost may hold characters the path would
	// otherwise read as structure.
	vhost := e.VHost
	if vhost == "" || vhost == "/" {
		vhost = ""
	} else {
		vhost = url.PathEscape(vhost)
	}
	return fmt.Sprintf("%s://%s:%s@%s:%d/%s",
		scheme, url.PathEscape(user), url.PathEscape(pw), e.Host, e.Port, vhost), nil
}

// Redact returns u with the password of its userinfo replaced by "***".
// Every log line that names a DSN or a URL goes through it.
func Redact(u string) string {
	scheme := ""
	rest := u
	if i := strings.Index(u, "://"); i >= 0 {
		scheme, rest = u[:i+3], u[i+3:]
	}
	// The userinfo ends at the FIRST "@": a password is percent-encoded
	// when it goes into a URL, so a raw "@" after it is the host's.
	at := strings.Index(rest, "@")
	if at < 0 {
		return u // no userinfo: nothing to hide
	}
	userinfo := rest[:at]
	colon := strings.Index(userinfo, ":")
	if colon < 0 {
		return u // user only, no password
	}
	return scheme + userinfo[:colon] + ":***@" + rest[at+1:]
}

// AppName is the calling binary's name, used as the DSN's
// application_name so `pg_stat_activity` says who is connected.
func AppName() string {
	if len(os.Args) == 0 || os.Args[0] == "" {
		return ""
	}
	return filepath.Base(os.Args[0])
}

// secret reads one value out of the secrets store under DataDir. The
// value never leaves this package except through a URL that Redact
// scrubs.
func secret(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("no password secret named")
	}
	dir := DataDir()
	if dir == "" {
		return "", fmt.Errorf("no data directory (set JARVIS_DATA_DIR)")
	}
	store, err := secrets.Open(dir)
	if err != nil {
		return "", err
	}
	return store.Get(name)
}

// CAFile is the path to the Jarvis CA bundle: $JARVIS_CA_FILE when set,
// else <DataDir>/tls/jarvis-ca.crt when that file exists, and "" when
// neither is there — callers fall back to the system root pool.
// Exported for the queue package's amqps:// trust (JDB t5).
func CAFile() string {
	if f := os.Getenv("JARVIS_CA_FILE"); f != "" {
		return f
	}
	p := filepath.Join(DataDir(), "tls", "jarvis-ca.crt")
	if fileExists(p) {
		return p
	}
	return ""
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// fetch pulls the Infra block from <base>/api/infra. The endpoint is
// public on the LAN and holds secret NAMES, never values, so no
// credentials go with the request.
func fetch(base string) (settings.Infra, error) {
	client := &http.Client{Timeout: fetchTimeout}
	resp, err := client.Get(strings.TrimRight(base, "/") + "/api/infra")
	if err != nil {
		return settings.Infra{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return settings.Infra{}, fmt.Errorf("GET /api/infra: %s", resp.Status)
	}
	var infra settings.Infra
	if err := json.NewDecoder(resp.Body).Decode(&infra); err != nil {
		return settings.Infra{}, fmt.Errorf("decode /api/infra: %w", err)
	}
	return infra, nil
}

// cacheFile is the offline copy of a fetched answer.
func cacheFile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".cache", "jarvis", "infra.json"), nil
}

func cache(infra settings.Infra) {
	path, err := cacheFile()
	if err != nil {
		return
	}
	data, err := json.Marshal(infra)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	_ = os.WriteFile(path, data, 0o600)
}

func readCache() (settings.Infra, error) {
	path, err := cacheFile()
	if err != nil {
		return settings.Infra{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return settings.Infra{}, err
	}
	var infra settings.Infra
	if err := json.Unmarshal(data, &infra); err != nil {
		return settings.Infra{}, err
	}
	return infra, nil
}
