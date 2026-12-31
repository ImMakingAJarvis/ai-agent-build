package ghreview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func newPRTestClient(t *testing.T, handler http.HandlerFunc) Client {
	t.Helper()
	c, _ := newTestClient(t, handler)
	c.Repo = "o/r"
	return c
}

func TestPRFiles(t *testing.T) {
	var gotPath, gotQuery string
	c := newPRTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.Write([]byte(`[{"filename":"a.go"},{"filename":"b.go"}]`))
	})

	files, err := c.PRFiles(context.Background(), 7)
	if err != nil {
		t.Fatalf("PRFiles: %v", err)
	}
	if gotPath != "/repos/o/r/pulls/7/files" || gotQuery != "per_page=100" {
		t.Errorf("request = %s?%s, want /repos/o/r/pulls/7/files?per_page=100", gotPath, gotQuery)
	}
	want := []string{"a.go", "b.go"}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("files = %v, want %v", files, want)
	}
}

func TestCompare(t *testing.T) {
	var gotPath, gotQuery string
	c := newPRTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"files":[{"filename":"a.go","status":"modified","patch":"@@ -1 +1 @@\n-old\n+new"},{"filename":"b.go","status":"modified"}]}`))
	})

	files, err := c.Compare(context.Background(), "base123", "head456")
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if gotPath != "/repos/o/r/compare/base123...head456" || gotQuery != "per_page=100" {
		t.Errorf("request = %s?%s, want /repos/o/r/compare/base123...head456?per_page=100", gotPath, gotQuery)
	}
	if len(files) != 2 {
		t.Fatalf("len = %d, want 2", len(files))
	}
	if files[0].Filename != "a.go" || files[0].Status != "modified" || files[0].Patch != "@@ -1 +1 @@\n-old\n+new" {
		t.Errorf("files[0] = %+v", files[0])
	}
	if files[1].Filename != "b.go" || files[1].Patch != "" {
		t.Errorf("files[1] = %+v", files[1])
	}

	text := DiffText(files)
	if !strings.Contains(text, "diff --git a/a.go b/a.go") {
		t.Errorf("diff header missing: %q", text)
	}
	if !strings.Contains(text, files[0].Patch) {
		t.Errorf("patch text missing: %q", text)
	}
	if !strings.Contains(text, "(no patch: binary or too large)") {
		t.Errorf("missing no-patch marker: %q", text)
	}
	if DiffText(nil) != "" {
		t.Errorf("DiffText(nil) = %q, want empty", DiffText(nil))
	}
}

func TestCIState(t *testing.T) {
	const noStatus = `{"state":"pending","total_count":0}`
	tests := []struct {
		name   string
		status string
		checks string
		want   string
	}{
		{"green checks without statuses", noStatus, `{"total_count":2,"check_runs":[{"status":"completed","conclusion":"success"},{"status":"completed","conclusion":"skipped"}]}`, "success"},
		{"green status without checks", `{"state":"success","total_count":1}`, `{}`, "success"},
		{"failed check", noStatus, `{"total_count":2,"check_runs":[{"status":"completed","conclusion":"success"},{"status":"completed","conclusion":"failure"}]}`, "failure"},
		{"cancelled check", noStatus, `{"total_count":1,"check_runs":[{"status":"completed","conclusion":"cancelled"}]}`, "failure"},
		{"running check", noStatus, `{"total_count":2,"check_runs":[{"status":"completed","conclusion":"success"},{"status":"in_progress"}]}`, "pending"},
		{"failed status", `{"state":"failure","total_count":1}`, `{"total_count":1,"check_runs":[{"status":"completed","conclusion":"success"}]}`, "failure"},
		{"pending status", `{"state":"pending","total_count":1}`, `{"total_count":1,"check_runs":[{"status":"completed","conclusion":"success"}]}`, "pending"},
		{"only skipped checks", noStatus, `{"total_count":1,"check_runs":[{"status":"completed","conclusion":"skipped"}]}`, "pending"},
		{"nothing reported", `{}`, `{}`, "pending"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newPRTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/o/r/commits/abc123/status":
					w.Write([]byte(tt.status))
				case "/repos/o/r/commits/abc123/check-runs":
					w.Write([]byte(tt.checks))
				default:
					t.Errorf("unexpected path %q", r.URL.Path)
				}
			})
			got, err := c.CIState(context.Background(), "abc123")
			if err != nil {
				t.Fatalf("CIState: %v", err)
			}
			if got != tt.want {
				t.Errorf("state = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCIStateReadsEveryPage(t *testing.T) {
	c := newPRTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/o/r/commits/abc123/status":
			w.Write([]byte(`{}`))
		case r.URL.Query().Get("page") == "1":
			w.Write([]byte(`{"total_count":2,"check_runs":[{"status":"completed","conclusion":"success"}]}`))
		default:
			w.Write([]byte(`{"total_count":2,"check_runs":[{"status":"completed","conclusion":"failure"}]}`))
		}
	})
	if got, err := c.CIState(context.Background(), "abc123"); err != nil || got != "failure" {
		t.Errorf("CIState = %q, %v, want failure", got, err)
	}
}

func TestMergeCall(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody map[string]string
	c := newPRTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		w.Write([]byte(`{}`))
	})

	if err := c.Merge(context.Background(), 7, "abc123", "squash"); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if gotMethod != http.MethodPut || gotPath != "/repos/o/r/pulls/7/merge" {
		t.Errorf("request = %s %s, want PUT /repos/o/r/pulls/7/merge", gotMethod, gotPath)
	}
	if gotBody["sha"] != "abc123" || gotBody["merge_method"] != "squash" {
		t.Errorf("body = %v, want sha abc123 and merge_method squash", gotBody)
	}

	c405 := newPRTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Method Not Allowed"}`, http.StatusMethodNotAllowed)
	})
	err := c405.Merge(context.Background(), 7, "abc123", "squash")
	if err == nil {
		t.Fatal("expected error for 405")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusMethodNotAllowed {
		t.Errorf("err = %v, want APIError 405", err)
	}
}

func TestTarball(t *testing.T) {
	var gotPath string
	c := newPRTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Write([]byte("abc"))
	})

	var buf bytes.Buffer
	if err := c.Tarball(context.Background(), "main", &buf); err != nil {
		t.Fatalf("Tarball: %v", err)
	}
	if gotPath != "/repos/o/r/tarball/main" {
		t.Errorf("path = %q, want /repos/o/r/tarball/main", gotPath)
	}
	if buf.String() != "abc" {
		t.Errorf("tarball = %q, want %q", buf.String(), "abc")
	}
}

func TestMergeable(t *testing.T) {
	tests := []struct {
		name     string
		response string
		want     bool
	}{
		{name: "true", response: `{"mergeable":true}`, want: true},
		{name: "false", response: `{"mergeable":false}`, want: false},
		{name: "null while computing", response: `{}`, want: false},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			var gotPath string
			c := newPRTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				w.Write([]byte(tt.response))
			})

			got, err := c.Mergeable(context.Background(), 7)
			if err != nil {
				t.Fatalf("Mergeable: %v", err)
			}
			if got != tt.want {
				t.Errorf("mergeable = %v, want %v", got, tt.want)
			}
			if gotPath != "/repos/o/r/pulls/7" {
				t.Errorf("path = %q, want /repos/o/r/pulls/7", gotPath)
			}
		})
	}
}
