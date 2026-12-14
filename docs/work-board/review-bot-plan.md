# The PR review bot (RB): a second GitHub App, a verdict, and a loop

Nathan (voice, 2026-12-13): when a PR in `ImMakingAJarvis/ai-agent-build`
is opened as a non-draft or marked "ready for review", and the feature is
switched on, a Sonnet reviewer reviews it. Drafts and PRs still being
worked on are skipped. A reviewer that asks for changes wakes the PR's
author to fix them; the reviewer looks again; three rounds and it is over
to Nathan.

**This is not a new system.** `docs/work-board/plugins-plan.md` (PLG,
merged 2026-12-13, epic **PLG**) already designed the plugin host and
already named this bot as its first plugin:

- **plg-12** writes the trigger — `internal/plugins/reviewbot`, the
  manifest, the filters (draft, fork, author, label, repo), the
  per-head-SHA dedupe, and the call to the existing
  `reviewrequest.RequestReview`.
- **plg-9** makes github-bridge's events persistent and adds
  `internal/githubevent.Parse`.
- **plg-3 / plg-7** put the switch and the plugin's own settings on
  `/settings`, generated from the manifest — no hand-written HTML.
- **plg-5** is the host, `plugind`.
- **plg-11** moves review-sweep's merge listener next to it.

PLG says of this plan, in as many words: *"rb-plan-1 … builds the GitHub
side on top of it: the second GitHub App and Nathan's checklist for it;
the reviewer posting its review on GitHub; the loop: changes requested →
wake the author → review again. That plan extends
`internal/plugins/reviewbot`. It does not add a second trigger or a queue
of its own."* This plan is that GitHub side. It adds **no service, no
queue, no exchange and no scheduler**.

Written against origin/main `2cd2b7f` (2026-12-14). Epic: **RB**, Plane
project "Review bot".

## The frame this fits

Jarvis is an operating system around the AI. One job queue, one
scheduler, slots on any machine — the 4090 box, the iGPU, the M1 Max,
more later. Bots take jobs from the queue and run them in whatever slot
fits. New behaviour arrives as a plugin on the event bus. Nothing gets a
private queue or a private scheduler.

Where this bot sits in that model:

- **It is a plugin, not a service.** The trigger, the loop and the
  reconcile are the one `review-bot` plugin on `plugind`, on the one
  `events` exchange. Switching it off at `/settings` changes nothing else
  about the system.
- **It holds no slot and runs no model.** A review is a job. The plugin
  publishes to `review.<model>` through `reviewrequest.RequestReview` —
  the same call `!review` makes — and the scheduler and the existing
  review workers do the rest. Adding a machine adds slots; the bot does
  not change.
- **The reviewer model is a setting, not a code path.** `reviewer`
  (`sonnet|opus|local`) is one field on the manifest, routed by the
  existing `internal/reviewroute` from `config/review.yaml`. Choosing
  `local` needs no new wiring.
- **The GitHub App is an adapter's credential, not a new adapter.**
  github-bridge stays the one webhook intake; the review App gives the
  system a second *identity* so a review can be posted by someone other
  than the author.

**One honest exception, recorded rather than hidden:** the review queues
(`review.sonnet`, `review.opus`, `review.fable`, `review.local`) are
pre-existing private queues, and this plan keeps using them. Under the
frame they should become jobs on the one queue with a `cloud` placement
(a resourced lease on a CPU slot). That is a migration of the REV build,
not of this bot, and it is listed under *Follow-ups*. The bot does not
add a fifth one.

## What exists today

Facts this plan builds on; all read from the tree on 2026-12-14.

**Reviews today are Plane-only.** `cmd/review-worker` cuts a throwaway
worktree from the bare mirror, runs the `go test`/`go vet` gate, execs
`claude` with a prompt that says *"Post your review as a comment on the
Plane item"* (`cmd/review-worker/worker.go:247-257`), and logs the
output. Nothing is posted to GitHub. A human reads Plane and merges by
hand.

**The request path is shared and idempotent.**
`reviewrequest.Service.RequestReview(ctx, pr, branch, reviewer,
planeItem, head)` saves the record and publishes one message; it returns
an empty job id when a review at the same head is already in flight
(`internal/reviewrequest/reviewrequest.go:73-76`). Callers today:
`!review` (`cmd/jarvis-chat/review.go:136`) and, after plg-12, the
plugin.

**The record is small and already carries most of what the loop needs.**
`reviewstate.Record` (`internal/reviewstate/reviewstate.go:18-42`):
`PR`, `Branch`, `Head`, `AuthorModel`, `ReviewerModel`, `Token`,
`AuthorStamp`, `ReviewerStamp`, `Rounds`, `OpenPoints`, `PlaneItem`,
`Held`, `TurnPushed`, `SettledAt`, `SettledBy`. `Rounds` is read by the
five-minute check (`internal/reviewsweep/next.go:101`: at the cap it
returns `ActionAskNathan`) but **nothing writes it yet**.

