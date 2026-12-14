> **Provenance.** Dashboard-uploaded plan (epic **RVB**, 2026-12-14),
> committed by the plan job `plan-review-bot-plan-1797287312`. Its ten
> cards are ingested as jobs `plan-review-bot-plan-1797287312-t1` … `t10`
> (driver local). It refines and supersedes the earlier `rb-1`…`rb-10`
> card set in `review-bot-plan.md` — no jobs were ever ingested from that
> draft, which stays as history. Cards that extend the plugins plan also
> wait on `plg-12` (`plan-plugins-plan-part1-1797287312-t16`, the
> review-bot plugin).

# Automatic PR review bot: second GitHub App, posted reviews, fix loop (RVB)

Nathan (voice, 2026-12-13): when a PR in `ImMakingAJarvis/ai-agent-build`
is opened as a non-draft or marked "ready for review", and the feature
is switched on, a Sonnet reviewer reviews it. Drafts and PRs still
being worked on are skipped.

Decisions from the call:
- **A second identity.** A separate GitHub App ("review bot") posts the
  review, because GitHub does not let a PR's author approve its own PR.
  Apps cannot be requested as reviewers; the review is posted through
  the API. Nathan creates and installs the App himself; no secrets in
  the repo.
- **Safety.** Act only on PRs authored by Nathan or our own bot; never
  forks, never drafts. The reviewer reads and comments only: no push,
  no code from the PR executed by the bot's own logic.
- **Loop.** "Changes requested" wakes the PR's original worker to fix;
  the reviewer looks again. Cap 3 rounds, then hand over to Nathan.
- **On/off and the reviewer model** are settings on `/settings`.

Epic: **RVB-1**, Plane project "PR review bot". Written against
origin/main `2cd2b7f` (2026-12-14). Every card is for the local
implementer (qwen4) and ends with a runnable check.

## This plan extends the plugins plan; it does not redesign it

`docs/work-board/plugins-plan.md` (epic PLG) already defines:
- the plugin host `plugind`, the manifest, settings on `/settings`
  (plg-1 … plg-7);
- persistent GitHub events and the parser `internal/githubevent`
  (plg-9), whose `PR` struct already carries `ReviewState` and
  `Reviewer` for `pull_request_review` events;
- **plugin `review-bot`** (plg-12): listens on `github.pull_request`,
  `github.pull_request_review`, `sched.hourly.tick`; settings
  `reviewer` (sonnet|opus|local, default sonnet), `require_label`,
  `authors` (default `Nathan219`, `thisappismakingajarvis[bot]`),
  `max_rounds` (default 3), `repo`; **off by default**. It filters
  (action, draft, repo, fork, author, label), stops at the round cap
  with one DM, and calls `reviewrequest.RequestReview`. The review
  event and the hourly tick are no-ops there: **this plan fills them
  in** (rvb-6, rvb-7). No second trigger, no new queue.

## What exists today (read before building)

- **Review requests**: `internal/reviewrequest` —
  `(*Service).RequestReview(ctx, pr, branch, reviewer, planeItem, head)`
  writes/updates the review record and publishes on `review.<reviewer>`.
- **Review records**: `internal/reviewstate` —
  `~/.local/share/jarvis/review/pr-<n>.json`, `Record{PR, Branch, Head,
  AuthorModel, ReviewerModel, Token, AuthorStamp, ReviewerStamp, Rounds,
  OpenPoints, PlaneItem, Held, TurnPushed, SettledAt, SettledBy}`.
- **Reviewers**: `cmd/review-worker` in containers `review-sonnet`,
  `review-opus`, `review-fable` (CPU only, claude CLI against the API).
  `handle` in `worker.go` cuts a worktree from the bare mirror, runs a
  gate, then runs claude with `prompt(...)`. **Today's prompt tells the
  reviewer to comment on Plane and, if it changes code, to commit on the
  PR branch.** That is the old "turn" protocol (`internal/reviewturn`,
  `AuthorJob`). The bot mode in this plan is read-and-comment only and
  must not use it.
