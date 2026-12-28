package ghreview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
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

func TestCIState(t *testing.T) {
	tests := []struct {
		name     string
		sha      string
		response string
		want     string
	}{
		{name: "success", sha: "abc123", response: `{"state":"success"}`, want: "success"},
		{name: "failure", sha: "def456", response: `{"state":"failure"}`, want: "failure"},
		{name: "empty means pending", sha: "ghi789", response: `{}`, want: "pending"},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			var gotPath string
			c := newPRTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				w.Write([]byte(tt.response))
			})

			got, err := c.CIState(context.Background(), tt.sha)
			if err != nil {
				t.Fatalf("CIState: %v", err)
			}
			if got != tt.want {
				t.Errorf("state = %q, want %q", got, tt.want)
			}
			wantPath := "/repos/o/r/commits/" + tt.sha + "/status"
			if gotPath != wantPath {
				t.Errorf("path = %q, want %q", gotPath, wantPath)
			}
		})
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