**Waking an author is solved, once.** `internal/reviewmerge` treats a
merge as the approval: it settles the record and records
`rev-<pr>-…` as a result on every waiting job whose `WaitOn` names that
prefix, then wakes them — exactly as a reviewer answer would. The corr
prefix helper is `reviewmerge.CorrsFor(pr)`. `review-sweep` also
enqueues `reviewturn.AuthorJob(r)` (`cmd/review-sweep/main.go:79`) when
the record's token is the author's.

**The guardrails exist and have no callers.** `internal/reviewauto`:
`CanOpen`/`CanStart` (the open-PR cap under full auto), `Rate`/
`NeedsReview` (the diff's risk rating, floored by
`sensitive_paths`), `AddSpend`/`OverCap`/`MonthKey` and the two notice
texts. `config/review.yaml` already carries `max_rounds: 3`,
`month_cap_usd: 10`, `max_open_prs: 2`, `max_open_points: 10`,
`merge_allow: []`, the reviewer table and the sensitive-path list.

**The GitHub identity is one App.** `/usr/local/bin/ghapp-token` mints
an installation token for `GHAPP_ORG` from `$GHAPP_CONF/env`
(`GHAPP_ID`, `key.pem`) and caches it in `$GHAPP_CONF/token.cache`.
`GHAPP_CONF` overrides the directory, so **a second App needs no change
to that script** — only a second conf directory. The current installation
(`173893356`) has actions, contents, metadata, workflows,
agent_secrets, pull_requests.

**The reviewer containers can push.** `docker-compose.yml:580-593`
mounts `/home/agent/.gitconfig:ro` — whose credential helper shells out
to `ghapp-token` — and `/home/agent/.config/ghapp:ro`, the main App's
key. The reviewer's prompt tells it to commit fixes on the PR branch.
That is exactly what Nathan's safety rule now forbids.

**Repo creation is broken and diagnosed.** `docs/github-access.md`
("Repo creation — tested 2026-12-12"): the App *declares*
`repository_creation: write` but the installation was never granted it,
so `POST /orgs/ImMakingAJarvis/repos` is a 403, and the App is not
installed on `buildjarvis` at all. The fix is an org-owner re-accept of
the permission set. Same checklist shape as the second App, so it rides
along as card rb-9.

## Design

### 1. The second identity: the `jarvis-review-bot` App

GitHub will not let a PR's author approve its own PR, and our own App is
the author of every PR the agent opens. So the review is posted by a
**second GitHub App**, and GitHub Apps cannot be *requested* as
reviewers — the review is posted through the API
(`POST /repos/{owner}/{repo}/pulls/{number}/reviews`).

The App's permission set is the safety rule, expressed where GitHub
enforces it rather than in a prompt:

| permission | value | why |
|---|---|---|
| Pull requests | **Read and write** | post the review and the comments |
| Contents | **Read-only** | read the diff; **cannot push** |
| Metadata | Read-only | mandatory |
| everything else | **None** | no actions, no secrets, no administration |

Repository selection: **only select repositories** → `ai-agent-build`.
Webhooks: **off** — github-bridge already receives the repo's events,
and a second webhook is a second thing to keep true.

Nathan creates and installs the App; the agent never sees a key in the
repo. The checklist is below and is also card rb-1's deliverable
(`docs/review-bot-app.md`).

The token reaches code through the existing script and a second conf
directory:

    ~/.config/ghapp-review/env        # GHAPP_ID=…, GHAPP_ORG=ImMakingAJarvis
    ~/.config/ghapp-review/key.pem   # 0600, agent-owned
    ~/.config/ghapp-review/token.cache

    GHAPP_CONF=$HOME/.config/ghapp-review /usr/local/bin/ghapp-token

plus a two-line wrapper, `scripts/ghapp-review-token`, that sets
`GHAPP_CONF` and execs it. Nothing is cached in the repo; the cache file
is per-conf, so the two Apps never collide.

### 2. The verdict: a file, not a prompt prayer

Today the reviewer's output goes to a log. For the loop to work the
verdict has to be machine-readable. The reviewer writes one JSON file
and the worker posts it:

```json
{
  "event": "COMMENT | APPROVE | REQUEST_CHANGES",
  "body": "markdown, what a human reads on the PR",
  "comments": [{ "path": "cmd/x/main.go", "line": 42, "body": "…" }],
  "head": "the SHA the reviewer looked at",
  "open_points": 2
}
```

- The path is `$JARVIS_VERDICT_FILE`, an absolute path under a mounted
  host dir (`/var/lib/jarvis/review-verdicts`, key `pr-<n>-<head>.json`)
  — never inside the worktree, so the review never dirties the branch.
- The worker reads it **after** `claude` exits, validates it (event in
  the set, body ≤ 65 536 bytes, every comment's path in the diff and its
  line within it, `head` equal to the head it was given), and only then
  posts. A missing or invalid file posts nothing and is logged as a
  failed review; the five-minute check revives it as it does today.
- `open_points` lands on the record's existing `OpenPoints`, so the
  five-minute check's `ActionAskNathan` at `max_open_points` starts
  working — another guardrail that had no writer.

