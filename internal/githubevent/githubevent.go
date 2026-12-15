// Package githubevent parses the GitHub webhook events github-bridge
// publishes onto the "events" exchange (routing key github.<event>, body =
// the raw webhook payload) into one PR shape, so its consumers — the
// review-settle merge filter and the review-bot trigger filters — share
// the filter logic instead of each decoding the webhook again.
//
// Parse accepts the pull_request family (github.pull_request and
// github.pull_request_review); every other routing key, and every body
// that is not a pull_request webhook payload, returns an error matching
// ErrNotPR so callers can skip it with errors.Is.
package githubevent

import (
	"encoding/json"
	"errors"
	"fmt"
)

// ErrNotPR reports a message this parser does not handle: a routing key
// outside the pull_request family, or a body that is not a pull_request
// webhook payload (malformed JSON, or a JSON body with no pull_request
// object). Malformed-body errors also wrap the underlying decode error,
// so errors.Is finds both ErrNotPR and the json error.
var ErrNotPR = errors.New("not a pull request event")

// Routing keys Parse accepts, as published by cmd/github-bridge
// ("github." + the X-GitHub-Event header).
const (
	KeyPullRequest       = "github.pull_request"
	KeyPullRequestReview = "github.pull_request_review"
)

// events maps each accepted routing key to the PR.Event name it carries.
var events = map[string]string{
	KeyPullRequest:       "pull_request",
	KeyPullRequestReview: "pull_request_review",
}

// PR is the subset of a GitHub pull_request (or pull_request_review)
// webhook its consumers filter on:
//
//   - review-settle (plg-11): Action == "closed" && Merged && BaseRef == "main".
//   - review-bot (plg-12): Action, Draft, Fork, Repo, Author and Labels.
//
// Repo is the base repo's full name (e.g. "ImMakingAJarvis/ai-agent-build");
// Fork reports the head repo is not the base repo. Labels holds the label
// name of a "labeled" event — GitHub's pull_request payload carries no
// label list, only the one label an action adds or removes. ReviewState
// and Reviewer are filled for github.pull_request_review only.
type PR struct {
	Event   string // "pull_request" or "pull_request_review"
	Action  string // the webhook action: opened, synchronize, closed, labeled, submitted, ...
	Repo    string // the base repo's full name
	Number  int
	Title   string
	URL     string // the PR's html_url
	Draft   bool
	Merged  bool
	Fork    bool // the head repo is not the base repo
	Author  string
	HeadSHA string
	HeadRef string
	BaseRef string
	Labels  []string

	ReviewState string // pull_request_review only: approved, changes_requested, commented, dismissed
	Reviewer    string // pull_request_review only: the reviewer's login
}

// Parse decodes one webhook message published by github-bridge. routingKey
// is the message's routing key (github.pull_request or
// github.pull_request_review); body is the raw webhook payload. Any other
// routing key returns an error matching ErrNotPR without reading the body.
// A body that does not decode, or that carries no pull_request object,
// returns an error matching both ErrNotPR and the decode error. The
// returned PR is the zero value whenever err != nil.
func Parse(routingKey string, body []byte) (PR, error) {
	event, ok := events[routingKey]
	if !ok {
		return PR{}, fmt.Errorf("githubevent: %w (routing key %q)", ErrNotPR, routingKey)
	}
	var w webhook
	if err := json.Unmarshal(body, &w); err != nil {
		return PR{}, fmt.Errorf("githubevent: decode %s body: %w: %w", routingKey, err, ErrNotPR)
	}
	if w.PullRequest == nil {
		return PR{}, fmt.Errorf("githubevent: %s body has no pull_request object: %w", routingKey, ErrNotPR)
	}
	p := w.PullRequest
	pr := PR{
		Event:   event,
		Action:  w.Action,
		Number:  p.Number,
		Title:   p.Title,
		URL:     p.URL,
		Draft:   p.Draft,
		Merged:  p.Merged,
		HeadRef: p.Head.Ref,
		HeadSHA: p.Head.SHA,
		BaseRef: p.Base.Ref,
	}
	if pr.Number == 0 {
		pr.Number = w.Number // the top-level number mirrors the PR's on real webhooks
	}
	if p.User != nil {
		pr.Author = p.User.Login
	}
	baseRepo, headRepo := "", ""
	if p.Base.Repo != nil {
		baseRepo = p.Base.Repo.FullName
	}
	if p.Head.Repo != nil {
		headRepo = p.Head.Repo.FullName
	}
	pr.Repo = baseRepo
	if pr.Repo == "" && w.Repository != nil {
		pr.Repo = w.Repository.FullName
	}
	pr.Fork = headRepo != "" && baseRepo != "" && headRepo != baseRepo
	if w.Label != nil && w.Label.Name != "" {
		pr.Labels = []string{w.Label.Name}
	}
	if w.Review != nil {
		pr.ReviewState = w.Review.State
		if w.Review.User != nil {
			pr.Reviewer = w.Review.User.Login
		}
	}
	return pr, nil
}

// The wire shapes — the slice of the GitHub webhook payload Parse reads.

type webhook struct {
	Action      string      `json:"action"`
	Number      int         `json:"number"`
	PullRequest *prWire     `json:"pull_request"`
	Review      *reviewWire `json:"review"`
	Label       *labelWire  `json:"label"`
	Repository  *repoWire   `json:"repository"`
}

type prWire struct {
	Number int         `json:"number"`
	Title  string      `json:"title"`
	URL    string      `json:"html_url"`
	Draft  bool        `json:"draft"`
	Merged bool        `json:"merged"`
	User   *userWire   `json:"user"`
	Head   repoRefWire `json:"head"`
	Base   repoRefWire `json:"base"`
}

type repoRefWire struct {
	Ref  string    `json:"ref"`
	SHA  string    `json:"sha"`
	Repo *repoWire `json:"repo"`
}

type repoWire struct {
	FullName string `json:"full_name"`
}

type userWire struct {
	Login string `json:"login"`
}

type labelWire struct {
	Name string `json:"name"`
}

type reviewWire struct {
	State string    `json:"state"`
	User  *userWire `json:"user"`
}
