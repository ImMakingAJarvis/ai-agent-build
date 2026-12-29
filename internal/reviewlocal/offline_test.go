package reviewlocal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOffline(t *testing.T) {
	root := t.TempDir()
	inbox := filepath.Join(root, "inbox", "pr-7-r2")
	outbox := filepath.Join(root, "outbox", "pr-7-r2")
	if err := os.MkdirAll(filepath.Join(inbox, "tree"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inbox, "tree", "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inbox, "change.patch"), []byte("diff --git a/a.go b/a.go\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	o := Offline{Inbox: inbox, Outbox: outbox, Changed: []string{"a.go"}}

	got, err := o.Call("read_file", `{"path":"a.go"}`)
	if err != nil || got != "package a\n" {
		t.Fatalf("read_file = %q, %v; want package a", got, err)
	}
	got, err = o.Call("read_file", `{"path":"../x"}`)
	if err == nil || !strings.Contains(err.Error(), "reviewlocal: path outside the tree") {
		t.Fatalf("read_file escape = %q, %v; want a tree error", got, err)
	}

	got, err = o.Call("list_dir", `{"path":""}`)
	if err != nil || got != "a.go\n" {
		t.Fatalf("list_dir = %q, %v; want a.go", got, err)
	}
	got, err = o.Call("search", `{"pattern":"package"}`)
	if err != nil || got != "a.go:1: package a" {
		t.Fatalf("search = %q, %v; want a.go:1: package a", got, err)
	}
	got, err = o.Call("pr_diff", `{}`)
	if err != nil || got != "diff --git a/a.go b/a.go\n" {
		t.Fatalf("pr_diff = %q, %v; want the patch", got, err)
	}

	got, err = o.Call("write_file", `{"path":"a.go","content":"package changed\n"}`)
	if err != nil || got != "wrote a.go" {
		t.Fatalf("write_file = %q, %v; want wrote a.go", got, err)
	}
	output, err := os.ReadFile(filepath.Join(outbox, "files", "a.go"))
	if err != nil || string(output) != "package changed\n" {
		t.Fatalf("outbox file = %q, %v", output, err)
	}
	original, err := os.ReadFile(filepath.Join(inbox, "tree", "a.go"))
	if err != nil || string(original) != "package a\n" {
		t.Fatalf("inbox tree changed: %q, %v", original, err)
	}
	got, err = o.Call("write_file", `{"path":"other.go","content":"package other\n"}`)
	if err != nil || !strings.Contains(got, "reviewlocal: path is not one of the PR's changed files") {
		t.Fatalf("write_file other.go = %q, %v; want the outFile error as text", got, err)
	}

	got, err = o.Call("write_verdict", `{"verdict":"changes_requested","summary":"needs a fix","comments":"[]"}`)
	if err != nil || got != "changes_requested needs at least one blocker; use comment, or mark the finding blocker" {
		t.Fatalf("write_verdict without blocker = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(outbox, "verdict.json")); !os.IsNotExist(err) {
		t.Fatalf("verdict.json exists after rejected verdict: %v", err)
	}

	got, err = o.Call("write_verdict", `{"verdict":"changes_requested","summary":"needs a fix","comments":"[{\"path\":\"a.go\",\"line\":3,\"body\":\"bad\",\"severity\":\"blocker\"}]"}`)
	if err != nil || got != "verdict saved" {
		t.Fatalf("write_verdict = %q, %v; want verdict saved", got, err)
	}
	data, err := os.ReadFile(filepath.Join(outbox, "verdict.json"))
	if err != nil {
		t.Fatal(err)
	}
	var verdict struct {
		Comments []struct {
			ID       string `json:"id"`
			Severity string `json:"severity"`
		} `json:"comments"`
	}
	if err := json.Unmarshal(data, &verdict); err != nil {
		t.Fatal(err)
	}
	if len(verdict.Comments) != 1 || verdict.Comments[0].ID != "F1" || verdict.Comments[0].Severity != "blocker" {
		t.Fatalf("verdict comments = %+v; want F1 blocker", verdict.Comments)
	}

	got, err = o.Call("write_verdict", `{"verdict":"comment","summary":"note","comments":[{"path":"a.go","line":1,"body":"note"}]}`)
	if err != nil || got != "verdict saved" {
		t.Fatalf("write_verdict native comments = %q, %v", got, err)
	}
	got, err = o.Call("write_verdict", `{"verdict":"comment","summary":"bad","comments":"[{\"path\":\"a.go\",\"line\":1,\"body\":\"bad\",\"severity\":\"major\"}]"}`)
	if err != nil || got != "reviewlocal: severity must be blocker or minor" {
		t.Fatalf("write_verdict severity = %q, %v", got, err)
	}
}

func TestOfflineTestSiblingAndSymlinks(t *testing.T) {
	root := t.TempDir()
	tree := filepath.Join(root, "inbox", "tree")
	if err := os.MkdirAll(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(root, "secret")
	if err := os.WriteFile(secret, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(tree, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(tree, "dir")); err != nil {
		t.Fatal(err)
	}
	o := Offline{Inbox: filepath.Join(root, "inbox"), Outbox: filepath.Join(root, "outbox"), Changed: []string{"a.go"}}

	if got, err := o.Call("write_file", `{"path":"a_test.go","content":"package a\n"}`); err != nil || got != "wrote a_test.go" {
		t.Errorf("write_file a_test.go = %q, %v; want it written", got, err)
	}
	for _, call := range [][2]string{
		{"read_file", `{"path":"link"}`},
		{"read_file", `{"path":"dir/secret"}`},
		{"list_dir", `{"path":"dir"}`},
		{"search", `{"pattern":"secret","path":"dir/secret"}`},
	} {
		if got, err := o.Call(call[0], call[1]); err == nil || !strings.Contains(err.Error(), "path outside the tree") {
			t.Errorf("%s %s = %q, %v; want a tree error", call[0], call[1], got, err)
		}
	}
}