- **Merge settles reviews**: `internal/reviewmerge` (review-sweep's
  merge listener; plg-11 moves it into plugin `review-settle`).
- **GitHub auth**: `/usr/local/bin/ghapp-token` (not in the repo) reads
  `$GHAPP_CONF` (default `~/.config/ghapp`): `env` with `GHAPP_ID`,
  `GHAPP_ORG`, and `key.pem`; it caches a token in `token.cache`.
  A second App therefore needs only a second conf dir.
- **github-bridge** (`specs/github-bridge.md`) publishes every webhook
  event the App's webhook sends as `github.<event>`. The bot needs the
  webhook to send **Pull request** and **Pull request review** events.
- **The job store**: `agentjob.Store.List()`, `Ingest(Spec)` (idempotent
  on the id), `Spec.Branch` is the branch a job works on.

## Nathan's step (not a card): create and install the review App

Do this once; cards rvb-4 onward need it for their live checks.
1. GitHub → org `ImMakingAJarvis` → Settings → Developer settings →
   GitHub Apps → **New GitHub App**. Name: `jarvis-review-bot` (any
   free name). Homepage: the repo URL. **Webhook: off** (the main App's
   webhook already feeds github-bridge).
2. Repository permissions: **Pull requests: Read and write**,
   **Contents: Read-only**, **Metadata: Read-only**. Nothing else.
3. Create, then **Generate a private key** (downloads a `.pem`).
4. **Install** the App on the org, only on `ai-agent-build`.
5. On homeai, as the agent user:
   ```bash
   mkdir -p ~/.config/ghapp-review && chmod 700 ~/.config/ghapp-review
   ```
   Move the `.pem` to `~/.config/ghapp-review/key.pem` (`chmod 600`),
   and write `~/.config/ghapp-review/env` with
   `GHAPP_ID=<the App id>` and `GHAPP_ORG=ImMakingAJarvis`.
6. Check: `GHAPP_CONF=~/.config/ghapp-review ghapp-token | head -c 4`
   prints `ghs_`.
7. On the **main** App's settings → Permissions & events → Subscribe to
   events: tick **Pull request** and **Pull request review** if not
   already ticked.

## Decisions

- **Bot mode is a flag on the review request**, not a new worker. The
  queue message gains `mode: "bot"`. The review worker keeps its old
  behaviour for other messages.
- **The reviewer writes a verdict block, the worker posts it.** The
  model never sees a GitHub token. The worker parses the model's
  output and posts the review with the review App's token. This keeps
  "read and comment only" enforceable in code.
- **Read-only is enforced, not requested.** In bot mode the worktree's
  push URL is disabled, and after the run the worker checks that the
  worktree's HEAD is still the PR head and nothing is staged; if not,
  it throws the changes away and says so in the review.
- **Who fixes.** "Changes requested" enqueues a fix job on the PR's
  branch. Its driver is the driver of the job that made the branch
  (`fix_driver: same`), or `local` when that cannot be found. The
  setting `fix_driver` (same|local) lets Nathan force local.
- **Re-review trigger.** After a fix job finishes and pushed (a
  `synchronize` event on a PR whose last bot verdict is
  `changes_requested`), the bot requests the next round. Pushes while
  no fix is pending are ignored (they are the author still working).
- **Round cap.** `Rounds` counts posted bot reviews. At `max_rounds`
  the bot stops and DMs Nathan once (plg-12 already does the DM).
- **Approvals do not merge.** An approved PR gets a DM "PR #n approved
  by the review bot"; merging stays Nathan's.

## Cards

