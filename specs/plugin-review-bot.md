---
id: plugin-review-bot
name: Review bot plugin (review-bot)
summary: The opt-in plugin that requests a review on ready PRs, wakes the author when the bot asks for changes, and hands an approved PR to the owner.
group: agent
kind: cli
status: optional
compose: []
units: []
binaries: []
ports: ["— (no listener)"]
docs: [docs/work-board/review-bot-plan.md, docs/work-board/plugins-plan.md, docs/plugin-contract.md]
depends_on:
  - to: github
    why: "the trigger and the loop read github.pull_request / github.pull_request_review deliveries from github-bridge"
  - to: rabbitmq
    why: "the review request is published on review.<model> and the fix job lands on the agent job queue"
  - to: discord
    why: "the cap DM and the approval DM go to the owner through the host's Notify"
  - to: review-queues
    why: "the request is the same one '!review' makes; the reviewer models come from config/review.yaml"
  - to: agent-run
    why: "the rvfix fix job is picked up by the job loop and run on its driver"
---

## Purpose

The PR review bot (epic RB, `docs/work-board/review-bot-plan.md`). One
plugin on the plugin host (`plugind`, plg-5), on the one `events`
exchange, no service of its own and no queue of its own. It is the
GitHub side of the loop Nathan described: a ready PR in an
allow-listed repo gets a review; a reviewer that asks for changes wakes
the author to fix them; three rounds and it is over to Nathan.

It is opt-in — `DefaultEnabled: false` — until Nathan switches it on at
`/settings` (plg-3/plg-7 render the settings from the manifest).

## Interfaces

- **Listens on** `github.pull_request` and `github.pull_request_review`
  (the routing keys github-bridge publishes), parsed by
  `internal/githubevent.Parse`, and on `sched.hourly.tick` — the tick
  `cmd/sched-tick` publishes on every hour boundary, which carries no
  pull_request payload and goes straight to the reconcile (rvb-7).
- **Requests a review** through `reviewrequest.Service.RequestReviewMode`
  — the same call `!review` makes — always in mode `bot` (rvb-5).
- **Queues a fix job** (`rvfix-<pr>-r<round>`, class build, priority
  500) on the one agent job queue through `plugin.Env.Enqueue`.
- **DMs the owner** through `plugin.Env.Notify` at the daily review cap,
  at the review round cap, and once per head when the bot approves.
- Reads the job queue read-only (`agentjob.Store.List`) to find the job
  that wrote a branch.
- **Lists open PRs** (`ghreview.Client.ListOpenPRs`) on the hourly tick,
  with an installation token minted by `internal/ghapp` for the review
  App, and asks for the review of every PR that passes the event path's
  filters (`reviewrequest.RequestReviewMode(..., "bot")`).

## Configuration

Plugin settings (`/settings`, from the manifest):

| key | type | default | what it does |
| --- | --- | --- | --- |
| `repos` | string list | `ImMakingAJarvis/ai-agent-build` | the allow-list; an empty list reviews nothing |
| `reviewer` | enum | `sonnet` | the reviewer queue the request lands on |
| `max_reviews_per_day` | int | 5 | review requests per UTC day; at the cap the owner is DM'd once per PR |
| `dm_chat_id` | string | (empty) | reserved: the DM target; empty means the host's owner DM |
| `bot_login` | string | `jarvis-review-bot[bot]` | the login the review App posts as; a review from anyone else is skipped `not-bot` |
| `fix_driver` | enum | `same` | who fixes a PR after changes are requested: the driver that wrote it (`same`), or always `local` |
| `authors` | string list | `Nathan219`, `thisappismakingajarvis[bot]` | logins the hourly reconcile reviews; an empty list lets any author through |
| `require_label` | string | (empty) | the hourly reconcile only reviews a PR carrying this label; empty means no label is needed |

Read from the environment and the tree, not from `/settings`:

- `config/review.yaml` — `max_rounds` (the loop's cap; 3 when the file
  cannot be read), and the reviewer table `reviewrequest` publishes to.
- `JARVIS_DATA_DIR` — the marker directory
  `<data>/plugins/review-bot` and the review records
  `<data>/review/pr-<n>.json` (`reviewstate.DefaultDir()`).
- `REVIEW_CONFIG` — overrides the review config path (tests).
- `REVIEW_APP_CONF` — the review App's conf directory
  (`env` with `GHAPP_ID`/`GHAPP_ORG`, `key.pem`, `token.cache`), read on
  the hourly tick. Empty means `~/.config/ghapp-review`; the plugin
  never falls back to the main App's `~/.config/ghapp`.

### The hourly reconcile (rvb-7)

On `sched.hourly.tick`, while the plugin is enabled:

1. For every repo in `repos`: mint the review App's token
   (`ghapp.LoadConfig($REVIEW_APP_CONF).Token`) and list that repo's
   open PRs (`ghreview.ListOpenPRs`, first page, up to 100).
2. Filter with the event path's gates, read from the settings: not a
   draft, not a fork, the author in `authors`, the `require_label` label
   when it is set (`repos` is the list walked, so the repo gate is the
   loop itself).
3. Load the PR's review record and skip it when it is **settled**, when
   `Rounds >= max_rounds`, when `LastReviewedSHA == HeadSHA` (already
   reviewed at this head), or when the last verdict was
   `changes_requested` and this round's `rvfix-<pr>-r<round>` job is not
   done — the author is still working.
