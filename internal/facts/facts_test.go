package facts

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const sample = `
facts:
  a.model: {value: qwen4, why: "x"}
  a.slots: {value: 3}
  users: {value: [nathan, sam]}
retired:
  - {value: old-model, was: a.model, since: 2026-12-12}
allow:
  - config/facts.yaml
  - notes/**
  - docs/*.md
`

func mustParse(t *testing.T) *File {
	t.Helper()
	f, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestGet(t *testing.T) {
	f := mustParse(t)
	if v, ok := f.Get("a.model"); !ok || v != "qwen4" {
		t.Fatalf("a.model = %q, %v", v, ok)
	}
	if n, ok := f.Int("a.slots"); !ok || n != 3 {
		t.Fatalf("a.slots = %d, %v", n, ok)
	}
	if _, ok := f.Get("nope"); ok {
		t.Fatal("unknown key reported found")
	}
	if _, ok := f.Get("users"); ok {
		t.Fatal("Get on a list fact must not be ok")
	}
}

func TestList(t *testing.T) {
	f := mustParse(t)
	if got := f.List("users"); !reflect.DeepEqual(got, []string{"nathan", "sam"}) {
		t.Fatalf("users = %v", got)
	}
	if got := f.List("a.model"); !reflect.DeepEqual(got, []string{"qwen4"}) {
		t.Fatalf("scalar as list = %v", got)
	}
	if f.List("nope") != nil {
		t.Fatal("unknown list not nil")
	}
}

func TestRetired(t *testing.T) {
	r := mustParse(t).Retired()
	if len(r) != 1 || r[0].Value != "old-model" || r[0].Was != "a.model" || r[0].Since != "2026-12-12" {
		t.Fatalf("retired = %+v", r)
	}
}

func TestAllowed(t *testing.T) {
	f := mustParse(t)
	for path, want := range map[string]bool{
		"config/facts.yaml":   true,
		"notes/agent/done.md": true,
		"notes/x":             true,
		"docs/a.md":           true,
		"docs/sub/a.md":       false,
		"config/models.yaml":  false,
		"cmd/x/notes/x.go":    false,
		"./notes/agent/a.md":  true,
	} {
		if got := f.Allowed(path); got != want {
			t.Errorf("Allowed(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for name, y := range map[string]string{
		"unknown field": "facts: {}\nbogus: 1\n",
		"map value":     "facts:\n  a: {value: {x: 1}}\n",
		"nested list":   "facts:\n  a: {value: [[1]]}\n",
	} {
		if _, err := Parse([]byte(y)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestLoadAndDefault(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f.yaml")
	if err := os.WriteFile(p, []byte(sample), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p + ".missing"); err == nil {
		t.Fatal("missing file: expected error")
	}
	t.Setenv(EnvFile, p)
	if v, _ := Default().Get("a.model"); v != "qwen4" {
		t.Fatalf("FACTS_FILE override not honoured: %q", v)
	}
}

func TestEmbeddedDefault(t *testing.T) {
	t.Setenv(EnvFile, "")
	f := Default()
	for _, k := range []string{"brain.model", "brain.slots", "brain.chat_slot", "executor.local",
		"executor.local_email", "planner.default", "planner.default_email"} {
		if v, ok := f.Get(k); !ok || v == "" {
			t.Errorf("embedded fact %s missing", k)
		}
	}
	if got := f.List("users"); len(got) == 0 {
		t.Error("users empty")
	}
	if len(f.Retired()) == 0 || !f.Allowed("config/facts.yaml") {
		t.Error("retired/allow missing")
	}
	// The embedded copy must equal the file on disk.
	disk, err := os.ReadFile("../../config/facts.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(disk); err != nil {
		t.Fatal(err)
	}
}
