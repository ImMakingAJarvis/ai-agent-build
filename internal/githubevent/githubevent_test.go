package githubevent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

// The fixtures share one repo and PR unless a case says otherwise.
const (
	testRepo   = "ImMakingAJarvis/ai-agent-build"
	testBranch = "jarvis/plan-plugins-plan-part1-1797287312-t13"
	headSHA    = "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678"
	baseSHA    = "357c56d4e5f60718293a4b5c6d7e8f9012345678"
)

func TestParsePullRequestActions(t *testing.T) {
	cases := []struct {
		fixture string
		action  string
		number  int
		draft   bool
		merged  bool
		fork    bool
		labels  []string
		headSHA string
	}{
		{"pr-opened.json", "opened", 42, false, false, false, nil, "f1e2d3c4b5a69788695a4b3c2d1e0f9a8b7c6d5e"},
		{"pr-synchronize.json", "synchronize", 42, false, false, false, nil, headSHA},
		{"pr-merged.json", "closed", 42, false, true, false, nil, headSHA},
		{"pr-labeled.json", "labeled", 42, false, false, false, []string{"review: sonnet"}, headSHA},
		{"pr-ready-for-review.json", "ready_for_review", 43, false, false, false, nil, "bbbb0000cccc0000dddd0000eeee0000ffff0000"},
		{"pr-fork.json", "opened", 7, false, false, true, nil, "dead0000dead0000dead0000dead0000dead0000"},
	}
	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			pr, err := Parse(KeyPullRequest, readFixture(t, tc.fixture))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if pr.Event != "pull_request" {
				t.Errorf("Event = %q, want pull_request", pr.Event)
			}
			if pr.Action != tc.action {
				t.Errorf("Action = %q, want %q", pr.Action, tc.action)
			}
			if pr.Number != tc.number {
				t.Errorf("Number = %d, want %d", pr.Number, tc.number)
			}
			if pr.Draft != tc.draft {
				t.Errorf("Draft = %v, want %v", pr.Draft, tc.draft)
			}
			if pr.Merged != tc.merged {
				t.Errorf("Merged = %v, want %v", pr.Merged, tc.merged)
			}
			if pr.Fork != tc.fork {
				t.Errorf("Fork = %v, want %v", pr.Fork, tc.fork)
			}
			if len(pr.Labels) != len(tc.labels) {
				t.Fatalf("Labels = %v, want %v", pr.Labels, tc.labels)
			}
			for i, l := range tc.labels {
				if pr.Labels[i] != l {
					t.Errorf("Labels[%d] = %q, want %q", i, pr.Labels[i], l)
				}
			}
			if pr.HeadSHA != tc.headSHA {
				t.Errorf("HeadSHA = %q, want %q", pr.HeadSHA, tc.headSHA)
			}
			// Fields every fixture carries, checked once per case so a
			// fixture that drifts from the others is caught.
			if pr.Repo != testRepo {
				t.Errorf("Repo = %q, want %q", pr.Repo, testRepo)
			}
			if pr.BaseRef != "main" {
				t.Errorf("BaseRef = %q, want main", pr.BaseRef)
			}
			if pr.Title == "" {
				t.Error("Title is empty")
			}
			if pr.URL == "" {
				t.Error("URL is empty")
			}
			if pr.Author == "" {
				t.Error("Author is empty")
			}
			if pr.ReviewState != "" || pr.Reviewer != "" {
				t.Errorf("review fields set on a pull_request event: %q/%q", pr.ReviewState, pr.Reviewer)
			}
		})
	}
}