4. Otherwise `RequestReviewMode(..., "bot")` and write the
   `reviewed-<pr>` marker, so a webhook that arrives later at the same
   head skips `already reviewed` instead of asking twice. A request that
   dedupes (`jobID` empty and not held) is logged `dup` and does not
   count against the daily cap.
5. Log one line per tick:
   `review-bot: reconcile: <n> open, <m> requested, <k> skipped`, where
   `k = n - m`. Every PR that did not get a request also logs one
   `review-bot: reconcile skip` line with its reason (`draft`, `fork`,
   `author`, `label`, `settled`, `round cap`, `already reviewed`,
   `author-working`, `tick cap`, `daily cap reached`, `dup`).

At most **3 requests per tick** (`MaxReconcileRequests`), and never
past `max_reviews_per_day` for the UTC day: turning the bot on with a
backlog must not flood the reviewers. The rest wait for the next hour.

## Data

Marker files under `<data>/plugins/review-bot` (all one line, mode
0644; the directory is created on first write):

- `reviewed-<pr>` — `<head-sha> <rfc3339>`: the review requested for
  this head. A re-delivery at the same SHA skips `already reviewed`; a
  push (a new head) does not, so the next round can be requested.
- `capped-<pr>` — the daily review cap DM was sent for this PR.
- `roundcap-<pr>` — the review round cap DM was sent for this PR.
- `approved-<pr>-<sha>` — the approval DM was sent for this head.
- `count-<yyyy-mm-dd>` — review requests made that UTC day.

State it reads: `reviewstate.Record` (`Rounds`, `LastVerdict`,
`LastReviewID`, `LastReviewedSHA`, `SettledAt`) and the job queue (the
author job's `Spec.Branch` and `Spec.Driver`, and the fix job's status).

The reconcile writes the same `reviewed-<pr>` marker the event path
does, and bumps the same `count-<yyyy-mm-dd>` daily counter.

## Deploy

The plugin is code, not a service: it ships inside `plugind`
(`cmd/plugind`, plg-5). A change lands when `plugind` is rebuilt and
restarted (`docker compose build plugind && docker compose up -d
plugind`); the registry entry and the manifest are re-read on start.
Until `plugind` exists on main (plg-5, PR #589) and the switch is on at
`/settings`, nothing runs.

When `plugind` is written, its compose service needs the review App's
conf so the reconcile can mint a token (rvb-7):

```yaml
    volumes:
      - ${HOME}/.config/ghapp-review:/config/ghapp-review:ro
    environment:
      REVIEW_APP_CONF: /config/ghapp-review
```

`plugind` has no compose entry yet, so rvb-7 could not add these lines;
the plugin reads `$REVIEW_APP_CONF` and falls back to
`~/.config/ghapp-review` (the host's own default), which is the same
directory the mount would point at.

## Verify live

- `go test ./internal/plugins/reviewbot/` — the filters, the fix job
  (driver `same` and `local`, one job per round), `not-bot`, the
  synchronize gate (`author-working` until the fix job is done), the
  approval DM once per head.
- `go test ./internal/plugins/reviewbot/ -run Reconcile` — the hourly
  reconcile against an httptest GitHub listing: five PRs (one draft, one
  fork, one already reviewed at its head) ask for two, six eligible ask
  for the tick cap of three, and every record gate skips with its reason.
- On the box, on the hour: the `plugind` log carries one
  `review-bot: reconcile: <n> open, <m> requested, <k> skipped` line per
  tick, and `GHAPP_CONF=~/.config/ghapp-review ghapp-token` still prints
  a token starting `ghs_` (the App Nathan installed).
- On the box, with the plugin enabled: open a ready PR in the
  allow-listed repo and watch the `plugind` log for
  `review-bot: requested`; a review the bot posts with
  `changes_requested` must produce
  `review-bot: #<n> changes requested → rvfix-<n>-r<k> (<driver>)` and
  a job on the queue (`jarvis-jobs show rvfix-<n>-r<k>`).
- Every filtered delivery logs exactly one `review-bot: skip` line with
  its reason — that is what the live check reads.

End-to-end on a throwaway PR is rvb-9.

## Failure modes

- **The review App's login is wrong** (`bot_login` unset to the real
  one): every review skips `not-bot` and the loop never wakes anyone.
  The log says so on every delivery.
- **No job on the branch** (the PR was made by hand or its job is gone):
  the fix job still queues, on `local`.
- **The review record is missing**: the plugin reads it as the zero
  record — round 0, no verdict — so a changes_requested queues
  `rvfix-<pr>-r0` and an approval DMs "round 0". Not fatal; the record
  is written by the reviewer.
- **A DM fails**: the error is logged and the marker written anyway, so
  a delivery loop cannot spam the owner; the DM is lost.
- **The plugin host is down**: nothing happens — no review is requested
  and no fix job queues. The five-minute check (`review-sweep`) still
  settles records it already knows about.
- **The review App's conf is missing or its key is revoked**
  (`$REVIEW_APP_CONF` unset, no `env`, no `key.pem`): the tick's listing
  fails, the plugin returns an error and the host retries the delivery;
  no PR is reviewed by the reconcile. The event path is unaffected — it
  needs no token. The error names the conf directory.
- **GitHub rate-limits the listing** (403): the same path — an error for
  the host to retry, and the `review-bot: reconcile: …` line is not
  written for that tick.
- **A PR's event was missed and the reconcile finds it**: the request
  goes out an hour later than it should have. That is the point of the
  tick, not a failure; the summary line shows how many it caught.