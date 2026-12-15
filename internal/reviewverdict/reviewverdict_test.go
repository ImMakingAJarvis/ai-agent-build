package reviewverdict

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestParseGoodBlock(t *testing.T) {
	out := "Here is my review.\n\n" +
		"```review-verdict\n" +
		`{"verdict": "approve", "summary": "Looks good overall.",` +
		` "comments": [{"path": "internal/x/y.go", "line": 42, "body": "nit"}]}` +
		"\n```\n"
	v, err := Parse(out)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if v.Verdict != Approve || v.Event() != "APPROVE" {
		t.Errorf("verdict/event = %q/%q", v.Verdict, v.Event())
	}
	if v.Summary != "Looks good overall." {
		t.Errorf("summary = %q", v.Summary)
	}
	if len(v.Comments) != 1 || v.Comments[0].Path != "internal/x/y.go" || v.Comments[0].Line != 42 {
		t.Errorf("comments = %+v", v.Comments)
	}
}

func TestParseLastBlockWins(t *testing.T) {
	out := "```review-verdict\n" +
		`{"verdict": "approve", "summary": "first"}` + "\n```\n" +
		"thinking more...\n" +
		"```review-verdict\n" +
		`{"verdict": "changes_requested", "summary": "second"}` + "\n```\n"
	v, err := Parse(out)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if v.Verdict != ChangesRequested || v.Event() != "REQUEST_CHANGES" {
		t.Errorf("got %q/%q, want changes_requested/REQUEST_CHANGES (last block)", v.Verdict, v.Event())
	}
	if v.Summary != "second" {
		t.Errorf("summary = %q", v.Summary)
	}
}

func TestParseErrors(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want error
	}{
		{"no block", "LGTM, nothing to fix.", ErrNoBlock},
		{"bad json", "```review-verdict\nnot json\n```", nil},
		{"bad verdict", "```review-verdict\n{\"verdict\": \"lgtm\", \"summary\": \"x\"}\n```", ErrBadVerdict},
		{"missing verdict", "```review-verdict\n{\"summary\": \"x\"}\n```", ErrBadVerdict},
		{"empty summary", "```review-verdict\n{\"verdict\": \"comment\"}\n```", ErrEmptySummary},
		{"whitespace summary", "```review-verdict\n{\"verdict\": \"comment\", \"summary\": \"   \"}\n```", ErrEmptySummary},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(tc.out)
			if err == nil {
				t.Fatalf("Parse(%q) = nil error", tc.out)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestParseCapsComments(t *testing.T) {
	comps := make([]string, 25)
	for i := range comps {
		comps[i] = fmt.Sprintf(`{"path": "f%d.go", "line": %d, "body": "c"}`, i, i+1)
	}
	out := "```review-verdict\n{\"verdict\": \"comment\", \"summary\": \"s\", " +
		`"comments": [` + strings.Join(comps, ",") + "]}\n```"
	v, err := Parse(out)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(v.Comments) != maxComments {
		t.Fatalf("kept %d comments, want %d", len(v.Comments), maxComments)
	}
	if v.Comments[0].Path != "f0.go" || v.Comments[19].Path != "f19.go" {
		t.Errorf("kept wrong comments: first=%q last=%q", v.Comments[0].Path, v.Comments[19].Path)
	}
}

func TestParseDropsInvalidComments(t *testing.T) {
	out := "```review-verdict\n{\"verdict\": \"changes_requested\", \"summary\": \"s\", " +
		`"comments": [` +
		`{"path": "", "line": 1, "body": "x"},` + // empty path
		`{"path": "a.go", "line": 0, "body": "x"},` + // line < 1
		`{"path": "a.go", "line": -3, "body": "x"},` +
		`{"path": "a.go", "line": 5, "body": ""},` + // empty body
		`{"path": "b.go", "line": 7, "body": "good one"}` +
		"]}\n```"
	v, err := Parse(out)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(v.Comments) != 1 || v.Comments[0].Path != "b.go" || v.Comments[0].Line != 7 {
		t.Errorf("comments = %+v, want only b.go:7", v.Comments)
	}
}

func TestEventMapping(t *testing.T) {
	cases := map[string]string{
		Approve:          "APPROVE",
		ChangesRequested: "REQUEST_CHANGES",
		Comment:          "COMMENT",
	}
	for in, want := range cases {
		if got := (Verdict{Verdict: in}).Event(); got != want {
			t.Errorf("Event(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestInstructionsMentionsRules(t *testing.T) {
	for _, want := range []string{"review-verdict", "approve", "changes_requested", "not style"} {
		if !strings.Contains(Instructions, want) {
			t.Errorf("Instructions missing %q", want)
		}
	}
}
