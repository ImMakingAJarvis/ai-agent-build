package reviewverdict

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghreview"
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

func TestParseJSON(t *testing.T) {
	raw := []byte(`{"verdict":"changes_requested","summary":"needs work","comments":[
		{"path":"a.go","line":1,"body":"first","severity":""},
		{"path":"b.go","line":2,"body":"second","severity":"blocker","id":"F2"},
		{"path":"c.go","line":3,"body":"third"}
	]}`)
	v, err := ParseJSON(raw)
	if err != nil {
		t.Fatalf("ParseJSON: %v", err)
	}
	if len(v.Comments) != 3 {
		t.Fatalf("got %d comments, want 3", len(v.Comments))
	}
	wantIDs := []string{"F1", "F2", "F3"}
	wantSeverities := []string{SeverityMinor, SeverityBlocker, SeverityMinor}
	for i, c := range v.Comments {
		if c.ID != wantIDs[i] || c.Severity != wantSeverities[i] {
			t.Errorf("comment %d id/severity = %q/%q, want %q/%q", i, c.ID, c.Severity, wantIDs[i], wantSeverities[i])
		}
	}
	blockers := v.Blockers()
	if len(blockers) != 1 || blockers[0].ID != "F2" {
		t.Errorf("blockers = %+v, want only F2", blockers)
	}

	_, err = ParseJSON([]byte(`{"verdict":"comment","summary":"s","comments":[{"path":"a.go","line":1,"body":"x","severity":"major"}]}`))
	if !errors.Is(err, ErrBadSeverity) {
		t.Errorf("invalid severity error = %v, want ErrBadSeverity", err)
	}

	v, err = ParseJSON([]byte(`{"verdict":"approve","summary":"ok"}`))
	if err != nil {
		t.Fatalf("ParseJSON without comments: %v", err)
	}
	if len(v.Comments) != 0 {
		t.Errorf("comments = %+v, want none", v.Comments)
	}
}

func TestParseNormalizesDuplicateIDs(t *testing.T) {
	raw := []byte(`{"verdict":"changes_requested","summary":"needs work","comments":[
		{"path":"a.go","line":1,"body":"first","id":"F2","severity":"blocker"},
		{"path":"b.go","line":2,"body":"second"},
		{"path":"c.go","line":3,"body":"third","id":"F2"},
		{"path":"d.go","line":4,"body":"fourth","id":"F1"}
	]}`)
	tests := []struct {
		name  string
		parse func() (Verdict, error)
	}{
		{
			name: "Parse",
			parse: func() (Verdict, error) {
				return Parse("```review-verdict\n" + string(raw) + "\n```")
			},
		},
		{
			name: "ParseJSON",
			parse: func() (Verdict, error) {
				return ParseJSON(raw)
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v, err := tc.parse()
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			wantIDs := []string{"F1", "F2", "F3", "F4"}
			if len(v.Comments) != len(wantIDs) {
				t.Fatalf("got %d comments, want %d", len(v.Comments), len(wantIDs))
			}
			for i, c := range v.Comments {
				if c.ID != wantIDs[i] {
					t.Errorf("comment %d id = %q, want %q", i, c.ID, wantIDs[i])
				}
			}
			blockers := v.Blockers()
			if len(blockers) != 1 || blockers[0].ID != "F1" {
				t.Errorf("blockers = %+v, want only F1", blockers)
			}
			if got := v.Effective(); got != ChangesRequested {
				t.Errorf("Effective = %q, want %q", got, ChangesRequested)
			}
		})
	}
}

func TestEffective(t *testing.T) {
	tests := []struct {
		name    string
		verdict Verdict
		want    string
	}{
		{
			name: "minor only",
			verdict: Verdict{
				Verdict:  ChangesRequested,
				Comments: []ghreview.Comment{{Severity: SeverityMinor}},
			},
			want: Comment,
		},
		{
			name: "blocker",
			verdict: Verdict{
				Verdict:  ChangesRequested,
				Comments: []ghreview.Comment{{Severity: SeverityBlocker}},
			},
			want: ChangesRequested,
		},
		{
			name:    "approve",
			verdict: Verdict{Verdict: Approve},
			want:    Approve,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.verdict.Effective(); got != tc.want {
				t.Errorf("Effective = %q, want %q", got, tc.want)
			}
		})
	}

	out := "```review-verdict\n" +
		`{"verdict":"changes_requested","summary":"old","comments":[` +
		`{"path":"a.go","line":1,"body":"first"},` +
		`{"path":"b.go","line":2,"body":"second"}]}` + "\n```"
	v, err := Parse(out)
	if err != nil {
		t.Fatalf("Parse old block: %v", err)
	}
	if len(v.Comments) != 2 {
		t.Fatalf("got %d comments, want 2", len(v.Comments))
	}
	for i, c := range v.Comments {
		wantID := fmt.Sprintf("F%d", i+1)
		if c.ID != wantID || c.Severity != SeverityMinor {
			t.Errorf("comment %d id/severity = %q/%q, want %q/%q", i, c.ID, c.Severity, wantID, SeverityMinor)
		}
	}
	if got := v.Effective(); got != Comment {
		t.Errorf("old block Effective = %q, want %q", got, Comment)
	}
}