The prompt changes from *"Post your review as a comment on the Plane
item"* to *"Write your verdict to `$JARVIS_VERDICT_FILE`, and post it as
a comment on the Plane item too"* — Plane stays, because the reviewer
flow and the board mirror read it.

### 3. Read-and-comment only

Nathan's rule, made structural:

- **No push.** The reviewer image stops mounting the main App
  (`/home/agent/.config/ghapp`) and the host `.gitconfig` whose helper
  mints its token; it mounts the **review** conf read-only and sets
  `GIT_CONFIG_GLOBAL` to a container gitconfig with no credential
  helper. Even if the model tried, `git push` has no credential.
- **No code execution from the PR.** The `go test`/`go vet` gate runs on
  the PR's own code. For a bot-triggered review that is untrusted input
  to a shell, so **the gate is off** on that path. It stays on for a
  manual `!review`, which Nathan asks for by name.
- **Act on two authors, never forks, never drafts.** plg-12's filters,
  unchanged: the base repo is the configured `repo`, the head repo is
  not a fork, the author is in `authors` (default
  `["Nathan219", "thisappismakingajarvis[bot]"]`), and the PR is not a
  draft.

The message gains two fields so both paths coexist:

| field | bot review | manual `!review` |
|---|---|---|
| `source` | `bot` | `manual` (default) |
| `post` | `true` | `false` |
| gate | off | on, as today |
| push | impossible | as today |

`source=manual, post=false` is today's behaviour byte for byte, so
landing this plan changes nothing until Nathan flips the switch.

### 4. The loop

```
author opens PR (non-draft) ──github.pull_request──▶ review-bot plugin
                                                        │ filters, dedupe
                                                        ▼
                                    RequestReview → review.<model> → reviewer
                                                        │ writes verdict
                                                        ▼
                                    worker posts the review  ◀── review App
                                                        │
                    github.pull_request_review ◀────────┘
                                │
              ┌─────────────────┼──────────────────┐
        APPROVED          CHANGES_REQUESTED      COMMENTED
              │                 │                  │
           settle it      rounds < max ?        nothing —
           (reviewmerge   yes → wake author    a comment is
            already owns   (parked on the      not a verdict
            the merge)     corr → Wake; else
                           Ingest AuthorJob)
                                │
                          author pushes a fix
                                │
                    github.pull_request (synchronize)
                                │
                          review again …
                                │
                    rounds ≥ max → stop, hand to Nathan
```

Every step is idempotent on a stable key — the review id for the wake,
the head SHA for the request — because the bus is at-least-once and
github events are only persistent from plg-9.

**Waking the author.** The record gains `AuthorJob`. Resolution order,
in `internal/reviewturn`:

1. `rec.AuthorJob` set and the job still live → `RecordResult` + `Wake`
   on its `rev-<pr>-…` corr, the `reviewmerge` mechanism reused.
2. Otherwise `store.List()` for a job whose `Branch` equals the PR's
   head branch and which is not done/failed/skipped; if it is parked,
   wake it the same way.
3. Otherwise `store.Ingest(reviewturn.AuthorJob(rec))` — a fresh round
   on the PR's branch, which is what review-sweep already does.

**The round cap.** `Rounds` is written by the worker when it posts
(`Rounds++`, `PostedAt`, `PostedEvent`, `ReviewID`, `OpenPoints`,
`Head`). At `Rounds ≥ max_rounds` the plugin does **not** wake the
author: one Discord DM (`<data>/plugins/review-bot/capped-<pr>` as the
marker, so a replay sends no second DM), a comment on the record's Plane
item through `Env.BoardComment`, and the record is left for Nathan. The
five-minute check's existing `ActionAskNathan` agrees.

**Two writers, one file.** The worker (a container) and the plugin
(plugind) both write `pr-<n>.json`. `reviewstate.Save` is an atomic
rename but not a locked read-modify-write, so a simultaneous write loses
an update. Card rb-3 adds `reviewstate.Update(dir, pr, func(*Record)
error)` — an `flock` on `<dir>/pr-<n>.lock` around load-modify-save —
and both callers use it.

### 5. Settings and the switch

**No hand-written HTML.** PLG's plg-7 renders `/settings`' Plugins
section from each manifest; plg-3 adds the `plugins` key to
`settings.json` and makes the whole-form `PUT /api/settings` keep it.
The bot's settings are its manifest's fields:

| field | type | default | what |
|---|---|---|---|
| `reviewer` | enum `sonnet\|opus\|local` | `sonnet` | the reviewer |
| `max_rounds` | int 1–5 | 3 | the cap |
| `authors` | strings | `["Nathan219","thisappismakingajarvis[bot]"]` | who may be reviewed |
| `repo` | string | `ImMakingAJarvis/ai-agent-build` | the repo |
| `label` | string | `review-bot` | see below |

`DefaultEnabled: false` — the bot starts off, as PLG decided, and Nathan
turns it on.

