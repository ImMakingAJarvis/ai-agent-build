package reviewround

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type inboxTestEntry struct {
	name     string
	body     string
	typeflag byte
}

func inboxTestTarGz(t *testing.T, entries []inboxTestEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, entry := range entries {
		typeflag := entry.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		body := []byte(entry.body)
		if typeflag == tar.TypeDir || typeflag == tar.TypeSymlink || typeflag == tar.TypeLink {
			body = nil
		}
		hdr := &tar.Header{
			Name:     entry.name,
			Mode:     0o644,
			Size:     int64(len(body)),
			Typeflag: typeflag,
		}
		if typeflag == tar.TypeDir {
			hdr.Mode = 0o755
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("WriteHeader(%q): %v", entry.name, err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatalf("Write(%q): %v", entry.name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func inboxAssertFile(t *testing.T, dir, name, want string) {
	t.Helper()
	path := filepath.Join(dir, name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	if string(data) != want {
		t.Errorf("%s = %q, want %q", path, data, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%s): %v", path, err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("%s mode = %o, want 644", path, info.Mode().Perm())
	}
}

func inboxAssertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err == nil || !os.IsNotExist(err) {
		t.Errorf("%s exists or could not be checked: %v", path, err)
	}
}

func TestInbox(t *testing.T) {
	archive := inboxTestTarGz(t, []inboxTestEntry{
		{name: "owner-repo-sha/", typeflag: tar.TypeDir},
		{name: "owner-repo-sha/a.go", body: "package a"},
		{name: "owner-repo-sha/sub/b.go", body: "package sub"},
	})
	ioDir := t.TempDir()
	request := Request{
		PR: 9, Round: 2, MaxRounds: 3, HeadSHA: "head", BaseSHA: "base",
		Title: "Review", Body: "Body", CI: "success", Files: []string{"a.go"}, Earlier: []int{1},
	}
	bundle := Bundle{
		Tree:        archive,
		ChangePatch: []byte("change patch"),
		SincePatch:  []byte("since patch"),
		Request:     request,
		Earlier: []Earlier{{
			Round: 1, Verdict: []byte(`{"verdict":"approve"}`), Response: nil,
		}},
	}
	if err := WriteInbox(ioDir, 9, 2, bundle); err != nil {
		t.Fatalf("WriteInbox: %v", err)
	}
	dir := filepath.Join(ioDir, "pr-9-r2")
	inboxAssertFile(t, dir, "tree/a.go", "package a")
	inboxAssertFile(t, dir, "tree/sub/b.go", "package sub")
	inboxAssertFile(t, dir, "change.patch", "change patch")
	inboxAssertFile(t, dir, "since.patch", "since patch")
	inboxAssertFile(t, dir, "round-1/verdict.json", `{"verdict":"approve"}`)
	inboxAssertMissing(t, filepath.Join(dir, "round-1/response.json"))

	requestData, err := os.ReadFile(filepath.Join(dir, "request.json"))
	if err != nil {
		t.Fatalf("ReadFile(request.json): %v", err)
	}
	var gotRequest Request
	if err := json.Unmarshal(requestData, &gotRequest); err != nil {
		t.Fatalf("Unmarshal(request.json): %v", err)
	}
	if gotRequest.PR != request.PR || gotRequest.Round != request.Round || gotRequest.HeadSHA != request.HeadSHA {
		t.Errorf("request.json = %+v, want PR 9 round 2 head", gotRequest)
	}
	if !bytes.Contains(requestData, []byte("\n  \"pr\": 9,")) {
		t.Errorf("request.json is not indented by two spaces: %s", requestData)
	}

	err = filepath.WalkDir(filepath.Join(dir, "tree"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(filepath.Join(dir, "tree"), path)
		if relErr != nil {
			return relErr
		}
		for _, element := range strings.Split(filepath.ToSlash(rel), "/") {
			if element == ".git" {
				t.Errorf("tree contains .git entry %s", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(tree): %v", err)
	}
}

func TestInboxRound1(t *testing.T) {
	archive := inboxTestTarGz(t, []inboxTestEntry{
		{name: "owner-repo-sha/", typeflag: tar.TypeDir},
		{name: "owner-repo-sha/a.go", body: "package a"},
	})
	ioDir := t.TempDir()
	bundle := Bundle{
		Tree:        archive,
		ChangePatch: []byte("change patch"),
		Request:     Request{PR: 9, Round: 1},
	}
	if err := WriteInbox(ioDir, 9, 1, bundle); err != nil {
		t.Fatalf("WriteInbox: %v", err)
	}
	dir := filepath.Join(ioDir, "pr-9-r1")
	inboxAssertFile(t, dir, "tree/a.go", "package a")
	inboxAssertFile(t, dir, "change.patch", "change patch")
	inboxAssertMissing(t, filepath.Join(dir, "since.patch"))
}

func TestExtractTreeRefusesEscape(t *testing.T) {
	tests := []struct {
		name  string
		entry string
		file  string
	}{
		{name: "parent", entry: "owner-repo-sha/../evil.go", file: "evil.go"},
		{name: "git", entry: "owner-repo-sha/.git/config", file: ".git/config"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parent := t.TempDir()
			dest := filepath.Join(parent, "dest")
			archive := inboxTestTarGz(t, []inboxTestEntry{
				{name: "owner-repo-sha/", typeflag: tar.TypeDir},
				{name: "owner-repo-sha/a.go", body: "package a"},
				{name: test.entry, body: "bad"},
			})
			err := ExtractTree(archive, dest)
			if err == nil {
				t.Fatalf("ExtractTree(%s) succeeded, want an error", test.entry)
			}
			if !strings.Contains(err.Error(), "reviewround: bad entry path") {
				t.Errorf("ExtractTree error = %q, want bad entry path", err)
			}
			inboxAssertMissing(t, filepath.Join(parent, test.file))
			inboxAssertMissing(t, filepath.Join(dest, test.file))
		})
	}
}
