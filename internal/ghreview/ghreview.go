// Package ghreview is a small GitHub REST client for the automatic PR
// review bot (plan RVB, card rvb-2): post reviews with inline comments,
// list open pull requests, list a PR's reviews. JSON in and out, bearer
// token auth.
package ghreview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const defaultAPIBase = "https://api.github.com"

// Client talks to one repository ("owner/name") of one GitHub instance.
type Client struct {
	Token   string
	APIBase string // empty means https://api.github.com
	Repo    string // "owner/name"
	HTTP    *http.Client
}

// Comment is one inline review comment on a file/line of the diff.
type Comment struct {
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Body     string `json:"body"`
	ID       string `json:"id,omitempty"`       // local to the verdict, never sent to GitHub
	Severity string `json:"severity,omitempty"` // local to the verdict, never sent to GitHub
}

// OpenPR is the slice of a pull request the review bot needs.
type OpenPR struct {
	Number  int
	Title   string
	Draft   bool
	Author  string
	HeadSHA string
	HeadRef string
	BaseRef string
	Fork    bool // head branch lives in another repository (a fork)
	Labels  []string
}

// Review is one submitted review of a pull request.
type Review struct {
	ID       int64
	User     string
	State    string // APPROVED | CHANGES_REQUESTED | COMMENTED | PENDING
	CommitID string
}

// APIError is a non-2xx answer from GitHub, with the response body
// (truncated) for context.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("ghreview: http %d: %s", e.Status, e.Message)
}

func (c Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c Client) apiBase() string {
	base := c.APIBase
	if base == "" {
		base = defaultAPIBase
	}
	return strings.TrimSuffix(base, "/")
}

func (c Client) do(ctx context.Context, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("ghreview: marshal request: %w", err)
		}
		body = bytes.NewReader(b)
	}
	endpoint := c.apiBase() + path
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return fmt.Errorf("ghreview: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "jarvis-review-bot")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("ghreview: %s %s: %w", method, endpoint, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("ghreview: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return &APIError{Status: resp.StatusCode, Message: msg}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("ghreview: decode response: %w", err)
		}
	}
	return nil
}

// inlineComment is the wire shape of a review comment: GitHub wants
// "side" and uses "line" (the right-hand side of the diff).
type inlineComment struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Side string `json:"side"`
	Body string `json:"body"`
}

// reviewRequest is the body of POST /repos/{repo}/pulls/{pr}/reviews.
type reviewRequest struct {
	CommitID string          `json:"commit_id"`
	Event    string          `json:"event"`
	Body     string          `json:"body"`
	Comments []inlineComment `json:"comments,omitempty"`
}

// PostReview submits a review of PR pr on headSHA. event is
// "APPROVE", "REQUEST_CHANGES" or "COMMENT". If GitHub rejects the
// review with 422 (typically because a comment line is not in the
// diff), it retries once with no inline comments and the comments
// folded into the body as "- path:line — body" lines. Returns the new
// review's id.
func (c Client) PostReview(ctx context.Context, pr int, headSHA, event, body string, comments []Comment) (int64, error) {
	id, err := c.postReview(ctx, pr, headSHA, event, body, comments)
	if err == nil {
		return id, nil
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnprocessableEntity && len(comments) > 0 {
		folded := body
		if folded != "" {
			folded += "\n\n"
		}
		folded += foldComments(comments)
		return c.postReview(ctx, pr, headSHA, event, folded, nil)
	}
	return 0, err
}

func (c Client) postReview(ctx context.Context, pr int, headSHA, event, body string, comments []Comment) (int64, error) {
	req := reviewRequest{CommitID: headSHA, Event: event, Body: body}
	for _, cm := range comments {
		req.Comments = append(req.Comments, inlineComment{
			Path: cm.Path, Line: cm.Line, Side: "RIGHT", Body: cm.Body,
		})
	}
	var out struct {
		ID int64 `json:"id"`
	}
	path := fmt.Sprintf("/repos/%s/pulls/%d/reviews", c.Repo, pr)
	if err := c.do(ctx, http.MethodPost, path, req, &out); err != nil {
		return 0, err
	}
	return out.ID, nil
}

// foldComments renders inline comments as body lines: "- path:line — body".
func foldComments(comments []Comment) string {
	var sb strings.Builder
	for _, cm := range comments {
		fmt.Fprintf(&sb, "- %s:%d — %s\n", cm.Path, cm.Line, cm.Body)
	}
	return sb.String()
}

// ghPR is the wire shape of a pull request entry.
type ghPR struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Draft  bool   `json:"draft"`
	User   struct {
		Login string `json:"login"`
	} `json:"user"`
	Head struct {
		SHA  string `json:"sha"`
		Ref  string `json:"ref"`
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref  string `json:"ref"`
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"base"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

// ListOpenPRs returns the open (non-draft flag included) pull requests
// of the repository, first page (up to 100). Fork is true when the PR's
// head branch lives in a different repository than the base.
func (c Client) ListOpenPRs(ctx context.Context) ([]OpenPR, error) {
	var wire []ghPR
	path := fmt.Sprintf("/repos/%s/pulls?state=open&per_page=100", c.Repo)
	if err := c.do(ctx, http.MethodGet, path, nil, &wire); err != nil {
		return nil, err
	}
	prs := make([]OpenPR, 0, len(wire))
	for _, g := range wire {
		op := OpenPR{
			Number:  g.Number,
			Title:   g.Title,
			Draft:   g.Draft,
			Author:  g.User.Login,
			HeadSHA: g.Head.SHA,
			HeadRef: g.Head.Ref,
			BaseRef: g.Base.Ref,
			Fork:    g.Head.Repo.FullName != g.Base.Repo.FullName,
		}
		for _, l := range g.Labels {
			op.Labels = append(op.Labels, l.Name)
		}
		prs = append(prs, op)
	}
	return prs, nil
}

// ghReview is the wire shape of a submitted review.
type ghReview struct {
	ID   int64 `json:"id"`
	User struct {
		Login string `json:"login"`
	} `json:"user"`
	State    string `json:"state"`
	CommitID string `json:"commit_id"`
}

// ListReviews returns the reviews submitted on PR pr (first page, up to
// 100).
func (c Client) ListReviews(ctx context.Context, pr int) ([]Review, error) {
	var wire []ghReview
	path := fmt.Sprintf("/repos/%s/pulls/%d/reviews?per_page=100", c.Repo, pr)
	if err := c.do(ctx, http.MethodGet, path, nil, &wire); err != nil {
		return nil, err
	}
	reviews := make([]Review, 0, len(wire))
	for _, g := range wire {
		reviews = append(reviews, Review{
			ID:       g.ID,
			User:     g.User.Login,
			State:    g.State,
			CommitID: g.CommitID,
		})
	}
	return reviews, nil
}