**One label field, doing both jobs.** PLG's plg-12 declares
`require_label`: when set, a PR must carry it to be reviewed. Nathan's
ask is the other direction — a label that *requests* a review. One field
covers both: **`label`** — empty means no label is needed; when set, a
PR is reviewed only if it carries the label, and the `labeled` action
triggers a review. Card rb-8 renames plg-12's `require_label` to `label`
and adds the `labeled` trigger.

### 6. The reconcile

plg-12 leaves `sched.hourly.tick` as a log line, because listing open
PRs needs GitHub credentials. This plan brings them. Each tick the
plugin lists open PRs with the review App, applies the same filters, and
requests a review for any that should have one but have no live record
at their head — at most `reconcile_batch` (default 5) per tick, so a
backlog drains over hours instead of firing fifty reviews at once. This
is also what covers a PR whose `pull_request` event was lost: the bus is
at-most-once per subscriber.

### 7. Specs

Every card updates the spec of everything it touches, in the same PR:

| spec | what changes |
|---|---|
| `specs/github.md` | the second App, its permissions, `ghapp-review-token`, the conf layout |
| `specs/review-queues.md` | the post step, the verdict file, the gate and push change, the new message fields |
| `specs/plugin-review-bot.md` (plg-12) | the review handler, the cap, the label trigger, the reconcile |
| `specs/plugind.md` (plg-5) | the review conf mount, the verdicts mount |
| `specs/dashboard.md` | the Plugins section showing the bot's switch and state (plg-7) |
| `docs/github-access.md` | the repo-creation fix (rb-9) |

`go test ./specs/` fails if a card adds a service, a unit or a `cmd/`
package without one.

## Nathan's checklist — the review App

One-time, ~5 minutes, no secrets in the repo. Card rb-1 turns this into
`docs/review-bot-app.md` and verifies each step.

1. **New App.** github.com → your avatar → *Settings* → *Developer
   settings* → *GitHub Apps* → *New GitHub App*.
   - Name: `jarvis-review-bot`. Description: "Posts PR reviews for
     Jarvis." Homepage: leave blank.
   - **Uncheck** "Active" (no webhook — github-bridge already has one).
2. **Permissions** (Repository permissions):
   - *Pull requests*: **Read and write**
   - *Contents*: **Read-only**
   - *Metadata*: Read-only (chosen for you)
   - everything else: **No access**
   - *Where to hook*: not applicable (webhooks off).
3. **Where this App can be installed:** *Only select repositories* →
   `ai-agent-build`.
4. **Create app**, then open it and note the **App ID**.
5. **Generate a private key** (*Generate a private key*), which
   downloads a `.pem`.
6. **Install it:** App page → *Install App* → install on
   `ImMakingAJarvis/ai-agent-build`.
7. **Hand the key to the agent** (it stays outside git):

       sudo install -m 600 -o agent -g agent ~/Downloads/jarvis-review-bot.*.private-key.pem \
            /home/agent/.config/ghapp-review/key.pem
       # then /home/agent/.config/ghapp-review/env:
       #   GHAPP_ID=<app id>
       #   GHAPP_ORG=ImMakingAJarvis

   Never paste the key into Discord, a PR, a note or a setting.
8. **Tell the agent** ("the review App is installed") and it runs the
   verification in rb-1: a token mints, the permissions are the table
   above, and a **test review** posts and is dismissed.

Step 8's test review is posted to a throwaway PR the agent opens and
closes, so the loop is proven before the switch goes on.

## Jobs

**Every card:**
- Read the spec of every service you touch (`specs/`) and update it in
  the same PR.
- `go build ./... && go vet ./... && go test ./...` passes.
- One PR per card.
- The PR body has an `## Impact checked` section
  (`jarvis-impact --base origin/main`).
- A card that deploys runs the deploy command its spec names, then
  confirms the running thing is the new one.

**Drivers:** every card runs on the local model. None benchmarks,
restarts or swaps the brain. rb-10's live check runs a Sonnet review —
named here, which is the cloud opt-in. rb-1 and rb-9 need Nathan for the
GitHub side; the agent prepares everything else.

**Never** put a token, a key or a `.env` value into a post, a setting, a
log line or a note.

| id | driver | depends | title |
|---|---|---|---|
| rb-1 | local | – | the second GitHub App: conf dir, wrapper, checklist doc, spec |
| rb-2 | local | rb-1 | `internal/ghreview`: the review App's GitHub client |
| rb-3 | local | – | `reviewstate`: locked `Update`, the loop's fields |
| rb-4 | local | rb-2,rb-3 | the verdict contract and the worker's post step |
| rb-5 | local | rb-4 | read-and-comment: no credential, no gate on the bot path |
| rb-6 | local | rb-3,plg-12 | plugin: `pull_request_review` → wake the author |
| rb-7 | local | rb-6 | the round cap and the hand-over to Nathan |
| rb-8 | local | rb-6,plg-12 | the `label` trigger and the hourly reconcile |
| rb-9 | local | rb-1 | the App permission re-accept (repo creation) + `docs/github-access.md` |
| rb-10 | local | rb-4…rb-8,plg-7,plg-9 | live end to end: a real PR through three rounds |

---

