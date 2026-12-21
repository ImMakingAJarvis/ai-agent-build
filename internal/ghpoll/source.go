package ghpoll

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// NotModified is the error FetchPulls returns for a 304: the page the poller
// already has is still the current page, the poll costs no rate limit, and
// there is nothing to diff. Callers test for it with errors.Is.
var ErrNotModified = errors.New("ghpoll: page not modified")

// RateLimited is the error FetchPulls returns when GitHub refuses the poll
// because the rate-limit budget is spent. Reset is when the budget comes back
// (X-RateLimit-Reset, or 429's Retry-After), and the loop waits until then
// instead of hammering the API.
type RateLimited struct {
	Reset time.Time
}

func (e RateLimited) Error() string {
	return fmt.Sprintf("ghpoll: rate limited until %s", e.Reset.Format(time.RFC3339))
}

// Source reads one page of pull requests from the GitHub REST API. The poller
// only ever needs this one endpoint: /repos/{repo}/pulls carries every field
// the events are built from, and an unchanged page answers 304 at no cost
// against the rate limit.
type Source interface {
	FetchPulls(ctx context.Context, etag string) (page []PR, newETag string, err error)
}

// RESTSource is the GitHub REST implementation. Token may be empty for a
// public repo (the unauthenticated budget is far too small to poll with).
//
// TokenFn wins over Token when set. A GitHub App installation token lives about
// an hour, so a long-running poller must not hold one string from start-up —
// it asks for a token per fetch, and the minting side (ghapp.Config.Token)
// serves it from its cache until the last few minutes.
type RESTSource struct {
	Repo    string // owner/name
	Token   string
	TokenFn func(ctx context.Context) (string, error)
	APIBase string // default https://api.github.com
	Client  *http.Client
	PerPage int
}

const defaultPerPage = 50

func (s RESTSource) httpClient() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (s RESTSource) apiBase() string {
	if s.APIBase == "" {
		return "https://api.github.com"
	}
	return s.APIBase
}

// FetchPulls reads the most recently updated pull requests, both states.
//
// The page is sorted by updated_at descending, so a poll that answers 200 with
// an empty-looking top is not proof nothing changed — the sort is what keeps
// the per_page window on the PRs that moved. An unchanged page answers 304
// (the ETag is sent as If-None-Match) and costs nothing against the rate limit.
func (s RESTSource) FetchPulls(ctx context.Context, etag string) ([]PR, string, error) {
	perPage := s.PerPage
	if perPage <= 0 {
		perPage = defaultPerPage
	}
	url := fmt.Sprintf("%s/repos/%s/pulls?state=all&sort=updated&direction=desc&per_page=%d",
		s.apiBase(), s.Repo, perPage)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	token := s.Token
	if s.TokenFn != nil {
		tok, err := s.TokenFn(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("ghpoll: get a GitHub token: %w", err)
		}
		token = tok
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNotModified:
		// Drain so the connection can be reused.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return nil, etag, ErrNotModified
	case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
		return nil, etag, s.rateLimitError(resp)
	case resp.StatusCode != http.StatusOK:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return nil, etag, fmt.Errorf("ghpoll: GET %s: %s: %s", url, resp.Status, string(body))
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", fmt.Errorf("read body: %w", err)
	}
	var wire []wirePR
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, "", fmt.Errorf("decode pulls page: %w", err)
	}
	page := make([]PR, 0, len(wire))
	for _, w := range wire {
		page = append(page, w.toPR(s.Repo))
	}
	return page, resp.Header.Get("ETag"), nil
}

// rateLimitError reads the budget GitHub spent or withheld. Secondary rate
// limits (abuse detection) carry no X-RateLimit-Remaining: 0, so they fall
// back to Retry-After and a floor of one minute.
func (s RESTSource) rateLimitError(resp *http.Response) error {
	if resp.StatusCode == http.StatusTooManyRequests {
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			if secs, err := strconv.Atoi(ra); err == nil && secs > 0 {
				return RateLimited{Reset: time.Now().Add(time.Duration(secs) * time.Second)}
			}
		}
		return RateLimited{Reset: time.Now().Add(time.Minute)}
	}
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			return RateLimited{Reset: time.Unix(reset, 0)}
		}
		return RateLimited{Reset: time.Now().Add(time.Hour)}
	}
	// A 403 that is not the budget: permissions, or a token that cannot read
	// this repo. Retrying will not help, so it is a plain error.
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return fmt.Errorf("ghpoll: GET pulls: %s: %s", resp.Status, string(body))
}

// The wire shapes of a /pulls list item — the fields the poller turns into a
// PR. merged_at (not a "merged" bool, which the REST list does not carry) is
// what says a PR was merged rather than just closed.
type wirePR struct {
	Number    int        `json:"number"`
	State     string     `json:"state"`
	Title     string     `json:"title"`
	HTMLURL   string     `json:"html_url"`
	Draft     bool       `json:"draft"`
	MergedAt  *time.Time `json:"merged_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	CreatedAt time.Time  `json:"created_at"`
	User      *wireUser  `json:"user"`
	Head      *wireRef   `json:"head"`
	Base      *wireRef   `json:"base"`
}

type wireRef struct {
	Ref  string    `json:"ref"`
	SHA  string    `json:"sha"`
	Repo *wireRepo `json:"repo"`
}

type wireRepo struct {
	FullName string `json:"full_name"`
}

type wireUser struct {
	Login string `json:"login"`
}

// toPR normalises a list item. A closed-but-unmerged PR keeps Merged false —
// that is the difference repo-refresh's filter waits for. Repo is the base
// repo and HeadRepo the head repo, so a fork PR is still recognised as one by
// internal/githubevent.Parse; both fall back to the polled repo, which is what
// a same-repo PR reports anyway.
func (w wirePR) toPR(fallback string) PR {
	p := PR{
		Number:    w.Number,
		UpdatedAt: w.UpdatedAt,
		State:     w.State,
		Merged:    w.MergedAt != nil && !w.MergedAt.IsZero(),
		Draft:     w.Draft,
		Title:     w.Title,
		URL:       w.HTMLURL,
		BaseRef:   "main",
		Repo:      fallback,
		HeadRepo:  fallback,
	}
	if w.User != nil {
		p.Author = w.User.Login
	}
	if w.Head != nil {
		p.HeadRef = w.Head.Ref
		p.HeadSHA = w.Head.SHA
		if w.Head.Repo != nil && w.Head.Repo.FullName != "" {
			p.HeadRepo = w.Head.Repo.FullName
		}
	}
	if w.Base != nil {
		if w.Base.Ref != "" {
			p.BaseRef = w.Base.Ref
		}
		if w.Base.Repo != nil && w.Base.Repo.FullName != "" {
			p.Repo = w.Base.Repo.FullName
		}
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = w.CreatedAt
	}
	return p
}
