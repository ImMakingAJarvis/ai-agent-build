// Package reviewverdict parses the verdict block a PR reviewer ends its
// answer with (plan RVB, card rvb-3). The block is a fenced code block
// tagged review-verdict holding a JSON object:
//
//	```review-verdict
//	{"verdict": "approve" | "changes_requested" | "comment",
//	 "summary": "2-6 sentences for the PR author",
//	 "comments": [{"path": "internal/x/y.go", "line": 42, "body": "..."}]}
//	```
package reviewverdict

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/ghreview"
)

// The three verdicts a reviewer may give.
const (
	Approve          = "approve"
	ChangesRequested = "changes_requested"
	Comment          = "comment"
	SeverityBlocker  = "blocker"
	SeverityMinor    = "minor"
	maxComments      = 20
	fenceTag         = "```review-verdict"
	Instructions     = "End your answer with a fenced block tagged review-verdict " +
		"containing a JSON object with exactly these fields:\n" +
		"verdict: one of \"approve\", \"changes_requested\", \"comment\"; " +
		"summary: 2-6 sentences for the PR author; " +
		"comments: an array of {\"path\": \"file/relative/to/repo.go\", " +
		"\"line\": <diff line number>, \"body\": \"what is wrong and how to fix it\"}. " +
		"Example:\n" +
		"```review-verdict\n" +
		"{\"verdict\": \"changes_requested\", \"summary\": \"...\", " +
		"\"comments\": [{\"path\": \"internal/x/y.go\", \"line\": 42, " +
		"\"body\": \"...\"}]}\n" +
		"```\n" +
		"If there is nothing to fix, use approve. Use changes_requested only " +
		"for real defects or a broken acceptance check, not style."
)

// Verdict is a parsed reviewer answer: the verdict itself, a summary for
// the PR author, and inline comments on the diff.
type Verdict struct {
	Verdict  string             `json:"verdict"`
	Summary  string             `json:"summary"`
	Comments []ghreview.Comment `json:"comments"`
}

// Errors from Parse.
var (
	// ErrNoBlock means the output contains no ```review-verdict fence.
	ErrNoBlock = errors.New("reviewverdict: no review-verdict block in output")
	// ErrBadVerdict means the verdict field is not one of the three.
	ErrBadVerdict = errors.New("reviewverdict: verdict not one of approve, changes_requested, comment")
	// ErrEmptySummary means the summary field is empty.
	ErrEmptySummary = errors.New("reviewverdict: summary is empty")
	// ErrBadSeverity means a comment severity is not blocker or minor.
	ErrBadSeverity = errors.New("reviewverdict: severity not one of blocker, minor")
)

// Parse finds the LAST ```review-verdict fenced block in the reviewer's
// output and decodes it. It errors when there is no block, the block is
// not valid JSON, the verdict is not one of the three, or the summary is
// empty. At most 20 comments are kept; a comment with an empty path, a
// line below 1 or an empty body is dropped.
func Parse(out string) (Verdict, error) {
	block, ok := lastBlock(out)
	if !ok {
		return Verdict{}, ErrNoBlock
	}
	var v Verdict
	if err := json.Unmarshal([]byte(block), &v); err != nil {
		return Verdict{}, fmt.Errorf("reviewverdict: block is not valid JSON: %w", err)
	}
	if err := validate(v); err != nil {
		return Verdict{}, err
	}
	if err := normalize(&v); err != nil {
		return Verdict{}, err
	}
	return v, nil
}

// ParseJSON decodes a verdict from raw JSON and applies the same validation
// and comment normalization as Parse.
func ParseJSON(raw []byte) (Verdict, error) {
	var v Verdict
	if err := json.Unmarshal(raw, &v); err != nil {
		return Verdict{}, fmt.Errorf("reviewverdict: invalid JSON: %w", err)
	}
	if err := validate(v); err != nil {
		return Verdict{}, err
	}
	if err := normalize(&v); err != nil {
		return Verdict{}, err
	}
	return v, nil
}

func validate(v Verdict) error {
	switch v.Verdict {
	case Approve, ChangesRequested, Comment:
	default:
		return fmt.Errorf("%w: got %q", ErrBadVerdict, v.Verdict)
	}
	if strings.TrimSpace(v.Summary) == "" {
		return ErrEmptySummary
	}
	return nil
}

// normalize drops malformed comments, caps the result, and assigns stable
// IDs and default severity used by both JSON parsing entry points. IDs are
// local to the verdict, so every retained comment gets F1..Fn in input order;
// supplied IDs are replaced to prevent duplicates and generated-ID collisions.
func normalize(v *Verdict) error {
	kept := make([]ghreview.Comment, 0, len(v.Comments))
	for _, c := range v.Comments {
		if c.Path == "" || c.Line < 1 || strings.TrimSpace(c.Body) == "" {
			continue
		}
		if c.Severity == "" {
			c.Severity = SeverityMinor
		}
		if c.Severity != SeverityBlocker && c.Severity != SeverityMinor {
			return fmt.Errorf("%w: got %q", ErrBadSeverity, c.Severity)
		}
		c.ID = fmt.Sprintf("F%d", len(kept)+1)
		kept = append(kept, c)
		if len(kept) == maxComments {
			break
		}
	}
	v.Comments = kept
	return nil
}

// Event maps the verdict to GitHub's review event name:
// approve → APPROVE, changes_requested → REQUEST_CHANGES, comment → COMMENT.
func (v Verdict) Event() string {
	switch v.Verdict {
	case Approve:
		return "APPROVE"
	case ChangesRequested:
		return "REQUEST_CHANGES"
	case Comment:
		return "COMMENT"
	default:
		return "COMMENT"
	}
}

// Blockers returns the blocker-severity comments in their original order.
func (v Verdict) Blockers() []ghreview.Comment {
	var blockers []ghreview.Comment
	for _, c := range v.Comments {
		if c.Severity == SeverityBlocker {
			blockers = append(blockers, c)
		}
	}
	return blockers
}

// Effective maps a changes_requested verdict with no blockers to comment;
// blocker-severity comments keep changes_requested as the effective verdict.
func (v Verdict) Effective() string {
	if v.Verdict == ChangesRequested && len(v.Blockers()) == 0 {
		return Comment
	}
	return v.Verdict
}

// lastBlock returns the contents of the last fence that opens with
// ```review-verdict and closes with ```, and whether one was found. The
// opening fence may have leading whitespace; the JSON runs to the fence
// end.
func lastBlock(out string) (string, bool) {
	start := -1
	for i := 0; i < len(out); {
		j := strings.Index(out[i:], fenceTag)
		if j < 0 {
			break
		}
		pos := i + j
		// The tag must start a line (only whitespace before it).
		lineStart := strings.LastIndexByte(out[:pos], '\n') + 1
		if strings.TrimSpace(out[lineStart:pos]) == "" {
			start = pos
		}
		i = pos + 1
	}
	if start < 0 {
		return "", false
	}
	body := out[start+len(fenceTag):]
	// Skip to the end of the opening fence line.
	nl := strings.IndexByte(body, '\n')
	if nl < 0 {
		return "", false
	}
	body = body[nl+1:]
	end := strings.Index(body, "\n```")
	if end < 0 {
		// A closing fence on the last line with no trailing newline.
		if strings.HasSuffix(body, "```") {
			return strings.TrimSuffix(body, "```"), true
		}
		return "", false
	}
	return body[:end], true
}
