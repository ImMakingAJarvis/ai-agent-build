package queue

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/secrets"
)

// testCAPEM builds a self-signed CA certificate as PEM for the DialOpts
// tests (no static cert in the tree).
func testCAPEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "jarvis-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	block := pem.Block{Type: "CERTIFICATE", Bytes: der}
	return pem.EncodeToMemory(&block)
}

func TestDialOptsTLSConfigUntuned(t *testing.T) {
	cfg, tuned, err := (DialOpts{URL: "amqp://localhost:5672/"}).tlsConfig()
	if err != nil {
		t.Fatalf("tlsConfig: %v", err)
	}
	if tuned || cfg != nil {
		t.Fatalf("plain amqp:// must stay untuned (amqp.Dial path), got tuned=%v cfg=%v", tuned, cfg)
	}
}

func TestDialOptsTLSConfigCA(t *testing.T) {
	ca := testCAPEM(t)
	cfg, tuned, err := (DialOpts{URL: "amqps://remote:5671/", CACert: ca}).tlsConfig()
	if err != nil {
		t.Fatalf("tlsConfig: %v", err)
	}
	if !tuned || cfg == nil {
		t.Fatal("a CA bundle must tune the dial")
	}
	if cfg.RootCAs == nil {
		t.Fatal("CA bundle did not land in RootCAs")
	}
	// The pool must actually contain our CA: its subject DN has to appear
	// in the pool's subjects.
	block, _ := pem.Decode(ca)
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse test CA: %v", err)
	}
	found := false
	for _, sb := range cfg.RootCAs.Subjects() {
		if string(sb) == string(cert.RawSubject) {
			found = true
		}
	}
	if !found {
		t.Fatalf("test CA not in the pool (subjects=%d)", len(cfg.RootCAs.Subjects()))
	}
}

func TestDialOptsTLSConfigInsecure(t *testing.T) {
	cfg, tuned, err := (DialOpts{URL: "amqps://remote:5671/", InsecureSkipVerify: true}).tlsConfig()
	if err != nil {
		t.Fatalf("tlsConfig: %v", err)
	}
	if !tuned || cfg == nil || !cfg.InsecureSkipVerify {
		t.Fatalf("insecure flag must produce InsecureSkipVerify, got tuned=%v cfg=%v", tuned, cfg)
	}
}

func TestDialOptsTLSConfigBadCA(t *testing.T) {
	_, _, err := (DialOpts{CACert: []byte("not a pem bundle")}).tlsConfig()
	if err == nil {
		t.Fatal("a non-PEM CA bundle must be rejected (a typo'd ca_file must not silently fall back to system roots)")
	}
}

// quietEnv isolates the resolver from the machine's real environment:
// every source ResolveURL and infra consult is pinned to a value (or an
// empty temp dir), so the tests below assert the resolution order, not
// whatever this box happens to export.
func quietEnv(t *testing.T) string {
	t.Helper()
	t.Setenv("RABBITMQ_URL", "")
	t.Setenv("JARVIS_SETTINGS_FILE", "")
	t.Setenv("JARVIS_SETTINGS_URL", "")
	t.Setenv("JARVIS_MQ_USER", "")
	t.Setenv("JARVIS_MQ_PASSWORD_SECRET", "")
	t.Setenv("JARVIS_CA_FILE", "")
	dir := t.TempDir()
	t.Setenv("JARVIS_DATA_DIR", dir)
	return dir
}

// writeSettings drops a settings.json whose rabbitmq endpoint points at
// host, with its password secret already in the store.
func writeSettings(t *testing.T, dir, host string) {
	t.Helper()
	store, err := secrets.Open(dir)
	if err != nil {
		t.Fatalf("open secrets store: %v", err)
	}
	if err := store.Put("mq-test-pw", "s3cr3t"); err != nil {
		t.Fatalf("put secret: %v", err)
	}
	body := `{"infra":{"rabbitmq":{"host":"` + host + `","port":5672,"user":"mquser","password_secret":"mq-test-pw"}}}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(body), 0o600); err != nil {
		t.Fatalf("write settings.json: %v", err)
	}
}

func TestRabbitURLResolveEnvWins(t *testing.T) {
	dir := quietEnv(t)
	writeSettings(t, dir, "settings-host")
	t.Setenv("RABBITMQ_URL", "amqp://env-host:5672")
	got, err := ResolveURL()
	if err != nil {
		t.Fatalf("ResolveURL: %v", err)
	}
	if got != "amqp://env-host:5672" {
		t.Fatalf("env must win over settings: got %q", got)
	}
}

func TestRabbitURLResolveFromSettings(t *testing.T) {
	dir := quietEnv(t)
	writeSettings(t, dir, "settings-host")
	got, err := ResolveURL()
	if err != nil {
		t.Fatalf("ResolveURL: %v", err)
	}
	want := "amqp://mquser:s3cr3t@settings-host:5672/"
	if got != want {
		t.Fatalf("settings URL: got %q, want %q", got, want)
	}
}

func TestRabbitURLResolveMissing(t *testing.T) {
	quietEnv(t) // empty data dir: no settings.json, no env
	_, err := ResolveURL()
	if err == nil {
		t.Fatal("ResolveURL must fail when neither source names a broker")
	}
	const want = "RABBITMQ_URL is not set: export it, or run scripts/jarvis-rabbit-env and point the unit at /home/agent/.config/jarvis/rabbitmq-host.env"
	if err.Error() != want {
		t.Fatalf("error text:\n got %q\nwant %q", err.Error(), want)
	}
	// NewConn must surface the same error rather than dial a default.
	if _, err := NewConn(); err == nil {
		t.Fatal("NewConn must fail when no broker URL is configured")
	}
}

func TestAMQPSDialerRootCAs(t *testing.T) {
	dir := quietEnv(t)
	caPath := filepath.Join(dir, "jarvis-ca.crt")
	if err := os.WriteFile(caPath, testCAPEM(t), 0o600); err != nil {
		t.Fatalf("write CA: %v", err)
	}
	t.Setenv("JARVIS_CA_FILE", caPath)
	cfg, err := amqpsTLSConfig("amqps://broker.example:5671/")
	if err != nil {
		t.Fatalf("amqpsTLSConfig: %v", err)
	}
	if cfg.RootCAs == nil || len(cfg.RootCAs.Subjects()) == 0 {
		t.Fatal("amqps:// must produce a non-empty RootCAs pool from the CA file")
	}
	if cfg.ServerName != "broker.example" {
		t.Fatalf("ServerName: got %q, want %q", cfg.ServerName, "broker.example")
	}
}

func TestAMQPSDialerSystemPool(t *testing.T) {
	quietEnv(t) // no JARVIS_CA_FILE, no <DataDir>/tls/jarvis-ca.crt
	cfg, err := amqpsTLSConfig("amqps://broker.example:5671/")
	if err != nil {
		t.Fatalf("amqpsTLSConfig: %v", err)
	}
	if cfg.RootCAs != nil {
		t.Fatal("with no CA file the pool must stay nil (system roots), not empty")
	}
	if cfg.ServerName != "broker.example" {
		t.Fatalf("ServerName: got %q, want %q", cfg.ServerName, "broker.example")
	}
}