func TestParseOpenedFields(t *testing.T) {
	pr, err := Parse(KeyPullRequest, readFixture(t, "pr-opened.json"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if pr.HeadRef != testBranch {
		t.Errorf("HeadRef = %q, want %q", pr.HeadRef, testBranch)
	}
	if pr.Author != "ImMakingAJarvis" {
		t.Errorf("Author = %q, want ImMakingAJarvis", pr.Author)
	}
	want := "https://github.com/ImMakingAJarvis/ai-agent-build/pull/42"
	if pr.URL != want {
		t.Errorf("URL = %q, want %q", pr.URL, want)
	}
}

// TestParseMergedSatisfiesSettleFilter pins the three fields review-settle
// filters on (internal/reviewmerge.ShouldSettle reads the same three from
// the raw webhook): action closed, merged true, base main.
func TestParseMergedSatisfiesSettleFilter(t *testing.T) {
	pr, err := Parse(KeyPullRequest, readFixture(t, "pr-merged.json"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !(pr.Action == "closed" && pr.Merged && pr.BaseRef == "main") {
		t.Errorf("merged fixture does not satisfy the settle filter: action=%q merged=%v base=%q",
			pr.Action, pr.Merged, pr.BaseRef)
	}
}

func TestParsePullRequestReview(t *testing.T) {
	pr, err := Parse(KeyPullRequestReview, readFixture(t, "pr-review-submitted.json"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if pr.Event != "pull_request_review" {
		t.Errorf("Event = %q, want pull_request_review", pr.Event)
	}
	if pr.Action != "submitted" {
		t.Errorf("Action = %q, want submitted", pr.Action)
	}
	if pr.ReviewState != "changes_requested" {
		t.Errorf("ReviewState = %q, want changes_requested", pr.ReviewState)
	}
	if pr.Reviewer != "review-sonnet" {
		t.Errorf("Reviewer = %q, want review-sonnet", pr.Reviewer)
	}
	// The PR fields come from the nested pull_request object.
	if pr.Number != 42 || pr.HeadSHA != headSHA || pr.BaseRef != "main" || pr.Repo != testRepo {
		t.Errorf("nested PR fields not parsed: number=%d headSHA=%q baseRef=%q repo=%q",
			pr.Number, pr.HeadSHA, pr.BaseRef, pr.Repo)
	}
}

func TestParseNotPRRoutingKey(t *testing.T) {
	body := readFixture(t, "pr-opened.json")
	for _, key := range []string{"github.push", "github.issues", "github.pull_request.created", "job.coding.done", "", "github"} {
		t.Run(key, func(t *testing.T) {
			pr, err := Parse(key, body)
			if !errors.Is(err, ErrNotPR) {
				t.Fatalf("Parse(%q) err = %v, want ErrNotPR", key, err)
			}
			if !reflect.DeepEqual(pr, PR{}) {
				t.Errorf("Parse(%q) returned a non-zero PR with an error", key)
			}
		})
	}
}

// TestParseNotPRBody: a pull_request routing key whose body is not a PR
// payload (a push event's body) has no pull_request object → ErrNotPR.
func TestParseNotPRBody(t *testing.T) {
	pr, err := Parse(KeyPullRequest, readFixture(t, "push.json"))
	if !errors.Is(err, ErrNotPR) {
		t.Fatalf("Parse err = %v, want ErrNotPR", err)
	}
	if !reflect.DeepEqual(pr, PR{}) {
		t.Errorf("Parse returned a non-zero PR with an error")
	}
}

func TestParseMalformed(t *testing.T) {
	cases := []struct {
		name string
		body []byte
	}{
		{"fixture", readFixture(t, "malformed.json")},
		{"truncated", []byte(`{"action": "opened", "pull_request": {`)},
		{"empty", nil},
		{"not-json", []byte("gateway timeout")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pr, err := Parse(KeyPullRequest, tc.body)
			if err == nil {
				t.Fatalf("Parse(%s) = %#v, want an error", tc.name, pr)
			}
			// A malformed body is ErrNotPR to the caller (skip it) and
			// still wraps the decode error for the log.
			if !errors.Is(err, ErrNotPR) {
				t.Errorf("err = %v, want it to match ErrNotPR", err)
			}
			var syntaxErr *json.SyntaxError
			if !errors.As(err, &syntaxErr) {
				t.Errorf("err = %v, want it to wrap a *json.SyntaxError", err)
			}
			if !reflect.DeepEqual(pr, PR{}) {
				t.Errorf("Parse returned a non-zero PR with an error")
			}
		})
	}
}

// TestParseValidJSONNoPullRequest: well-formed JSON that is not a PR
// payload at all (an empty object) decodes but has no pull_request.
func TestParseEmptyObject(t *testing.T) {
	pr, err := Parse(KeyPullRequest, []byte(`{}`))
	if !errors.Is(err, ErrNotPR) {
		t.Fatalf("Parse err = %v, want ErrNotPR", err)
	}
	if !reflect.DeepEqual(pr, PR{}) {
		t.Errorf("Parse returned a non-zero PR with an error")
	}
}
