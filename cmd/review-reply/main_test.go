package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewround"
)

func TestReply(t *testing.T) {
	share := t.TempDir()
	dir := reviewround.Dir(share, 9, 2)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir round: %v", err)
	}
	verdict := `{"verdict":"changes_requested","summary":"Please fix the findings.","comments":[{"path":"main.go","line":10,"body":"first finding","id":"F1"},{"path":"main.go","line":20,"body":"second finding","id":"F2"}]}`
	request := `{"pr":9,"round":2,"head_sha":"sha2"}`
	if err := os.WriteFile(filepath.Join(dir, "verdict.json"), []byte(verdict), 0o644); err != nil {
		t.Fatalf("write verdict: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "request.json"), []byte(request), 0o644); err != nil {
		t.Fatalf("write request: %v", err)
	}

	if err := run([]string{"9", "--finding", "F1", "--fixed", "removed the nil deref"}, share, io.Discard); err != nil {
		t.Fatalf("fixed answer: %v", err)
	}
	resp, err := reviewround.ReadResponse(dir)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if resp.PR != 9 || resp.Round != 2 || resp.HeadSHA != "sha2" {
		t.Errorf("response metadata = PR %d round %d sha %q", resp.PR, resp.Round, resp.HeadSHA)
	}
	if len(resp.Answers) != 1 {
		t.Fatalf("answers = %d, want 1", len(resp.Answers))
	}
	answer := resp.Answers[0]
	if answer.Finding != "F1" || answer.Outcome != "fixed" || answer.Text != "removed the nil deref" {
		t.Errorf("first answer = %+v", answer)
	}

	if err := run([]string{"9", "--finding", "F2", "--rejected", "the check is already there"}, share, io.Discard); err != nil {
		t.Fatalf("rejected answer: %v", err)
	}
	resp, err = reviewround.ReadResponse(dir)
	if err != nil {
		t.Fatalf("read response after rejection: %v", err)
	}
	if len(resp.Answers) != 2 {
		t.Fatalf("answers = %d, want 2", len(resp.Answers))
	}
	answer = resp.Answers[1]
	if answer.Finding != "F2" || answer.Outcome != "rejected" || answer.Text != "the check is already there" {
		t.Errorf("second answer = %+v", answer)
	}

	tests := []struct {
		name string
		args []string
		want string
	}{
		{"unknown finding", []string{"9", "--finding", "F9", "--fixed", "x"}, "review-reply: no finding F9 in round 2"},
		{"both outcomes", []string{"9", "--finding", "F1", "--fixed", "x", "--rejected", "y"}, "review-reply: give exactly one of --fixed or --rejected"},
		{"neither outcome", []string{"9", "--finding", "F1"}, "review-reply: give exactly one of --fixed or --rejected"},
		{"empty finding", []string{"9", "--fixed", "x"}, "review-reply: --finding is required"},
		{"PR without rounds", []string{"8", "--finding", "F1", "--fixed", "x"}, "review-reply: no round for PR 8"},
		{"explicit missing round", []string{"9", "--finding", "F1", "--fixed", "x", "--round", "1"}, "review-reply: no round for PR 9"},
		{"missing PR", nil, usage},
		{"invalid PR", []string{"nine", "--finding", "F1", "--fixed", "x"}, usage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := run(tt.args, share, io.Discard)
			if err == nil || err.Error() != tt.want {
				t.Errorf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestReplyNewestRound(t *testing.T) {
	share := t.TempDir()
	writeRound := func(round int, headSHA string) {
		t.Helper()
		dir := reviewround.Dir(share, 9, round)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir round %d: %v", round, err)
		}
		verdict := `{"verdict":"changes_requested","summary":"Please fix the findings.","comments":[{"path":"main.go","line":10,"body":"first finding","id":"F1"}]}`
		request := fmt.Sprintf(`{"pr":9,"round":%d,"head_sha":%q}`, round, headSHA)
		if err := os.WriteFile(filepath.Join(dir, "verdict.json"), []byte(verdict), 0o644); err != nil {
			t.Fatalf("write verdict for round %d: %v", round, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "request.json"), []byte(request), 0o644); err != nil {
			t.Fatalf("write request for round %d: %v", round, err)
		}
	}
	writeRound(2, "sha2")
	writeRound(10, "sha10")

	prDir := filepath.Join(share, "review", "pr-9")
	for _, name := range []string{"round-notes", "round-99-draft", "round-11-backup"} {
		if err := os.MkdirAll(filepath.Join(prDir, name), 0o755); err != nil {
			t.Fatalf("mkdir unrelated directory %s: %v", name, err)
		}
	}
	if err := os.WriteFile(filepath.Join(prDir, "round-100"), []byte("not a round"), 0o644); err != nil {
		t.Fatalf("write unrelated file: %v", err)
	}

	if err := run([]string{"9", "--finding", "F1", "--fixed", "removed the nil deref", "--round", "0"}, share, io.Discard); err != nil {
		t.Fatalf("newest-round answer: %v", err)
	}
	resp, err := reviewround.ReadResponse(reviewround.Dir(share, 9, 10))
	if err != nil {
		t.Fatalf("read newest response: %v", err)
	}
	if resp.PR != 9 || resp.Round != 10 || resp.HeadSHA != "sha10" {
		t.Errorf("response metadata = PR %d round %d sha %q", resp.PR, resp.Round, resp.HeadSHA)
	}
	if len(resp.Answers) != 1 {
		t.Fatalf("answers = %d, want 1", len(resp.Answers))
	}
	answer := resp.Answers[0]
	if answer.Finding != "F1" || answer.Outcome != "fixed" || answer.Text != "removed the nil deref" {
		t.Errorf("answer = %+v", answer)
	}
	if _, err := reviewround.ReadResponse(reviewround.Dir(share, 9, 2)); !os.IsNotExist(err) {
		t.Errorf("older round response read error = %v, want not exist", err)
	}
}
