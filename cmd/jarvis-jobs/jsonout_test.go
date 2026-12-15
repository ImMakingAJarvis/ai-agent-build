package main

// The machine-readable CLI surface (card pgq-13): `version` prints the
// build stamp, `show -json` one Job document, `list -json` one Job per line
// in List order. These run in files mode only — the JSON shape is the same
// in every backend, and the db-mode suites cover the read path itself.

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

func TestCmdVersion(t *testing.T) {
	var buf bytes.Buffer
	cmdVersion(&buf)
	got := buf.String()
	if !strings.HasPrefix(got, "jarvis-jobs ") {
		t.Errorf("version header wrong: %q", got)
	}
	for _, want := range []string{"revision: ", "time: "} {
		if !strings.Contains(got, want) {
			t.Errorf("version output missing %q:\n%s", want, got)
		}
	}
	// Under `go test` the binary is built from a checkout, so the linker
	// recorded a revision; a binary built outside a VCS answers "unknown",
	// which is also fine — the stamp exists either way.
}

func TestCmdShowJSON(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedJobs(t, s, "sj1", agentjob.Ready)

	var buf bytes.Buffer
	if err := cmdShow(s, []string{"-json", "sj1"}, &buf); err != nil {
		t.Fatal(err)
	}
	var j agentjob.Job
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &j); err != nil {
		t.Fatalf("show -json did not print one Job document: %v\n%s", err, buf.String())
	}
	if j.ID != "sj1" || j.Title != "T sj1" || j.Status != agentjob.Ready || j.Instructions != "do it" {
		t.Errorf("show -json = %+v, want the whole sj1 document", j)
	}
	// Without -json the human lines are unchanged.
	buf.Reset()
	if err := cmdShow(s, []string{"sj1"}, &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "sj1 — T sj1") {
		t.Errorf("human show changed:\n%s", buf.String())
	}
	// An unknown id is still an error.
	if err := cmdShow(s, []string{"-json", "absent"}, &bytes.Buffer{}); err == nil {
		t.Error("show -json of an absent job succeeded")
	}
}

func TestCmdListJSON(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	seedJobs(t, s, "lj1", agentjob.Ready)
	seedJobs(t, s, "lj2", agentjob.Done)
	seedJobs(t, s, "lj3", agentjob.Failed)

	var buf bytes.Buffer
	if err := cmdList(s, []string{"-json"}, &buf); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("list -json printed %d lines, want 3 (one Job per line, no tally): %q", len(lines), buf.String())
	}
	seen := map[string]agentjob.Job{}
	for _, line := range lines {
		var j agentjob.Job
		if err := json.Unmarshal([]byte(line), &j); err != nil {
			t.Fatalf("line is not a Job document: %v\n%s", err, line)
		}
		seen[j.ID] = j
	}
	for _, id := range []string{"lj1", "lj2", "lj3"} {
		j, ok := seen[id]
		if !ok {
			t.Fatalf("list -json missing %s", id)
		}
		if j.Instructions != "do it" {
			t.Errorf("%s: instructions = %q, want the card text", id, j.Instructions)
		}
	}
	// The status filter applies as it does to the human rows.
	buf.Reset()
	if err := cmdList(s, []string{"-json", "failed"}, &buf); err != nil {
		t.Fatal(err)
	}
	lines = strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], `"lj3"`) {
		t.Errorf("filtered list -json = %q, want only lj3", buf.String())
	}
}