### rb-1 — the second GitHub App: conf, wrapper, checklist (driver: local)

**Files:** `scripts/ghapp-review-token` (new, executable),
`docs/review-bot-app.md` (new — Nathan's checklist, steps 1–8 verbatim
plus the verification commands), `specs/github.md` (the second App: its
id, permissions, conf path, what it can and cannot do),
`scripts/install_ghapp_review.sh` (new — creates
`~/.config/ghapp-review`, 0700, installs the wrapper to
`/usr/local/bin`, and **refuses to write `key.pem`**: it prints the
`install -m 600` line for Nathan to run with the downloaded file).

**Behaviour.** `ghapp-review-token` is two lines:

```bash
#!/usr/bin/env bash
set -euo pipefail
export GHAPP_CONF="${GHAPP_CONF:-$HOME/.config/ghapp-review}"
exec /usr/local/bin/ghapp-token
```

No change to `ghapp-token` itself — it already honours `GHAPP_CONF`, and
its cache is per-conf, so the two Apps cannot collide.

**Check:** `bash -n scripts/ghapp-review-token scripts/install_ghapp_review.sh`;
`go test ./...` still green. With no key installed,
`scripts/ghapp-review-token` fails with a message naming the missing
file and does not fall back to the main conf — assert that by running it
with `GHAPP_CONF` pointed at an empty temp dir and checking the exit code
and that `~/.config/ghapp/token.cache` is unchanged.

**Verify live (needs Nathan at step 7):**

    GHAPP_CONF=$HOME/.config/ghapp-review /usr/local/bin/ghapp-token | wc -c
    # > 40 characters, and the token differs from `ghapp-token`'s
    GH_TOKEN=$(GHAPP_CONF=$HOME/.config/ghapp-review /usr/local/bin/ghapp-token) \
      gh api repos/ImMakingAJarvis/ai-agent-build/installation \
      --jq '[.permissions | to_entries[] | select(.value != "none") | .key]'
    # expect exactly: contents, metadata, pull_requests
    # and contents must be "read", pull_requests "write"

If the permissions are not that set, stop and say so on Discord — do not
proceed to rb-2.

### rb-2 — `internal/ghreview`: the review App's GitHub client (driver: local)

**Files:** new `internal/ghreview/ghreview.go`, `ghreview_test.go`,
`testdata/review-created.json`; `specs/github.md`.

**API:**

```go
type Client struct { Repo string; BaseURL string; Token func() (string, error) }
// Token shells out to ghapp-review-token (or reads GHREVIEW_TOKEN in tests).

type Review struct { Event, Body string; Comments []Comment }
type Comment struct { Path string; Line int; Body string }

func (c *Client) CreateReview(ctx context.Context, pr int, r Review) (id string, state string, err error)
func (c *Client) PR(ctx context.Context, pr int) (PRInfo, error)   // head sha, ref, draft, author, fork, labels, merged
func (c *Client) ListOpenPRs(ctx context.Context, max int) ([]PRInfo, error)
func (c *Client) Reviews(ctx context.Context, pr int) ([]PostedReview, error)
```

`CreateReview` POSTs `/repos/<repo>/pulls/<n>/reviews` with
`event`, `body` and `comments`. `BaseURL` defaults to
`https://api.github.com` and is overridden in tests by an `httptest`
server. Every error names the status and the response's `message` field,
never the token. A 422 ("Unprocessable Entity") is returned as a typed
error the caller can log without retrying — a review body that GitHub
rejects will not succeed on a second attempt.

**Check:** `go test ./internal/ghreview/` — a table over an httptest
server: create ok, 401, 403 (no permission), 404 (no such PR), 422, a
review with comments, `ListOpenPRs` paging, `PR` parsing a fixture from
`testdata/`. `go test ./internal/ghreview/ ./specs/`.

### rb-3 — `reviewstate`: locked update and the loop's fields (driver: local)

**Files:** `internal/reviewstate/reviewstate.go`,
`internal/reviewstate/update.go` (new), `reviewstate_test.go`.

**New fields on `Record`** (all `omitempty`, so existing files decode
unchanged):

```go
AuthorJob   string // the job id of the round that opened the PR
Source      string // "bot" | "manual" — how the review was requested
PostedAt    string // RFC3339, when the review was posted to GitHub
PostedEvent string // APPROVE | REQUEST_CHANGES | COMMENT
ReviewID    string // GitHub's review id, the wake's idempotency key
WokenReviewID string // the review id the author was already woken for
VerdictPath string // where the verdict file was written
```

**`Update(dir string, pr int, fn func(*Record) error) error`** —
`flock(LOCK_EX)` on `<dir>/pr-<n>.lock`, `Load`, `fn(&rec)`, `Save`,
unlock. A missing record is `os.ErrNotExist`, as `Load` is today. The
lock file is created 0644 and is not the record.

**Check:** `go test ./internal/reviewstate/` — `Update` on a missing
record returns `ErrNotExist` and writes nothing; two concurrent `Update`
calls on one PR (a goroutine each doing `Rounds++`) both land (final
`Rounds == 2`), run 50× with `-race`; an old record without the new
fields decodes with them empty; `Save` still writes 0600.