| id | driver | depends | title |
| --- | --- | --- | --- |
| rvb-1 | local | – | `internal/ghapp`: mint GitHub App installation tokens in Go |
| rvb-2 | local | – | `internal/ghreview`: post a review, list open PRs, list reviews |
| rvb-3 | local | – | `internal/reviewverdict`: the verdict block the reviewer writes, and its parser |
| rvb-4 | local | rvb-1, rvb-2, rvb-3 | review-worker bot mode: read-only run, post the verdict with the review App |
| rvb-5 | local | rvb-4, plg-12 | reviewrequest: `mode` on the request; the plugin asks for bot mode |
| rvb-6 | local | rvb-5 | plugin review-bot: changes requested → fix job; synchronize → next round; approved → DM |
| rvb-7 | local | rvb-2, rvb-6 | plugin review-bot: the hourly reconcile from GitHub |
| rvb-8 | local | rvb-6 | `docs/review-bot.md`, spec updates, `/settings` help text |
| rvb-9 | local | rvb-7, rvb-8 | live end to end on a throwaway PR |
| rvb-10 | local | – | follow-up research: why the bot cannot create a repo, and the fix checklist |

---

### rvb-1 — `internal/ghapp`: mint GitHub App installation tokens in Go (driver: local)

**Files:** new `internal/ghapp/ghapp.go`, `ghapp_test.go`; new
`specs/` entry is not needed (a library); mention it in
`specs/github.md` Configuration.

**API.**
```go
package ghapp

type Config struct {
    AppID   string // GHAPP_ID
    Org     string // GHAPP_ORG
    KeyPath string // <dir>/key.pem
    Cache   string // <dir>/token.cache ("<unix-exp> <token>")
    APIBase string // default https://api.github.com
}

// LoadConfig reads <dir>/env (KEY=VALUE lines; # comments) for GHAPP_ID
// and GHAPP_ORG, and sets KeyPath/Cache inside dir.
func LoadConfig(dir string) (Config, error)

// Token returns a cached installation token when it has more than 5
// minutes left, else mints one: an RS256 JWT {iat: now-60, exp: now+540,
// iss: AppID} signed with the PKCS#1 or PKCS#8 key, then
// GET {APIBase}/orgs/{Org}/installation → id,
// POST {APIBase}/app/installations/{id}/access_tokens → token, expires_at.
// It writes the cache file 0600.
func (c Config) Token(ctx context.Context, hc *http.Client) (string, error)
```
- Use only the standard library (`crypto/rsa`, `crypto/x509`,
  `encoding/pem`, `encoding/base64` RawURLEncoding, `encoding/json`).
- Same behaviour as `/usr/local/bin/ghapp-token`, so both can share a
  conf dir and its cache file format.
- Never log the token or the JWT.

**Check:** `go test ./internal/ghapp/`:
- generate an RSA key in the test, write `env` and `key.pem` to a temp
  dir, run an httptest server that checks the JWT signature with the
  public key and the `iss`, returns installation id 7 and a token with
  `expires_at` one hour ahead → `Token` returns it and writes the cache;
- a second call within the hour does not hit the server;
- a cache with 2 minutes left makes it mint again.

### rvb-2 — `internal/ghreview`: post a review, list open PRs, list reviews (driver: local)

**Files:** new `internal/ghreview/ghreview.go`, `ghreview_test.go`.

**API** (a small REST client; JSON in and out; `Authorization: Bearer
<token>`, `Accept: application/vnd.github+json`):
```go
type Client struct { Token, APIBase, Repo string; HTTP *http.Client } // Repo = "owner/name"

type Comment struct { Path string `json:"path"`; Line int `json:"line"`; Body string `json:"body"` }

// PostReview: POST /repos/{repo}/pulls/{pr}/reviews
// {commit_id: headSHA, event: "APPROVE"|"REQUEST_CHANGES"|"COMMENT", body, comments}
// Comments use "line" + "side":"RIGHT". Returns the review id.
// If GitHub answers 422 because a comment line is not in the diff, retry
// once with no inline comments and the comments appended to the body
// as "- path:line — body" lines.
func (c Client) PostReview(ctx context.Context, pr int, headSHA, event, body string, comments []Comment) (int64, error)

type OpenPR struct { Number int; Draft bool; Author, HeadSHA, HeadRef string; Fork bool; Labels []string }
// ListOpenPRs: GET /repos/{repo}/pulls?state=open&per_page=100
func (c Client) ListOpenPRs(ctx context.Context) ([]OpenPR, error)

type Review struct { ID int64; User, State, CommitID string } // State: APPROVED | CHANGES_REQUESTED | COMMENTED
// ListReviews: GET /repos/{repo}/pulls/{pr}/reviews?per_page=100
func (c Client) ListReviews(ctx context.Context, pr int) ([]Review, error)
```

