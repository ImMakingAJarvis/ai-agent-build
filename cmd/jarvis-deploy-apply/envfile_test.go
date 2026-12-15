package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadEnvFileSetsMissingKeysOnly(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rabbitmq-pass.env")
	content := "# written by scripts/jarvis-rabbit-env\n\nRABBITMQ_PASS=s3cret\nRABBITMQ_USER=jarvis\nbroken line\n=nokey\n"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RABBITMQ_PASS", "already-set") // the environment wins over the file
	os.Unsetenv("RABBITMQ_USER")
	defer os.Unsetenv("RABBITMQ_USER")

	loadEnvFile(p)

	if got := os.Getenv("RABBITMQ_PASS"); got != "already-set" {
		t.Errorf("RABBITMQ_PASS = %q, want the existing environment value", got)
	}
	if got := os.Getenv("RABBITMQ_USER"); got != "jarvis" {
		t.Errorf("RABBITMQ_USER = %q, want jarvis", got)
	}
}

func TestLoadEnvFileMissingIsNoop(t *testing.T) {
	loadEnvFile(filepath.Join(t.TempDir(), "nope.env")) // must not panic or set anything
}

func TestSourceRabbitPassEnvUsesHomeConfPath(t *testing.T) {
	home := t.TempDir()
	conf := filepath.Join(home, ".config", "jarvis")
	if err := os.MkdirAll(conf, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conf, "rabbitmq-pass.env"), []byte("RABBITMQ_PASS=fromfile\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	os.Unsetenv("RABBITMQ_PASS")
	defer os.Unsetenv("RABBITMQ_PASS")

	sourceRabbitPassEnv()

	if got := os.Getenv("RABBITMQ_PASS"); got != "fromfile" {
		t.Errorf("RABBITMQ_PASS = %q, want fromfile", got)
	}
}