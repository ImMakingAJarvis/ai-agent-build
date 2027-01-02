package reviewround

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// An already-open reader must keep the old complete file after a replacement.
// A direct truncating write changes that inode and makes this test fail.
func TestWriteFileAtomicReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "request.json")
	if err := writeFile(dir, "request.json", []byte(`{"version":"old"}`)); err != nil {
		t.Fatalf("writeFile old: %v", err)
	}
	old, err := os.Open(path)
	if err != nil {
		t.Fatalf("open old file: %v", err)
	}
	defer old.Close()

	if err := writeFile(dir, "request.json", []byte(`{"version":"new"}`)); err != nil {
		t.Fatalf("writeFile new: %v", err)
	}
	got, err := io.ReadAll(old)
	if err != nil {
		t.Fatalf("read old file: %v", err)
	}
	if string(got) != `{"version":"old"}` {
		t.Errorf("open reader saw %q, want the previous complete contents", got)
	}
	final, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read replacement: %v", err)
	}
	if string(final) != `{"version":"new"}` {
		t.Errorf("replacement = %q, want new contents", final)
	}
}

func TestResponseAtomicReplacement(t *testing.T) {
	dir := t.TempDir()
	initial := Response{PR: 42, Round: 2, HeadSHA: "old"}
	if err := WriteResponse(dir, initial); err != nil {
		t.Fatalf("WriteResponse old: %v", err)
	}
	old, err := os.Open(filepath.Join(dir, "response.json"))
	if err != nil {
		t.Fatalf("open old response: %v", err)
	}
	defer old.Close()

	updated := Response{PR: 42, Round: 2, HeadSHA: "new"}
	if err := WriteResponse(dir, updated); err != nil {
		t.Fatalf("WriteResponse new: %v", err)
	}
	got, err := io.ReadAll(old)
	if err != nil {
		t.Fatalf("read old response: %v", err)
	}
	var previous Response
	if err := json.Unmarshal(got, &previous); err != nil {
		t.Fatalf("decode old response: %v", err)
	}
	if previous.HeadSHA != "old" {
		t.Errorf("open reader saw head %q, want old", previous.HeadSHA)
	}
	current, err := ReadResponse(dir)
	if err != nil {
		t.Fatalf("ReadResponse replacement: %v", err)
	}
	if current.HeadSHA != "new" {
		t.Errorf("replacement head = %q, want new", current.HeadSHA)
	}
}