**Check:** `go test ./internal/ghreview/` with an httptest GitHub:
the POST body has `commit_id`, `event`, and comments with
`side: RIGHT`; a 422 leads to one retry without comments and the body
contains the folded comment line; `ListOpenPRs` maps `head.repo.full_name
!= base.repo.full_name` to `Fork: true`.

### rvb-3 — `internal/reviewverdict`: the verdict block and its parser (driver: local)

**Files:** new `internal/reviewverdict/reviewverdict.go`,
`reviewverdict_test.go`.

**The block** the reviewer must end its answer with (exact markers):
````
```review-verdict
{"verdict": "approve" | "changes_requested" | "comment",
 "summary": "2-6 sentences for the PR author",
 "comments": [{"path": "internal/x/y.go", "line": 42, "body": "what is wrong and how to fix it"}]}
```
````

**API.**
```go
type Verdict struct {
    Verdict  string            `json:"verdict"`
    Summary  string            `json:"summary"`
    Comments []ghreview.Comment `json:"comments"`
}
// Parse finds the LAST ```review-verdict fenced block in the output and
// decodes it. Errors: no block; bad JSON; verdict not one of the three;
// empty summary. At most 20 comments are kept; a comment with an empty
// path, line < 1 or empty body is dropped.
func Parse(out string) (Verdict, error)
// Event maps the verdict to GitHub's event name:
// approve → APPROVE, changes_requested → REQUEST_CHANGES, comment → COMMENT.
func (v Verdict) Event() string
// Instructions is the text appended to the reviewer's prompt that asks
// for the block (the block format above, plus: "If there is nothing to
// fix, use approve. Use changes_requested only for real defects or a
// broken acceptance check, not style.").
const Instructions = "..."
```

**Check:** `go test ./internal/reviewverdict/`: a good block parses;
two blocks → the last wins; a missing block, a bad verdict, an empty
summary are errors; 25 comments → 20 kept; an invalid comment is
dropped.

### rvb-4 — review-worker bot mode: read-only run, post the verdict with the review App (driver: local)

**Files:** `cmd/review-worker/worker.go`, `worker_test.go`,
`internal/reviewstate/reviewstate.go` (new fields), `docker-compose.yml`
(mount + env for `review-sonnet`, `review-opus`; not fable),
`specs/review-queues.md`.

**Behaviour, only when the message says `mode == "bot"`** (rvb-5 adds
the field to the message; here read it with a default of `""` so old
messages keep the old path):
1. Load the record and make the worktree as today. Then disable pushes:
   `git -C <wt> remote set-url --push origin DISABLED-review-bot-is-read-only`.
2. Run the gate as today. A failed gate is a verdict
   `changes_requested` with summary "The gate failed at step <step>"
   and the gate output (trimmed to 3000 characters) as a fenced block.
3. Build the prompt with a new `botPrompt(pr, branch)`: "You are
   reviewing pull request #N (branch B) for correctness, the card's
   acceptance check, missing tests and broken specs. Read the diff with
   `git diff origin/main...HEAD`. Do not edit, commit or push anything;
   your review is posted for you." + `reviewverdict.Instructions`.
4. After claude returns: `git -C <wt> rev-parse HEAD` must equal the
   record's `Head`, and `git -C <wt> status --porcelain` must be empty.
   If not: `git reset --hard <Head>` and prepend to the summary
   "(The reviewer tried to change files; those changes were discarded.)".
5. `reviewverdict.Parse(out)`. A parse error → post a `COMMENT` review
   with body "The review bot could not produce a verdict: <err>" and
   mark the result failed.
6. Token: `ghapp.LoadConfig(os.Getenv("REVIEW_APP_CONF"))` then
   `Token`. Post with `ghreview.Client{Repo: os.Getenv("REVIEW_REPO_SLUG")}`
   (`ImMakingAJarvis/ai-agent-build`) `.PostReview(pr, rec.Head,
   v.Event(), body, v.Comments)`. Body = summary + a footer line
   `— review bot (<model>), round <Rounds+1>`.
7. Update the record (load, change, save): `Rounds++`,
   `LastVerdict = v.Verdict`, `LastReviewedSHA = rec.Head`,
   `LastReviewID = <id>`, `ReviewerModel = <model>`.
8. Still post the short summary to the Plane item when the record has
   one (existing helper), so the board keeps the history.

**New record fields** (`reviewstate.Record`, all `omitempty`):
`Mode string`, `LastVerdict string`, `LastReviewedSHA string`,
`LastReviewID int64`.

**Compose:** for `review-sonnet` and `review-opus` add
`- /home/agent/.config/ghapp-review:/config/ghapp-review:ro` and env
`REVIEW_APP_CONF=/config/ghapp-review`,
`REVIEW_REPO_SLUG=ImMakingAJarvis/ai-agent-build`. The worker writes
the token cache; with a read-only mount `Token` must tolerate a cache
write failure (log once, keep going). Add that to rvb-1's code if it
does not already.

**Check:** `go test ./cmd/review-worker/` with fakes for Claude,
Worktree, Gate and an httptest GitHub:
- bot mode + a good verdict → one POST with `REQUEST_CHANGES`, record
  `Rounds` 1, `LastVerdict changes_requested`;
- bot mode + the fake claude "commits" (the fake moves HEAD) → reset
  to Head, summary starts with "(The reviewer tried to change files";
- no verdict block → one `COMMENT` review, result failed;
- a message without `mode` → the old prompt (contains "Plane item"),
  no POST to GitHub.
- `TestComposeReviewNoGPU` still passes.

**Deploy:** `docker compose build review-sonnet review-opus && docker compose up -d review-sonnet review-opus`.

**Verify live:** after Nathan's step, `docker exec jarvis-review-sonnet ls /config/ghapp-review`
shows `env key.pem`; the end-to-end check is rvb-9.

### rvb-5 — reviewrequest: `mode` on the request; the plugin asks for bot mode (driver: local)

**Files:** `internal/reviewrequest/reviewrequest.go`, its test;
`internal/plugins/reviewbot/reviewbot.go` and test (from plg-12);
`specs/review-queues.md`.

**Behaviour.**
- Add `func (s *Service) RequestReviewMode(ctx, pr int, branch, reviewer, planeItem, head, mode string) (jobID string, held bool, err error)`;
  `RequestReview` calls it with `mode ""`. The mode goes into the
  queue message's data (`"mode": "bot"`) and the record's `Mode`.
- The same in-flight dedupe as today (same head, same reviewer →
  empty job id).
- plugin review-bot (plg-12 step 4) calls `RequestReviewMode(...,
  "bot")`.
- The `reviewer` setting `local` is not a review container today:
  map `local` → `sonnet` with a log line "local reviewer not available,
  using sonnet" until a local reviewer exists. Note this in the spec.

**Check:** `go test ./internal/reviewrequest/ ./internal/plugins/reviewbot/`:
the published message carries `mode: bot`; the record has `Mode: bot`;
a second call at the same head returns an empty job id.

### rvb-6 — plugin review-bot: changes requested → fix job; synchronize → next round; approved → DM (driver: local)

**Files:** `internal/plugins/reviewbot/reviewbot.go`, `fix.go` (new),
tests; `specs/plugin-review-bot.md`.

**New setting** in the manifest: `fix_driver`: enum `same|local`,
default `same`, help "Who fixes a PR after changes are requested: the
driver that wrote it, or always the local model."

**`github.pull_request_review`** (from `githubevent.Parse`):
1. Act only when `Reviewer` is the review App's bot login (new setting
   `bot_login`, string, default `jarvis-review-bot[bot]`; Nathan sets
   the real one) and `Repo` is `repo`. Others → skip `not-bot`.
2. `ReviewState == "changes_requested"`:
   - load the record; if `Rounds >= max_rounds` → the cap DM (plg-12's
     helper) and stop;
   - find the job that made the branch: newest job in `Store.List()`
     whose `Spec.Branch == HeadRef` and whose id does not start with
     `rvfix-`. Driver = that job's driver when `fix_driver == same`
     and one was found, else `local`;
   - `Env.Enqueue` a job: id `rvfix-<pr>-r<Rounds>` (idempotent per
     round), class build, priority 500 (same band as `AuthorJob`),
     `Branch: HeadRef`, driver as above, title `PR #<n>: fix review
     round <Rounds>`, instructions:
     "The review bot requested changes on PR #N (branch B). Read the
     review: `GH_TOKEN=$(ghapp-token) gh api repos/<repo>/pulls/N/reviews/<id>`
     and its comments `.../reviews/<id>/comments`. Fix what is right,
     reply on the PR to anything you disagree with
     (`gh pr comment N --body ...`), run the card's checks, commit and
     push to B. Do not open a new PR and do not merge.";
   - log `review-bot: #N changes requested → rvfix-N-rK (<driver>)`.
