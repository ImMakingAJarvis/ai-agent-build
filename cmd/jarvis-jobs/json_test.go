// json_test.go — the stable machine contract (card jobs-show-list-json):
// the key set of `show -json` and `list -json`, the lite list's missing
// instructions, and the unknown-id exit code of the built binary.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// contractKeys is the exact top-level key set every contract row carries
// — show and list alike. It mirrors the jobs table's row shape; changing
// it is a breaking change for the scripts and the Python reader.
var contractKeys = []string{
	"id", "spec", "state", "status", "priority", "pool", "affinity",
	"not_before", "created_at", "updated_at",
}

func assertContractKeys(t *testing.T, row map[string]json.RawMessage, what string) {
	t.Helper()
	if len(row) != len(contractKeys) {
		t.Errorf("%s: key set has %d keys, want %d: %v", what, len(row), len(contractKeys), rowKeys(row))
	}
	for _, k := range contractKeys {
		if _, ok := row[k]; !ok {
			t.Errorf("%s: missing key %q (have: %v)", what, k, rowKeys(row))
		}
	}
}

func rowKeys(row map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(row))
	for k := range row {
		keys = append(keys, k)
	}
	return keys
}

func TestShowJSON(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := cmdAdd(s, []string{"-id", "sj", "-title", "Show JSON", "-priority", "7"}, strings.NewReader("do it")); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus("sj", agentjob.State{Status: agentjob.Ready}); err != nil {
		t.Fatal(err)
	}
	j, err := s.Get("sj")
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := writeJobJSON(&buf, s, j, false); err != nil {
		t.Fatal(err)
	}
	var row map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &row); err != nil {
		t.Fatalf("show -json did not print one JSON object: %v\n%s", err, buf.String())
	}
	assertContractKeys(t, row, "show -json")

	if id, _ := row["id"]; string(id) != `"sj"` {
		t.Errorf("id = %s, want \"sj\"", id)
	}
	if st, _ := row["status"]; string(st) != `"ready"` {
		t.Errorf("status = %s, want \"ready\"", st)
	}
	if pr, _ := row["priority"]; string(pr) != "7" {
		t.Errorf("priority = %s, want 7", pr)
	}
	if pool, _ := row["pool"]; string(pool) != `"default"` {
		t.Errorf("pool = %s, want \"default\"", pool)
	}
	if aff, _ := row["affinity"]; string(aff) != `"box"` {
		t.Errorf("affinity = %s, want \"box\"", aff)
	}

	// spec and state are the stored documents, nested.
	var spec map[string]json.RawMessage
	if err := json.Unmarshal(row["spec"], &spec); err != nil {
		t.Fatalf("spec is not a JSON object: %v", err)
	}
	if _, ok := spec["instructions"]; !ok {
		t.Error("show -json spec lost the instructions (Get carries the full document)")
	}
	if ti, ok := spec["title"]; !ok || string(ti) != `"Show JSON"` {
		t.Errorf("spec.title = %s, want \"Show JSON\"", ti)
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(row["state"], &state); err != nil {
		t.Fatalf("state is not a JSON object: %v", err)
	}
	if sv, ok := state["status"]; !ok || string(sv) != `"ready"` {
		t.Errorf("state.status = %s, want \"ready\"", sv)
	}

	// Timestamps: created_at parses, updated_at is set (the job was
	// just written, so its state.json mtime exists).
	var created time.Time
	if err := json.Unmarshal(row["created_at"], &created); err != nil || created.IsZero() {
		t.Errorf("created_at did not parse to a real time: %s (%v)", row["created_at"], err)
	}
	var updated time.Time
	if err := json.Unmarshal(row["updated_at"], &updated); err != nil || updated.IsZero() {
		t.Errorf("updated_at did not parse to a real time: %s (%v)", row["updated_at"], err)
	}
}

func TestListJSON(t *testing.T) {
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seedJobs(t, s, "la", agentjob.Ready)
	seedJobs(t, s, "lb", agentjob.Failed)
	seedJobs(t, s, "lc", agentjob.Done)

	var buf bytes.Buffer
	if err := cmdList(s, []string{"-json"}, &buf); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &rows); err != nil {
		t.Fatalf("list -json did not print a JSON array: %v\n%s", err, buf.String())
	}
	if len(rows) != 3 {
		t.Fatalf("list -json printed %d rows, want 3", len(rows))
	}
	for _, row := range rows {
		assertContractKeys(t, row, "list -json row")
		// The lite rule: the list view never carries the instructions.
		var spec map[string]json.RawMessage
		if err := json.Unmarshal(row["spec"], &spec); err != nil {
			t.Fatalf("row spec is not a JSON object: %v", err)
		}
		if _, ok := spec["instructions"]; ok {
			t.Errorf("list -json row %v carries instructions (lite rule broken)", row["id"])
		}
	}

	// The status filter applies to the JSON face too.
	buf.Reset()
	if err := cmdList(s, []string{"-json", "failed"}, &buf); err != nil {
		t.Fatal(err)
	}
	rows = nil
	if err := json.Unmarshal(buf.Bytes(), &rows); err != nil {
		t.Fatalf("filtered list -json: %v\n%s", err, buf.String())
	}
	if len(rows) != 1 {
		t.Fatalf("filtered list -json printed %d rows, want 1", len(rows))
	}
	if id, _ := rows[0]["id"]; string(id) != `"lb"` {
		t.Errorf("filtered row id = %s, want \"lb\"", id)
	}

	// An empty result is still a JSON array, never nothing.
	buf.Reset()
	if err := cmdList(s, []string{"-json", "running"}, &buf); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buf.String()) != "[]" {
		t.Errorf("empty list -json = %q, want []", buf.String())
	}
}

// buildJarvisJobs compiles the CLI so a test can watch its real exit
// code — os.Exit is not observable from an in-process call.
func buildJarvisJobs(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "jarvis-jobs")
	out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

func TestShowJSONUnknownIDExit(t *testing.T) {
	bin := buildJarvisJobs(t)
	dataDir := t.TempDir()

	cmd := exec.Command(bin, "show", "-json", "no-such-job")
	cmd.Env = append(os.Environ(), "JARVIS_DATA_DIR="+dataDir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("show -json no-such-job: want a non-zero exit, got nil error")
	}
	if exitErr.ExitCode() != 1 {
		t.Errorf("show -json no-such-job exited %d, want 1", exitErr.ExitCode())
	}
	// The contract: a ONE-line message on stderr, nothing on stdout.
	lines := strings.Split(strings.TrimRight(stderr.String(), "\n"), "\n")
	if len(lines) != 1 || lines[0] == "" {
		t.Errorf("stderr is not exactly one line: %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "no-such-job") {
		t.Errorf("stderr message does not name the job: %q", stderr.String())
	}
}

func TestVersionSubcommand(t *testing.T) {
	bin := buildJarvisJobs(t)
	cmd := exec.Command(bin, "version")
	cmd.Env = append(os.Environ(), "JARVIS_DATA_DIR="+t.TempDir())
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	got := string(out)
	if !strings.Contains(got, "jarvis-jobs ") {
		t.Errorf("version output missing the version line:\n%s", got)
	}
	if !strings.Contains(got, "backend mode: files") {
		t.Errorf("version output missing the backend mode:\n%s", got)
	}
}