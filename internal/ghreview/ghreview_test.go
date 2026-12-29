package ghreview

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) (Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return Client{Token: "tok", APIBase: srv.URL, Repo: "owner/repo", HTTP: srv.Client()}, srv
}

func TestCommentID(t *testing.T) {
	comment := Comment{Path: "a.go", Line: 3, Body: "x", ID: "F1", Severity: "blocker"}
	raw, err := json.Marshal(comment)
	if err != nil {
		t.Fatalf("marshal comment: %v", err)
	}
	if got := string(raw); !strings.Contains(got, `"id":"F1"`) || !strings.Contains(got, `"severity":"blocker"`) {
		t.Errorf("marshaled comment = %s, want id and severity", got)
	}

	var old Comment
	if err := json.Unmarshal([]byte(`{"path":"a.go","line":3,"body":"x"}`), &old); err != nil {
		t.Fatalf("unmarshal old comment: %v", err)
	}
	if old.ID != "" || old.Severity != "" {
		t.Errorf("old comment ID = %q, Severity = %q, want both empty", old.ID, old.Severity)
	}

	var gotBody string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		gotBody = string(body)
		w.Write([]byte(`{"id": 4242}`))
	})
	_, err = c.PostReview(context.Background(), 7, "sha", "REQUEST_CHANGES", "body", []Comment{comment})
	if err != nil {
		t.Fatalf("PostReview: %v", err)
	}
	if !strings.Contains(gotBody, `"path":"a.go"`) {
		t.Errorf("request body = %s, want path", gotBody)
	}
	if strings.Contains(gotBody, "F1") || strings.Contains(gotBody, "blocker") {
		t.Errorf("request body contains local verdict fields: %s", gotBody)
	}
}

func TestPostReviewSendsExpectedBody(t *testing.T) {
	var gotAuth, gotAccept, gotMethod, gotPath string
	var gotBody map[string]any
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		gotMethod = r.Method
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id": 4242}`))
	})

	comments := []Comment{
		{Path: "internal/x/x.go", Line: 10, Body: "consider naming"},
		{Path: "internal/y/y.go", Line: 3, Body: "nit"},
	}
	id, err := c.PostReview(context.Background(), 7, "abc123", "REQUEST_CHANGES", "please fix", comments)
	if err != nil {
		t.Fatalf("PostReview: %v", err)
	}
	if id != 4242 {
		t.Errorf("id = %d, want 4242", id)
	}
	if gotMethod != http.MethodPost || gotPath != "/repos/owner/repo/pulls/7/reviews" {
		t.Errorf("request = %s %s, want POST /repos/owner/repo/pulls/7/reviews", gotMethod, gotPath)
	}
	if gotAuth != "Bearer tok" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	if gotAccept != "application/vnd.github+json" {
		t.Errorf("Accept = %q", gotAccept)
	}
	if gotBody["commit_id"] != "abc123" {
		t.Errorf("commit_id = %v", gotBody["commit_id"])
	}
	if gotBody["event"] != "REQUEST_CHANGES" {
		t.Errorf("event = %v", gotBody["event"])
	}
	if gotBody["body"] != "please fix" {
		t.Errorf("body = %v", gotBody["body"])
	}
	list, ok := gotBody["comments"].([]any)
	if !ok || len(list) != 2 {
		t.Fatalf("comments = %v", gotBody["comments"])
	}
	first, _ := list[0].(map[string]any)
	if first["side"] != "RIGHT" {
		t.Errorf("comments[0].side = %v, want RIGHT", first["side"])
	}
	if first["path"] != "internal/x/x.go" || first["line"].(float64) != 10 || first["body"] != "consider naming" {
		t.Errorf("comments[0] = %v", first)
	}
}