3. `ReviewState == "approved"` → `Env.Notify` "PR #N approved by the
   review bot (round K). Merging is yours." once per head (marker file
   `<data>/plugins/review-bot/approved-<pr>-<sha>`).
4. `commented` → nothing.

**`github.pull_request` with action `synchronize`** (extends plg-12's
handler, before its RequestReview): request the next round only when
the record's `LastVerdict == "changes_requested"` **and** the job
`rvfix-<pr>-r<Rounds>` exists and is `done`. Otherwise skip with
reason `author-working`. Actions `opened`, `reopened`,
`ready_for_review` keep plg-12's behaviour.

**Check:** `go test ./internal/plugins/reviewbot/` with a fake Env and
a temp job store:
- a `changes_requested` event from the bot login, with a job
  `jobdb-3` on the branch with driver `sonnet` and `fix_driver: same`
  → one enqueued `rvfix-12-r1` with driver `sonnet`; with
  `fix_driver: local` → driver `local`;
- the same event twice → one job (Ingest is idempotent);
- a review from another user → skip `not-bot`;
- `synchronize` with the rvfix job still `ready` → no request; after it
  is `done` → one RequestReviewMode;
- `approved` twice at one SHA → one Notify.

**Deploy:** rebuild plugind (`specs/plugind.md`).

