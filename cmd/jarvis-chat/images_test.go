package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pngBytes / jpegBytes / webpBytes are minimal real-format headers for
// the sniffer (the content after the magic bytes is irrelevant here).
var (
	pngBytes  = append([]byte("\x89PNG\r\n\x1a\n"), []byte("rest")...)
	jpegBytes = append([]byte("\xff\xd8\xff\xe0"), []byte("rest")...)
	webpBytes = append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), []byte("rest")...)
)

func TestSaveImageBytesSniffsAndNames(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	cases := []struct {
		name string
		b    []byte
		ext  string
	}{
		{"png", pngBytes, ".png"},
		{"jpg", jpegBytes, ".jpg"},
		{"webp", webpBytes, ".webp"},
	}
	for _, c := range cases {
		path, err := saveImageBytes(c.b, "123456789")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !strings.HasSuffix(path, "/123456789"+c.ext) {
			t.Errorf("%s: path %q does not end in %s", c.name, path, c.ext)
		}
		got, err := os.ReadFile(path)
		if err != nil || !strings.HasPrefix(string(got), string(c.b[:4])) {
			t.Errorf("%s: saved bytes differ: %v", c.name, err)
		}
		// The file must live under the shared tree the workers mount.
		rel, err := filepath.Rel(filepath.Join(home, ".local", "share", "jarvis", "chat-images"), path)
		if err != nil || !filepath.IsLocal(filepath.Dir(rel)) && strings.Count(rel, string(os.PathSeparator)) != 1 {
			t.Errorf("%s: path %q is not chat-images/<day>/<file>", c.name, path)
		}
	}
}

func TestSaveImageBytesRejects(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, err := saveImageBytes(nil, "1"); err == nil {
		t.Error("empty bytes must fail")
	}
	if _, err := saveImageBytes([]byte("GIF89a-not-supported"), "1"); err == nil {
		t.Error("a non png/jpeg/webp attachment must fail")
	}
}

func TestSaveImageAttachmentDownloads(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(pngBytes)
	}))
	defer srv.Close()

	path, err := saveImageAttachment(srv.URL, "42")
	if err != nil {
		t.Fatalf("saveImageAttachment: %v", err)
	}
	if !strings.HasSuffix(path, "/42.png") {
		t.Errorf("path %q does not end in 42.png", path)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("saved file missing: %v", err)
	}

	// A 404 must surface as an error, not an empty saved file.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer bad.Close()
	if _, err := saveImageAttachment(bad.URL, "43"); err == nil {
		t.Error("a 404 attachment must fail")
	}
}

func TestImageContextLine(t *testing.T) {
	line := imageContextLine("/home/agent/.local/share/jarvis/chat-images/2026-12-12/42.png", "a red panda", "what breed is this?")
	for _, want := range []string{"/home/agent/.local/share/jarvis/chat-images/2026-12-12/42.png", "a red panda", "what breed is this?"} {
		if !strings.Contains(line, want) {
			t.Errorf("context line missing %q:\n%s", want, line)
		}
	}
	alone := imageContextLine("/x/43.png", "a red panda", "   ")
	if strings.Contains(alone, "The owner says") {
		t.Errorf("an image-only DM must not add an empty 'owner says' line:\n%s", alone)
	}
}
