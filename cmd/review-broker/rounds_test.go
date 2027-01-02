package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghreview"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewround"
)

type roundsFakeFetcher struct {
	files   []string
	ci      string
	tarball []byte
	changes map[string][]ghreview.FileDiff
}

func (f *roundsFakeFetcher) PRFiles(context.Context, int) ([]string, error) {
	return f.files, nil
}

func (f *roundsFakeFetcher) CIState(context.Context, string) (string, error) {
	return f.ci, nil
}

func (f *roundsFakeFetcher) Tarball(_ context.Context, _ string, w io.Writer) error {
	_, err := w.Write(f.tarball)
	return err
}

func (f *roundsFakeFetcher) Compare(_ context.Context, base, head string) ([]ghreview.FileDiff, error) {
	return f.changes[base+"..."+head], nil
}

func roundsTarGz(t *testing.T, name, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	data := []byte(body)
	if err := tw.WriteHeader(&tar.Header{
		Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatalf("write tar header: %v", err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatalf("write tar body: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

func roundsWriteFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create parent: %v", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func roundsAssertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("%s exists or could not be checked: %v", path, err)
	}
}

func TestRoundsPrepare(t *testing.T) {
	share, ioDir := t.TempDir(), t.TempDir()
	fetcher := &roundsFakeFetcher{
		files:   []string{"a.go"},
		ci:      "success",
		tarball: roundsTarGz(t, "owner-repo-sha/a.go", "package a"),
		changes: map[string][]ghreview.FileDiff{
			"base...sha2": {{Filename: "a.go", Status: "modified", Patch: "@@ -1 +1 @@\n"}},
		},
	}
	rounds := Rounds{Share: share, IO: ioDir}
	req, err := rounds.Prepare(context.Background(), fetcher, RoundInput{
		PR: 9, Round: 1, MaxRounds: 3, HeadSHA: "sha2", BaseSHA: "base",
		Title: "Review this", Body: "PR body",
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if req.HeadSHA != "sha2" || req.CI != "success" || !reflect.DeepEqual(req.Files, []string{"a.go"}) {
		t.Errorf("request = %+v, want head sha2, CI success and files [a.go]", req)
	}

	requestDir := reviewround.Dir(share, 9, 1)
	got, err := reviewround.ReadRequest(requestDir)
	if err != nil {
		t.Fatalf("read request: %v", err)
	}
	if got.HeadSHA != "sha2" || got.CI != "success" || !reflect.DeepEqual(got.Files, []string{"a.go"}) {
		t.Errorf("request.json = %+v, want head sha2, CI success and files [a.go]", got)
	}

	inbox := filepath.Join(ioDir, "pr-9-r1")
	data, err := os.ReadFile(filepath.Join(inbox, "tree", "a.go"))
	if err != nil {
		t.Fatalf("read tree/a.go: %v", err)
	}
	if string(data) != "package a" {
		t.Errorf("tree/a.go = %q, want package a", data)
	}
	data, err = os.ReadFile(filepath.Join(inbox, "change.patch"))
	if err != nil {
		t.Fatalf("read change.patch: %v", err)
	}
	if !strings.Contains(string(data), "diff --git a/a.go b/a.go") {
		t.Errorf("change.patch = %q, want git diff header", data)
	}
	if _, err := os.Stat(filepath.Join(inbox, "request.json")); err != nil {
		t.Errorf("inbox request.json: %v", err)
	}
	roundsAssertMissing(t, filepath.Join(inbox, "since.patch"))
}

func TestRoundsPrepareRound2(t *testing.T) {
	share, ioDir := t.TempDir(), t.TempDir()
	previousDir := reviewround.Dir(share, 9, 1)
	if err := reviewround.WriteRequest(previousDir, reviewround.Request{
		PR: 9, Round: 1, MaxRounds: 3, HeadSHA: "sha1", BaseSHA: "base",
	}); err != nil {
		t.Fatalf("write previous request: %v", err)
	}
	verdict := []byte(`{"verdict":"approve","summary":"Looks good.","comments":[]}`)
	roundsWriteFile(t, filepath.Join(previousDir, "verdict.json"), verdict)

	fetcher := &roundsFakeFetcher{
		files:   []string{"a.go"},
		ci:      "success",
		tarball: roundsTarGz(t, "owner-repo-sha/a.go", "package a"),
		changes: map[string][]ghreview.FileDiff{
			"base...sha2": {{Filename: "a.go", Status: "modified", Patch: "change"}},
			"sha1...sha2": {{Filename: "a.go", Status: "modified", Patch: "since"}},
		},
	}
	rounds := Rounds{Share: share, IO: ioDir}
	req, err := rounds.Prepare(context.Background(), fetcher, RoundInput{
		PR: 9, Round: 2, MaxRounds: 3, HeadSHA: "sha2", BaseSHA: "base",
	})
	if err != nil {
		t.Fatalf("Prepare round 2: %v", err)
	}
	if !reflect.DeepEqual(req.Earlier, []int{1}) {
		t.Errorf("Earlier = %v, want [1]", req.Earlier)
	}

	inbox := filepath.Join(ioDir, "pr-9-r2")
	data, err := os.ReadFile(filepath.Join(inbox, "since.patch"))
	if err != nil {
		t.Fatalf("read since.patch: %v", err)
	}
	if !strings.Contains(string(data), "diff --git a/a.go b/a.go") || !strings.Contains(string(data), "since") {
		t.Errorf("since.patch = %q, want comparison patch", data)
	}
	data, err = os.ReadFile(filepath.Join(inbox, "round-1", "verdict.json"))
	if err != nil {
		t.Fatalf("read earlier verdict: %v", err)
	}
	if !bytes.Equal(data, verdict) {
		t.Errorf("earlier verdict = %q, want %q", data, verdict)
	}
	got, err := reviewround.ReadRequest(inbox)
	if err != nil {
		t.Fatalf("read inbox request: %v", err)
	}
	if !reflect.DeepEqual(got.Earlier, []int{1}) {
		t.Errorf("inbox Earlier = %v, want [1]", got.Earlier)
	}
}

func TestRoundsPrepareRedCI(t *testing.T) {
	share, ioDir := t.TempDir(), t.TempDir()
	fetcher := &roundsFakeFetcher{files: []string{"a.go"}, ci: "pending"}
	rounds := Rounds{Share: share, IO: ioDir}
	_, err := rounds.Prepare(context.Background(), fetcher, RoundInput{
		PR: 9, Round: 1, HeadSHA: "sha-red", BaseSHA: "base",
	})
	if err == nil {
		t.Fatal("Prepare returned no error for pending CI")
	}
	if !strings.Contains(err.Error(), "sha-red") || !strings.Contains(err.Error(), "pending") {
		t.Errorf("error = %q, want SHA and pending state", err)
	}
	roundsAssertMissing(t, filepath.Join(ioDir, "pr-9-r1"))
}

func TestRoundsCollect(t *testing.T) {
	share, ioDir := t.TempDir(), t.TempDir()
	fetcher := &roundsFakeFetcher{
		files:   []string{"a.go"},
		ci:      "success",
		tarball: roundsTarGz(t, "owner-repo-sha/a.go", "package a"),
		changes: map[string][]ghreview.FileDiff{
			"base...sha2": {{Filename: "a.go", Status: "modified", Patch: "change"}},
		},
	}
	rounds := Rounds{Share: share, IO: ioDir}
	if _, err := rounds.Prepare(context.Background(), fetcher, RoundInput{
		PR: 9, Round: 1, HeadSHA: "sha2", BaseSHA: "base",
	}); err != nil {
		t.Fatalf("Prepare: %v", err)
	}

	outbox := filepath.Join(ioDir, "outbox", "pr-9-r1")
	roundsWriteFile(t, filepath.Join(outbox, "verdict.json"), []byte(`{"verdict":"approve","summary":"Looks good.","comments":[]}`))
	roundsWriteFile(t, filepath.Join(outbox, "files", "a.go"), []byte("package a // fixed"))
	out, err := rounds.Collect(9, 1, []string{"a.go"})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(out.Files) != 1 || string(out.Files["a.go"]) != "package a // fixed" {
		t.Errorf("outbox files = %+v, want fixed a.go", out.Files)
	}
	if out.Verdict.Verdict != "approve" {
		t.Errorf("verdict = %q, want approve", out.Verdict.Verdict)
	}

	verdict, err := reviewround.ReadVerdict(reviewround.Dir(share, 9, 1))
	if err != nil {
		t.Fatalf("read saved verdict: %v", err)
	}
	if verdict.Verdict != "approve" {
		t.Errorf("saved verdict = %q, want approve", verdict.Verdict)
	}
	patch, err := reviewround.ReadProposal(reviewround.Dir(share, 9, 1))
	if err != nil {
		t.Fatalf("read proposal: %v", err)
	}
	if !strings.Contains(string(patch), "=== a.go") || !strings.Contains(string(patch), "package a // fixed") {
		t.Errorf("proposal.patch = %q, want file marker and new content", patch)
	}
	roundsAssertMissing(t, filepath.Join(ioDir, "pr-9-r1"))
	roundsAssertMissing(t, outbox)
}