### rvb-7 — plugin review-bot: the hourly reconcile from GitHub (driver: local)

**Files:** `internal/plugins/reviewbot/reconcile.go`, test;
`specs/plugin-review-bot.md`; plugind compose: mount the review App
conf read-only (`/config/ghapp-review`) and env `REVIEW_APP_CONF`.

**Behaviour** on `sched.hourly.tick` while the plugin is enabled:
1. Token via `ghapp`; `ghreview.ListOpenPRs`.
2. For each PR that passes the same filters as the event path (not
   draft, not fork, author in `authors`, label when set):
   - load the record; skip when `Rounds >= max_rounds` or the record is
     settled;
   - skip when `LastReviewedSHA == HeadSHA` (already reviewed this head);
   - skip when `LastVerdict == changes_requested` and the round's
     `rvfix-` job is not done (author working);
   - otherwise `RequestReviewMode(..., "bot")` (dedupe makes a repeat
     harmless).
3. Log one line: `review-bot: reconcile: <n> open, <m> requested, <k> skipped`.
4. At most 3 requests per tick, so turning the bot on never floods the
   reviewers.

**Check:** `go test ./internal/plugins/reviewbot/ -run Reconcile` with
an httptest GitHub listing 5 PRs (one draft, one fork, one already
reviewed at its head, two eligible) → 2 requests; with 6 eligible → 3.

