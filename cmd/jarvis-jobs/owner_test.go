package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// TestCmdAddOwner (mu-3): -owner stores the owner; the default is
// $JARVIS_USER, else the DefaultOwner fallback.
func TestCmdAddOwner(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := cmdAdd(s, []string{"-id", "a", "-title", "T", "-owner", "partner"}, strings.NewReader("")); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get("a")
	if err != nil {
		t.Fatal(err)
	}
	if j.Owner != "partner" {
		t.Fatalf("owner = %q, want partner", j.Owner)
	}

	t.Setenv("JARVIS_USER", "guest")
	if err := cmdAdd(s, []string{"-id", "b", "-title", "T"}, strings.NewReader("")); err != nil {
		t.Fatal(err)
	}
	j, err = s.Get("b")
	if err != nil {
		t.Fatal(err)
	}
	if j.Owner != "guest" {
		t.Fatalf("JARVIS_USER default = %q, want guest", j.Owner)
	}

	os.Unsetenv("JARVIS_USER")
	if err := cmdAdd(s, []string{"-id", "c", "-title", "T"}, strings.NewReader("")); err != nil {
		t.Fatal(err)
	}
	j, err = s.Get("c")
	if err != nil {
		t.Fatal(err)
	}
	if j.Owner != agentjob.DefaultOwner {
		t.Fatalf("no env, owner = %q, want %q", j.Owner, agentjob.DefaultOwner)
	}
}

// TestCmdListOwnerFilter (mu-3): list -owner shows only that user's
// jobs, and every row carries the owner as its third field.
func TestCmdListOwnerFilter(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	for _, spec := range []struct{ id, owner string }{
		{"x1", "partner"}, {"x2", ""}, {"x3", "partner"},
	} {
		if err := cmdAdd(s, []string{"-id", spec.id, "-title", "T-" + spec.id, "-owner", spec.owner}, strings.NewReader("")); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if err := cmdList(s, []string{"-owner", "partner"}, &buf); err != nil {
		t.Fatal(err)
	}
	got := buf.String()
	if strings.Contains(got, "x2") {
		t.Fatalf("x2 (owner %q) leaked into partner filter:\n%s", agentjob.DefaultOwner, got)
	}
	for _, want := range []string{"x1", "x3"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%s missing from filtered list:\n%s", want, got)
		}
	}
	// Rows are status, id, owner, title, pr — owner is field 3.
	for _, line := range strings.Split(strings.TrimSpace(got), "\n") {
		if f := strings.Fields(line); len(f) >= 3 && f[1] == "x1" && f[2] != "partner" {
			t.Fatalf("x1 row owner field = %q, want partner: %s", f[2], line)
		}
	}
}