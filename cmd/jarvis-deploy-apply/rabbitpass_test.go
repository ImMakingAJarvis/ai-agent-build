package main

import (
	"os"
	"path/filepath"
	"testing"
)

// ensureRabbitmqPass covers the 2026-12-15 deploy failure: systemd-run gives
// this binary a bare environment, docker-compose.yml needs RABBITMQ_PASS to
// interpolate (`:?`), and every image target's build failed.
func TestEnsureRabbitmqPassLoadsFile(t *testing.T) {
	home := t.TempDir()
	conf := filepath.Join(home, ".config", "jarvis")
	if err := os.MkdirAll(conf, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conf, "rabbitmq-pass.env"),
		[]byte("RABBITMQ_PASS=s3cret-pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("JARVIS_CONF", "")
	os.Unsetenv("RABBITMQ_PASS")

	ensureRabbitmqPass()
	if got := os.Getenv("RABBITMQ_PASS"); got != "s3cret-pass" {
		t.Fatalf("RABBITMQ_PASS = %q, want s3cret-pass", got)
	}
}

func TestEnsureRabbitmqPassKeepsExistingEnv(t *testing.T) {
	home := t.TempDir()
	conf := filepath.Join(home, ".config", "jarvis")
	if err := os.MkdirAll(conf, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conf, "rabbitmq-pass.env"),
		[]byte("RABBITMQ_PASS=from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("JARVIS_CONF", "")
	t.Setenv("RABBITMQ_PASS", "already-set")

	ensureRabbitmqPass()
	if got := os.Getenv("RABBITMQ_PASS"); got != "already-set" {
		t.Fatalf("RABBITMQ_PASS = %q, want already-set", got)
	}
}

func TestEnsureRabbitmqPassNoFileIsNoop(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("JARVIS_CONF", "")
	os.Unsetenv("RABBITMQ_PASS")

	ensureRabbitmqPass()
	if _, ok := os.LookupEnv("RABBITMQ_PASS"); ok {
		t.Fatal("RABBITMQ_PASS set from a missing file")
	}
}

func TestEnsureRabbitmqPassHonorsJarvisConf(t *testing.T) {
	conf := t.TempDir()
	if err := os.WriteFile(filepath.Join(conf, "rabbitmq-pass.env"),
		[]byte("RABBITMQ_PASS=conf-dir-pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir()) // must not be read
	t.Setenv("JARVIS_CONF", conf)
	os.Unsetenv("RABBITMQ_PASS")

	ensureRabbitmqPass()
	if got := os.Getenv("RABBITMQ_PASS"); got != "conf-dir-pass" {
		t.Fatalf("RABBITMQ_PASS = %q, want conf-dir-pass", got)
	}
}
