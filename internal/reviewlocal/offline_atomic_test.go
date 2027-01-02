package reviewlocal

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewround"
)

// An already-open reader must keep the old complete file after a replacement.
// A direct truncating write changes that inode and makes this test fail.
func TestOfflineAtomicWriteFile(t *testing.T) {
	root := t.TempDir()
	o := Offline{
		Inbox:   filepath.Join(root, "inbox"),
		Outbox:  filepath.Join(root, "outbox"),
		Changed: []string{"a.go"},
	}
	if err := os.MkdirAll(filepath.Join(o.Inbox, "tree"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := o.Call("write_file", `{"path":"a.go","content":"package old\n"}`); err != nil || got != "wrote a.go" {
		t.Fatalf("write old file = %q, %v", got, err)
	}
	path := filepath.Join(o.Outbox, "files", "a.go")
	old, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()

	if got, err := o.Call("write_file", `{"path":"a.go","content":"package new\n"}`); err != nil || got != "wrote a.go" {
		t.Fatalf("write new file = %q, %v", got, err)
	}
	previous, err := io.ReadAll(old)
	if err != nil {
		t.Fatal(err)
	}
	if string(previous) != "package old\n" {
		t.Errorf("open reader saw %q, want the previous complete contents", previous)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(current) != "package new\n" {
		t.Errorf("replacement = %q, want new contents", current)
	}
}

func TestOfflineAtomicWriteVerdict(t *testing.T) {
	root := t.TempDir()
	o := Offline{
		Inbox:   filepath.Join(root, "inbox"),
		Outbox:  filepath.Join(root, "outbox"),
		Changed: []string{"a.go"},
	}
	if got, err := o.Call("write_verdict", `{"verdict":"comment","summary":"old","comments":"[]"}`); err != nil || got != "verdict saved" {
		t.Fatalf("write old verdict = %q, %v", got, err)
	}
	path := filepath.Join(o.Outbox, "verdict.json")
	old, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()

	if got, err := o.Call("write_verdict", `{"verdict":"comment","summary":"new","comments":"[]"}`); err != nil || got != "verdict saved" {
		t.Fatalf("write new verdict = %q, %v", got, err)
	}
	previous, err := io.ReadAll(old)
	if err != nil {
		t.Fatal(err)
	}
	var oldVerdict struct {
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal(previous, &oldVerdict); err != nil {
		t.Fatalf("open reader saw partial JSON %q: %v", previous, err)
	}
	if oldVerdict.Summary != "old" {
		t.Errorf("open reader saw summary %q, want old", oldVerdict.Summary)
	}
	out, err := reviewround.ReadOutbox(o.Outbox, o.Changed)
	if err != nil {
		t.Fatalf("read replacement verdict: %v", err)
	}
	if out.Verdict.Summary != "new" {
		t.Errorf("replacement summary = %q, want new", out.Verdict.Summary)
	}
}
