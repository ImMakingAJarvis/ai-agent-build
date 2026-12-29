// Package reviewround persists the files exchanged during a PR review round.
package reviewround

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Answer is the coder's response to one review finding. Outcome is fixed or
// rejected.
type Answer struct {
	Finding string `json:"finding"`
	Outcome string `json:"outcome"`
	Text    string `json:"text"`
	At      string `json:"at,omitempty"`
}

// Response is the coder's answers for one review round.
type Response struct {
	PR      int      `json:"pr"`
	Round   int      `json:"round"`
	HeadSHA string   `json:"head_sha"`
	Answers []Answer `json:"answers"`
}

// WriteResponse writes r to response.json in dir, indented by two spaces.
func WriteResponse(dir string, r Response) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "response.json"), append(data, '\n'), 0o644)
}

// ReadResponse reads response.json from dir. Filesystem and JSON errors are
// returned unwrapped so callers can use errors.Is for a missing file.
func ReadResponse(dir string) (Response, error) {
	var r Response
	data, err := os.ReadFile(filepath.Join(dir, "response.json"))
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return Response{}, err
	}
	return r, nil
}

// Add records a normalized answer, replacing an earlier answer for the same
// finding. Outcome must be fixed or rejected.
func (r *Response) Add(a Answer) error {
	a.Finding = strings.TrimSpace(a.Finding)
	a.Outcome = strings.TrimSpace(a.Outcome)
	a.Text = strings.TrimSpace(a.Text)

	if a.Outcome != "fixed" && a.Outcome != "rejected" {
		return fmt.Errorf("reviewround: outcome must be fixed or rejected, got %q", a.Outcome)
	}
	if a.Finding == "" {
		return fmt.Errorf("reviewround: finding is empty")
	}
	if a.At == "" {
		a.At = time.Now().UTC().Format(time.RFC3339)
	}

	for i := range r.Answers {
		if r.Answers[i].Finding == a.Finding {
			r.Answers[i] = a
			return nil
		}
	}
	r.Answers = append(r.Answers, a)
	return nil
}

// Unanswered returns ids in their input order when they have no answer with
// a fixed or rejected outcome.
func (r Response) Unanswered(ids []string) []string {
	answered := make(map[string]bool)
	for _, a := range r.Answers {
		if a.Outcome == "fixed" || a.Outcome == "rejected" {
			answered[a.Finding] = true
		}
	}

	var unanswered []string
	for _, id := range ids {
		if !answered[id] {
			unanswered = append(unanswered, id)
		}
	}
	return unanswered
}