### rvb-8 — `docs/review-bot.md`, spec updates, `/settings` help text (driver: local)

**Files:** new `docs/review-bot.md`; `specs/plugin-review-bot.md`,
`specs/review-queues.md`, `specs/github.md`, `specs/github-bridge.md`
(the two events it must receive); the manifest help strings.

**The doc** explains in plain words: what triggers a review, what is
skipped and why (the log reasons), the round loop with the cap, who
fixes (`fix_driver`), how to switch it on (`/settings` → Plugins →
Review bot), the review App (Nathan's step copied from this plan), and
how to read a stuck PR (`pr-<n>.json` fields `Rounds`, `LastVerdict`,
`LastReviewedSHA`).

**Check:** `go test ./specs/` passes; every `Listens` pattern and
setting in the manifest is mentioned in `specs/plugin-review-bot.md`
(add a test in the plugin package that reads the spec file and checks
each setting key appears).

### rvb-9 — live end to end on a throwaway PR (driver: local)

**Steps** (needs Nathan's step done; this spends one or two Sonnet
reviews, which is the point of the card):
1. `/settings` → Plugins → Review bot: on, reviewer sonnet,
   `bot_login` set to the App's real login (`<slug>[bot]`), `max_rounds` 2.
2. Make branch `rvb-live-check` from main with one small deliberate
   bug in a new file `scratch/rvb_check.go` (a function `Add(a, b int)
   int { return a - b }` plus a test that fails), push, open a
   **draft** PR → plugind logs a `draft` skip.
3. Mark it ready (`gh pr ready <n>`) → `requested (sonnet)`; within
   ~10 min the PR shows a review from the App with "Changes requested".
4. An `rvfix-<n>-r1` job appears in the queue on the right driver; let
   it run (or fix by hand and push if the lane is busy) → a
   `synchronize` → round 2 review → "Approved" and a Discord DM.
5. Close the PR without merging and delete the branch. Switch the bot
   back off unless Nathan said to keep it on.
6. Post the outcome: `jarvis-board comment RVB-1 "<rounds, timings, cost from the token ledger>"`.

**Check:** the review appears on GitHub as the App, the fix job ran on
the PR branch, round 2 approved, the PR is closed.

### rvb-10 — follow-up research: why the bot cannot create a repo, and the fix checklist (driver: local)

Nathan mentioned "the bot can make a repo" as a fix he wants. It is not
part of the review loop; this card only finds out and writes it down.

**Steps.**
1. `GH_TOKEN=$(ghapp-token) gh api orgs/ImMakingAJarvis/repos -X POST -f name=jarvis-repo-create-probe -f private=true`
   and record the exact error (expect 403 "Resource not accessible by
   integration").
2. `GH_TOKEN=$(ghapp-token) gh api /installation/repositories --jq '.total_count'`
   and read the App's permissions from
   `gh api /orgs/ImMakingAJarvis/installation` (needs the App JWT; use
   `internal/ghapp` from a tiny `go run` in a temp dir, or ask in the
   doc for Nathan to open the App settings page).
3. Write `docs/github-app-repo-create.md`: the error, the cause (the
   App needs organization permission **Administration: Read and write**
   to create repos, and the installation must be "All repositories" or
   the new repo added after creation), the exact clicks for Nathan, and
   the risk (that permission also allows deleting repos; suggest
   keeping it on the main App only, never the review App).
4. If the probe repo was created, delete it right away
   (`gh api -X DELETE repos/ImMakingAJarvis/jarvis-repo-create-probe`).

**Check:** the doc exists with the recorded error and the checklist;
`go test ./specs/` passes. No permission is changed by this card.
