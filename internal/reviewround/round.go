// Package reviewround keeps the local working record of one PR review round.
// The record lives under the jarvis share directory, not GitHub, because the
// repository is public.
package reviewround

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/reviewverdict"
)

// Dir returns the on-disk directory for one round of a pull request review.
func Dir(share string, pr, round int) string {
	return filepath.Join(share, "review", fmt.Sprintf("pr-%d", pr), fmt.Sprintf("round-%d", round))
}

// Request describes the PR head and the files a reviewer is asked to inspect.
type Request struct {
	PR        int    `json:"pr"`
	Round     int    `json:"round"`
	MaxRounds int    `json:"max_rounds"`
	HeadSHA   string `json:"head_sha"`
	BaseSHA   string `json:"base_sha"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	// CI is the GitHub CI state at head_sha; it is always "success" for a queued PR.
	CI      string   `json:"ci"`
	Files   []string `json:"files"`
	Earlier []int    `json:"earlier_rounds,omitempty"`
}

// WriteRequest writes request.json in dir, creating dir when necessary.
func WriteRequest(dir string, r Request) error {
	return writeJSON(dir, "request.json", r)
}

// ReadRequest reads and decodes request.json from dir.
func ReadRequest(dir string) (Request, error) {
	var r Request
	b, err := os.ReadFile(filepath.Join(dir, "request.json"))
	if err != nil {
		return Request{}, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return Request{}, err
	}
	return r, nil
}

// WriteVerdict writes verdict.json in dir, creating dir when necessary.
func WriteVerdict(dir string, v reviewverdict.Verdict) error {
	return writeJSON(dir, "verdict.json", v)
}

// ReadVerdict reads verdict.json and applies the verdict parser's validation
// and comment ID/severity normalization.
func ReadVerdict(dir string) (reviewverdict.Verdict, error) {
	b, err := os.ReadFile(filepath.Join(dir, "verdict.json"))
	if err != nil {
		return reviewverdict.Verdict{}, err
	}
	return reviewverdict.ParseJSON(b)
}

// WriteProposal writes proposal.patch in dir, creating dir when necessary.
func WriteProposal(dir string, patch []byte) error {
	return writeFile(dir, "proposal.patch", patch)
}

// ReadProposal reads proposal.patch. A missing patch is not an error: it
// returns nil and no error so a round can wait for a proposal to be produced.
func ReadProposal(dir string) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(dir, "proposal.patch"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return b, nil
}

func writeJSON(dir, name string, value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(dir, name, b)
}

// writeFile replaces name atomically: a complete temporary file in dir is
// renamed into place, so a reader sees either the old or new complete contents.
func writeFile(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, name+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename

	n, err := tmp.Write(data)
	if err != nil {
		tmp.Close()
		return err
	}
	if n != len(data) {
		tmp.Close()
		return fmt.Errorf("reviewround: short write to %s", name)
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, filepath.Join(dir, name))
}
