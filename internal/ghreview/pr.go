package ghreview

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// PRFiles returns the changed filenames of PR pr in GitHub's order.
func (c Client) PRFiles(ctx context.Context, pr int) ([]string, error) {
	var wire []struct {
		Filename string `json:"filename"`
	}
	path := fmt.Sprintf("/repos/%s/pulls/%d/files?per_page=100", c.Repo, pr)
	if err := c.do(ctx, http.MethodGet, path, nil, &wire); err != nil {
		return nil, err
	}
	files := make([]string, 0, len(wire))
	for _, f := range wire {
		files = append(files, f.Filename)
	}
	return files, nil
}

// CIState returns the combined commit status at sha. GitHub reports
// "success", "pending" or "failure"; an empty state reads as "pending".
func (c Client) CIState(ctx context.Context, sha string) (string, error) {
	var out struct {
		State string `json:"state"`
	}
	path := fmt.Sprintf("/repos/%s/commits/%s/status", c.Repo, sha)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return "", err
	}
	if out.State == "" {
		return "pending", nil
	}
	return out.State, nil
}

// Mergeable reports whether PR pr can be merged. GitHub answers null
// while it computes, which is reported as false.
func (c Client) Mergeable(ctx context.Context, pr int) (bool, error) {
	var out struct {
		Mergeable *bool `json:"mergeable"`
	}
	path := fmt.Sprintf("/repos/%s/pulls/%d", c.Repo, pr)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return false, err
	}
	return out.Mergeable != nil && *out.Mergeable, nil
}

// Merge merges PR pr at sha using method ("merge", "squash" or "rebase").
func (c Client) Merge(ctx context.Context, pr int, sha, method string) error {
	payload := map[string]string{"sha": sha, "merge_method": method}
	path := fmt.Sprintf("/repos/%s/pulls/%d/merge", c.Repo, pr)
	return c.do(ctx, http.MethodPut, path, payload, nil)
}

// Tarball streams the head tree at ref to w, capped at 64 MiB.
func (c Client) Tarball(ctx context.Context, ref string, w io.Writer) error {
	endpoint := c.apiBase() + fmt.Sprintf("/repos/%s/tarball/%s", c.Repo, ref)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("ghreview: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "jarvis-review-bot")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("ghreview: %s %s: %w", http.MethodGet, endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return fmt.Errorf("ghreview: read response: %w", err)
		}
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return &APIError{Status: resp.StatusCode, Message: msg}
	}
	if _, err := io.Copy(w, io.LimitReader(resp.Body, 64<<20)); err != nil {
		return fmt.Errorf("ghreview: copy tarball: %w", err)
	}
	return nil
}