### rb-4 — the verdict contract and the worker's post step (driver: local)

**Files:** `internal/reviewverdict/verdict.go` (new: the struct,
`Parse(b []byte) (Verdict, error)`, `Validate(v, diffFiles []string,
head string) error`), `verdict_test.go`, `testdata/`;
`cmd/review-worker/worker.go` (the post step and the prompt);
`cmd/review-worker/worker_test.go`; `specs/review-queues.md`.

**Behaviour.**
1. `queue.Message.Payload` gains `source` (`bot`|`manual`, default
   `manual`) and `post` (`true`|`false`, default `false`).
2. The worker sets `JARVIS_VERDICT_FILE=<verdicts>/pr-<n>-<head>.json`
   in the `claude` environment and appends to the prompt: *"Write your
   verdict as JSON to `$JARVIS_VERDICT_FILE` — keys `event`
   (COMMENT|APPROVE|REQUEST_CHANGES), `body`, `comments`
   (`path`/`line`/`body`), `head`, `open_points`. Do not push."* The
   Plane sentence stays.
3. After `claude` exits: parse and validate. `head` must equal the head
   the job was given; every comment's `path` must be in the diff and its
   `line` within the file's new length. Invalid → log
   `review-worker: PR <n> verdict invalid: <why>`, post nothing, return
   the error so the delivery nacks.
4. When `post` is true: `ghreview.CreateReview`, then
   `reviewstate.Update` — `PostedAt`, `PostedEvent`, `ReviewID`,
   `OpenPoints`, `Rounds++`, `Head`, `VerdictPath`. Log
   `review-worker: PR <n> review <event> posted (<review id>)`.
5. When `post` is false: today's behaviour exactly — log, no GitHub
   call, no `Rounds++`.
6. The gate (`defaultGate`) runs only when `source` is `manual`.

**Check:** `go test ./internal/reviewverdict/ ./cmd/review-worker/` —
verdict parse/validate table (bad event, empty body, a comment path not
in the diff, a line past the end, a stale head); with a fake `ghreview`
and a fake store: `post=true` posts once and bumps `Rounds`, `post=false`
posts nothing and leaves `Rounds`, an invalid verdict posts nothing and
errors, the gate does not run on `source=bot`.

### rb-5 — read-and-comment: no credential, no gate (driver: local)

**Files:** `docker-compose.yml` (the four review services),
`docker/review/Dockerfile`, `cmd/review-worker/compose_test.go`,
`specs/review-queues.md`, `docker/review/gitconfig-nocred` (new).

**Behaviour.**
- The reviewer images mount `/home/agent/.config/ghapp-review:ro`
  instead of `/home/agent/.config/ghapp:ro`, and **stop** mounting
  `/home/agent/.gitconfig:ro`; instead
  `GIT_CONFIG_GLOBAL=/etc/jarvis/gitconfig-nocred`, a file with
  `[safe] directory = *` and **no** `credential.helper`.
- `docker/review/Dockerfile` copies it to `/etc/jarvis/gitconfig-nocred`.
- The prompt loses *"If you change code, commit your changes on that same
  branch"* — replaced by *"Do not push. Post your findings; the author
  fixes them."*
- `TestComposeReviewNoGPU` stays; add `TestComposeReviewNoMainAppKey`:
  no review service block mounts `/home/agent/.config/ghapp` or
  `/home/agent/.gitconfig`.

**Check:** `go test ./cmd/review-worker/`; then live, inside the
container —

    docker exec jarvis-review-sonnet git config --global --get credential.helper   # empty
    docker exec jarvis-review-sonnet git push --dry-run origin HEAD:refs/heads/x   # fails: no credential

**Deploy:** `docker compose build review-sonnet review-opus
review-fable review-sweep && docker compose up -d review-sonnet
review-opus review-fable review-sweep`; confirm fresh `Created`
timestamps and the startup log line.

### rb-6 — plugin: `pull_request_review` wakes the author (driver: local)

