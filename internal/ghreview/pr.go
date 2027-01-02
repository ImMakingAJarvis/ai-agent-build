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

// FileDiff is one changed file in a commit comparison.
type FileDiff struct {
	Filename string `json:"filename"`
	Status   string `json:"status"`
	Patch    string `json:"patch"`
}

// Compare returns the files changed between base and head.
func (c Client) Compare(ctx context.Context, base, head string) ([]FileDiff, error) {
	var out struct {
		Files []FileDiff `json:"files"`
	}
	path := fmt.Sprintf("/repos/%s/compare/%s...%s?per_page=100", c.Repo, base, head)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Files, nil
}

// DiffText renders the comparison as patch text for the broker.
func DiffText(files []FileDiff) string {
	var sb strings.Builder
	for _, f := range files {
		fmt.Fprintf(&sb, "diff --git a/%s b/%s\n", f.Filename, f.Filename)
		if f.Patch == "" {
			sb.WriteString("(no patch: binary or too large)\n")
			continue
		}
		sb.WriteString(f.Patch)
		sb.WriteByte('\n')
	}
	return sb.String()
}

// CIState returns the CI state at sha: "success", "pending" or "failure". It
// combines the commit statuses with the check runs, because GitHub Actions
// reports only check runs and leaves the combined status "pending" forever.
// No status and no check run at all reads as "pending".
func (c Client) CIState(ctx context.Context, sha string) (string, error) {
	var status struct {
		State      string `json:"state"`
		TotalCount int    `json:"total_count"`
	}
	path := fmt.Sprintf("/repos/%s/commits/%s/status", c.Repo, sha)
	if err := c.do(ctx, http.MethodGet, path, nil, &status); err != nil {
		return "", err
	}
	if status.State == "failure" || status.State == "error" {
		return "failure", nil
	}
	passed := status.TotalCount > 0 && status.State == "success"
	pending := status.TotalCount > 0 && status.State != "success"

	const perPage = 100
	for page, seen := 1, 0; ; page++ {
		var checks struct {
			TotalCount int `json:"total_count"`
			CheckRuns  []struct {
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
			} `json:"check_runs"`
		}
		path = fmt.Sprintf("/repos/%s/commits/%s/check-runs?per_page=%d&page=%d", c.Repo, sha, perPage, page)
		if err := c.do(ctx, http.MethodGet, path, nil, &checks); err != nil {
			return "", err
		}
		for _, run := range checks.CheckRuns {
			if run.Status != "completed" {
				pending = true
				continue
			}
			switch run.Conclusion {
			case "success":
				passed = true
			case "neutral", "skipped":
			default: // failure, cancelled, timed_out, action_required, stale
				return "failure", nil
			}
		}
		seen += len(checks.CheckRuns)
		if len(checks.CheckRuns) == 0 || seen >= checks.TotalCount {
			break
		}
	}
	if pending || !passed {
		return "pending", nil
	}
	return "success", nil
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