func TestPostReview422RetriesWithoutComments(t *testing.T) {
	var attempts int
	var secondBody map[string]any
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			http.Error(w, `{"message":"Unprocessable Entity: line is not part of the diff"}`, http.StatusUnprocessableEntity)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&secondBody); err != nil {
			t.Errorf("decode retry body: %v", err)
		}
		w.Write([]byte(`{"id": 99}`))
	})

	comments := []Comment{{Path: "a.go", Line: 12, Body: "fix this"}}
	id, err := c.PostReview(context.Background(), 3, "sha", "COMMENT", "review body", comments)
	if err != nil {
		t.Fatalf("PostReview: %v", err)
	}
	if id != 99 {
		t.Errorf("id = %d, want 99", id)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
	if _, has := secondBody["comments"]; has {
		t.Errorf("retry should have no inline comments, got %v", secondBody["comments"])
	}
	body, _ := secondBody["body"].(string)
	if !strings.Contains(body, "- a.go:12 — fix this") {
		t.Errorf("retry body missing folded comment line: %q", body)
	}
	if !strings.HasPrefix(body, "review body") {
		t.Errorf("retry body should keep the original body first: %q", body)
	}
}

func TestPostReview422WithoutCommentsIsNotRetried(t *testing.T) {
	attempts := 0
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		attempts++
		http.Error(w, `{"message":"boom"}`, http.StatusUnprocessableEntity)
	})
	_, err := c.PostReview(context.Background(), 1, "sha", "COMMENT", "body", nil)
	if err == nil {
		t.Fatal("expected error")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnprocessableEntity {
		t.Errorf("err = %v, want APIError 422", err)
	}
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1", attempts)
	}
}

func TestListOpenPRsMapsForksAndLabels(t *testing.T) {
	var gotPath string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path + "?" + r.URL.RawQuery
		w.Write([]byte(`[
			{"number": 1, "draft": false, "user": {"login": "alice"},
			 "head": {"sha": "aaa", "ref": "feat", "repo": {"full_name": "owner/repo"}},
			 "base": {"repo": {"full_name": "owner/repo"}},
			 "labels": [{"name": "go"}, {"name": "review"}]},
			{"number": 2, "draft": true, "user": {"login": "bob"},
			 "head": {"sha": "bbb", "ref": "fix", "repo": {"full_name": "bob/repo"}},
			 "base": {"repo": {"full_name": "owner/repo"}},
			 "labels": []}
		]`))
	})

	prs, err := c.ListOpenPRs(context.Background())
	if err != nil {
		t.Fatalf("ListOpenPRs: %v", err)
	}
	if gotPath != "/repos/owner/repo/pulls?state=open&per_page=100" {
		t.Errorf("path = %q", gotPath)
	}
	if len(prs) != 2 {
		t.Fatalf("len = %d, want 2", len(prs))
	}
	if prs[0].Number != 1 || prs[0].Draft || prs[0].Author != "alice" || prs[0].HeadSHA != "aaa" || prs[0].HeadRef != "feat" {
		t.Errorf("prs[0] = %+v", prs[0])
	}
	if prs[0].Fork {
		t.Errorf("prs[0] should not be a fork")
	}
	if strings.Join(prs[0].Labels, ",") != "go,review" {
		t.Errorf("prs[0].Labels = %v", prs[0].Labels)
	}
	if !prs[1].Fork {
		t.Errorf("prs[1] should be a fork (bob/repo != owner/repo)")
	}
	if !prs[1].Draft || prs[1].Author != "bob" {
		t.Errorf("prs[1] = %+v", prs[1])
	}
}

func TestListReviewsMapsFields(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/owner/repo/pulls/5/reviews" || r.URL.RawQuery != "per_page=100" {
			t.Errorf("unexpected request %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		w.Write([]byte(`[
			{"id": 11, "user": {"login": "carol"}, "state": "APPROVED", "commit_id": "sha1"},
			{"id": 12, "user": {"login": "dave"}, "state": "CHANGES_REQUESTED", "commit_id": "sha2"}
		]`))
	})

	reviews, err := c.ListReviews(context.Background(), 5)
	if err != nil {
		t.Fatalf("ListReviews: %v", err)
	}
	if len(reviews) != 2 {
		t.Fatalf("len = %d, want 2", len(reviews))
	}
	if reviews[0] != (Review{ID: 11, User: "carol", State: "APPROVED", CommitID: "sha1"}) {
		t.Errorf("reviews[0] = %+v", reviews[0])
	}
	if reviews[1] != (Review{ID: 12, User: "dave", State: "CHANGES_REQUESTED", CommitID: "sha2"}) {
		t.Errorf("reviews[1] = %+v", reviews[1])
	}
}
