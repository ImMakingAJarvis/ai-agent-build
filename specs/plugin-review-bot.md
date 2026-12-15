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
docs: [docs/review-bot.md, docs/work-board/review-bot-plan.md, docs/work-board/plugins-plan.md, docs/plugin-contract.md]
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
`/settings` (plg-3/plg-7 render the settings from the manifest). The
plain-word guide — what triggers a review, the skip reasons, the round
loop and its cap, the review App setup and how to read a stuck PR — is
`docs/review-bot.md`; the test
`internal/plugin/spec_manifest_test.go` keeps this file naming every
`Listens` pattern and every setting key of the manifest.

## Interfaces

- **Listens on** `github.pull_request` and `github.pull_request_review`
  (the routing keys github-bridge publishes), parsed by
  `internal/githubevent.Parse`.
- **Requests a review** through `reviewrequest.Service.RequestReviewMode`
  — the same call `!review` makes — always in mode `bot` (rvb-5).
- **Queues a fix job** (`rvfix-<pr>-r<round>`, class build, priority
  500) on the one agent job queue through `plugin.Env.Enqueue`.
- **DMs the owner** through `plugin.Env.Notify` at the daily review cap,
  at the review round cap, and once per head when the bot approves.
- Reads the job queue read-only (`agentjob.Store.List`) to find the job
  that wrote a branch.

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

Read from the environment and the tree, not from `/settings`:

- `config/review.yaml` — `max_rounds` (the loop's cap; 3 when the file
  cannot be read), and the reviewer table `reviewrequest` publishes to.
- `JARVIS_DATA_DIR` — the marker directory
  `<data>/plugins/review-bot` and the review records
  `<data>/review/pr-<n>.json` (`reviewstate.DefaultDir()`).
- `REVIEW_CONFIG` — overrides the review config path (tests).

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
`LastReviewID`) and the job queue (the author job's `Spec.Branch` and
`Spec.Driver`, and the fix job's status).

## Deploy

The plugin is code, not a service: it ships inside `plugind`
(`cmd/plugind`, plg-5). A change lands when `plugind` is rebuilt and
restarted (`docker compose build plugind && docker compose up -d
plugind`); the registry entry and the manifest are re-read on start.
Until `plugind` exists on main (plg-5, PR #589) and the switch is on at
`/settings`, nothing runs.

## Verify live

- `go test ./internal/plugins/reviewbot/` — the filters, the fix job
  (driver `same` and `local`, one job per round), `not-bot`, the
  synchronize gate (`author-working` until the fix job is done), the
  approval DM once per head.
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