**Files:** `internal/plugins/reviewbot/reviewbot.go` (extend plg-12's),
`reviewbot_test.go`; new `internal/reviewturn/author.go`
(`FindAuthor(store *agentjob.Store, rec reviewstate.Record) (string,
error)`); `specs/plugin-review-bot.md`.

**Behaviour.** For `github.pull_request_review`:
1. `githubevent.Parse`; ignore anything but action `submitted`.
2. `reviewstate.Load`. No record → log `no record for PR <n>`, return
   nil. Settled (`SettledAt != ""`) → log, return nil.
3. `rec.WokenReviewID == <this review's id>` → log `dup`, return nil.
4. `reviewstate.Update`: `WokenReviewID = <id>`.
5. Resolve the author with `FindAuthor` (record's `AuthorJob`, else a
   live job on the branch, else empty) and:
   - a live parked job → `RecordResult(id, reviewmerge.CorrsFor(pr)+…,
     "changes requested on PR #<n> by <reviewer>")` then `Wake`;
   - otherwise `Env.Enqueue(reviewturn.AuthorJob(rec))`.
   Log `review-bot: PR <n> changes requested — author <job|new> woken`.
6. `APPROVE` → log `review-bot: PR <n> approved`, return nil. The merge
   settles the record; `reviewmerge` already owns that.
7. `COMMENTED` → log, return nil. A comment is not a verdict.
8. `Source != "bot"` → log `manual review, no wake`, return nil. The
   mailbox path (`jarvis-review.sh`) already parks and wakes its own
   author; waking twice would run two rounds on one branch.

`FindAuthor` walks `store.List()` and returns the newest job whose
`Branch` equals `rec.Branch` and whose status is not done/failed/skipped;
`rec.AuthorJob` wins when it is set and still live.

**Check:** `go test ./internal/plugins/reviewbot/ ./internal/reviewturn/`
— fixture table: a `changes_requested` with a parked author wakes it once
and a replay does not; with no parked job it enqueues one AuthorJob;
`approved` wakes nothing; `commented` wakes nothing; a manual review
wakes nothing; a settled record wakes nothing. `FindAuthor` prefers
`AuthorJob`, falls back to the branch, returns empty when nothing is
live.

### rb-7 — the round cap and the hand-over (driver: local)

**Files:** `internal/plugins/reviewbot/reviewbot.go`,
`reviewbot_test.go`; `specs/plugin-review-bot.md`.

**Behaviour.** Before waking (rb-6 step 5), if
`rec.Rounds >= max_rounds` (the manifest's setting, default 3):
- do not wake;
- if `<data>/plugins/review-bot/capped-<pr>` does not exist, send one
  `Env.Notify`: *"PR #<n>: <max> review rounds, over to you."* and create
  the marker;
- if `rec.PlaneItem != ""`, `Env.BoardComment(rec.PlaneItem, …)` — the
  same text, so the board carries it too;
- `reviewstate.Update`: leave `Rounds` alone, set nothing new;
- log `review-bot: PR <n> at the round cap — handed to Nathan`.

The marker is the idempotency key: a second event, a redelivery or a
reconcile sends no second DM. Toggling the switch off and on does not
clear it; only deleting the file (or a new PR) does. State that in the
spec, because "why did nothing happen" is the question this will get.

**Check:** `go test ./internal/plugins/reviewbot/` — at `Rounds == 3` a
`changes_requested` wakes no job, sends one Notify, creates the marker;
a second event sends no second Notify and no second BoardComment; at
`Rounds == 2` it wakes normally.

### rb-8 — the label trigger and the hourly reconcile (driver: local)

**Files:** `internal/plugins/reviewbot/reviewbot.go`,
`reviewbot_test.go`, `internal/plugins/reviewbot/manifest.go` (rename
plg-12's `require_label` → `label`, help text updated);
`internal/ghreview` (already has `ListOpenPRs`);
`specs/plugin-review-bot.md`, `docs/plugins.md`.

**Behaviour.**
- **`labeled`.** For `github.pull_request` action `labeled` whose
  `label.name` equals the `label` setting: apply the same filters as
  plg-12 and request the review. Any other label → log `unrelated
  label`, return nil. When `label` is empty the action is ignored
  entirely, so a repo with no convention fires nothing.
- **`require_label` semantics kept.** When `label` is set, a
  `ready_for_review`/`opened` PR without it is skipped with reason
  `label` — plg-12's rule, one field instead of two.
- **Reconcile.** `sched.hourly.tick`: `ghreview.ListOpenPRs(100)`, apply
  the filters, and for each PR with no live record at its head call
  `RequestReview`. At most `reconcile_batch` (a new manifest field, int
  1–20, default 5) per tick, oldest PR first. Log one line:
  `review-bot: reconcile <n> open, <m> requested, <k> skipped`. A tick
  with the switch off acks and drops (the host's rule), so turning the
  bot on never reviews a backlog.

**Check:** `go test ./internal/plugins/reviewbot/` — `labeled` with the
right label requests one review; the wrong label does nothing; an empty
`label` setting ignores the action; a PR without the required label is
skipped; the reconcile requests at most `reconcile_batch`, prefers the
oldest, and skips a PR that already has a live record at its head.

### rb-9 — the App permission re-accept: repo creation (driver: local)

Nathan mentioned the "bot can make a repo" fix alongside this job. It is
diagnosed in `docs/github-access.md` and is **not** part of the review
bot — but it is the same checklist shape (org owner re-accepts an App's
permissions), so it rides along rather than becoming a card of its own
later.

**Files:** `docs/github-access.md` (the fix, and the verification),
`docs/review-bot-app.md` (a cross-reference), `specs/github.md`.

**The fix, for Nathan:** org `ImMakingAJarvis` → *Settings* →
*GitHub Apps* → *Configuration* → **ThisAppIsMakingAJarvis** → the
pending-permissions banner → *Grant new permissions* (or re-save the
permission set from the App's own page, which forces the same prompt).
The App declares `repository_creation: write`; the installation
`173893356` was never granted it. For `buildjarvis` separately: install
the App on that org, which is a different fix and a different decision
(`docs/github-access.md` "Invariants" — the write set stays
{Nathan, app}).

**Check (after Nathan):**

    GH_TOKEN=$(ghapp-token) gh api repos/ImMakingAJarvis/repos -X POST \
      -f name=jarvis-perm-probe -f private=true -f auto_init=false
    # 201 → the fix worked; then DELETE the probe repo
    # 403 → still not granted; say so on Discord with the response

The probe repo is created and deleted by the agent only after it exists;
never leave a probe behind.

### rb-10 — live end to end (driver: local; runs a Sonnet review)

The one card that proves the whole loop on the running system. Nothing
below is done from a test.

1. Deploy: `plugind` (plg-5), the review services (rb-5), the dashboard.
   Confirm each is the new build.
2. `/settings` → Plugins → **review-bot**: the switch and the five
   fields render from the manifest, no hand-written HTML. Set
   `reviewer=sonnet`, `max_rounds=2` (two, so the cap is cheap to
   reach), `label` empty. Save. Reload the page: the values persisted —
   this is also the check that plg-3's whole-form PUT keeps the
   `plugins` key.
3. Open a throwaway PR from a branch that changes one Go file and adds
   one deliberate bug (an off-by-one a reviewer should catch). Let it
   leave draft.
4. `docker logs jarvis-plugind` shows
   `review-bot: #<n> requested (sonnet)`; `jarvis-review-sonnet` picks
   it up; the verdict file appears under
   `/var/lib/jarvis/review-verdicts/`; GitHub shows the review posted by
   **jarvis-review-bot**, not by the agent App.
5. The `pull_request_review` event comes back: plugind logs
   `changes requested — author … woken`, and the author job runs on the
   PR's branch and pushes a fix.
6. `synchronize` → a second review. With `max_rounds=2`, the next
   `changes_requested` logs `at the round cap — handed to Nathan`, sends
   one DM, posts one Plane comment, and wakes nobody.
7. Confirm the marker file exists and that replaying the event sends no
   second DM.
8. Confirm the safety rules held: `docker exec jarvis-review-sonnet git
   push --dry-run …` still fails; the gate did not run on the bot review
   (no `gate` line in the log); the PR was never pushed to by the
   reviewer.
9. Switch the bot **off** again unless Nathan says to keep it on. Close
   the throwaway PR, delete the branch, delete the verdict files and the
   marker.

**Record what you saw, not what you expected.** Every line above is a
log line or a GitHub fact; if one did not happen, the card is not done.

## Decisions taken in this plan (say so if you disagree)

- **The bot is PLG's plugin, extended.** No second trigger, no new queue,
  no new service, no new exchange. plg-12's manifest and filters stand.
- **A second GitHub App, not a second user.** The App's permissions
  (pull_requests write, contents read) are the safety rule enforced by
  GitHub, not by a prompt.
- **The reviewer never pushes, ever** — including on a manual `!review`.
  This retires the REV build's "the reviewer commits its fixes on the
  PR branch" behaviour; the author job does the fixing. It follows
  Nathan's read-and-comment rule, but it is a change to shipped
  behaviour, so it is called out here.
- **The gate is off on the bot path, on for a manual review.** Running
  `go test` on a PR's code is code execution from the PR.
- **The verdict is a file the worker validates**, not text scraped from
  the model's output.
- **One `label` field** replaces plg-12's `require_label`: empty = no
  label needed, set = required *and* triggering.
- **`reviewsonnet` is the default reviewer**, `max_rounds` 3, and the
  bot starts **off**.
- **Plane keeps its comment.** The GitHub review is added, not moved.
- **The review queues stay as they are.** They are pre-existing private
  queues; migrating them onto the one queue is a REV follow-up, not this
  plan.

## Follow-ups (listed, not scheduled)

- **The review queues on the one queue.** `review.<model>` becomes a job
  on the agent queue with a `cloud` placement, so a reviewer runs in
  whatever CPU slot exists — including on the M1 Max. `reviewroute`
  already maps reviewer → queue; the mapping would become reviewer →
  placement.
- **`internal/reviewauto` gets its callers.** `CanStart`/`CanOpen` (the
  open-PR cap), `Rate`/`NeedsReview` (the risk rating, floored by
  `sensitive_paths`) and `OverCap` (the month's spend) are written,
  tested and unused. The bot is the natural place: a PR touching a
  sensitive path gets a stronger reviewer, and a month at the cap stops
  requesting cloud reviews. Needs a writer for `Spend` — the token
  ledger already counts tokens, so this may be a read rather than a new
  counter.
- **Repo creation** (rb-9) and the `buildjarvis` install decision.
- **Branch protection** (`docs/github-access.md`, "Pending"): once the
  bot can approve, a rule requiring one review becomes structural. Check
  first whether a GitHub App's approval satisfies it.
- **`Rounds` was never written** before this plan; the five-minute
  check's cap branch was dead code. rb-4 gives it a writer — worth
  watching the revival log for a week afterwards, because a revival line
  is a bug and not noise to delete.