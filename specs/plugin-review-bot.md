---
id: plugin-review-bot
name: Review bot plugin
summary: Opt-in trigger — ready PRs in the allow-listed repos request a review through the '!review' path, capped per day.
group: plugins
kind: plugin
status: optional
plugins: [review-bot]
health: http://plugind:9120/plugins/review-bot/health
docs: [docs/plugins.md, docs/review-bot.md]
depends_on:
  - to: plugind
    why: "the host that runs it (queue plugin.review-bot, the settings switch, the delivery)"
  - to: rabbitmq
    why: "plugin.review-bot bound to events on github.pull_request; the review request publishes through the same connection"
---

## Purpose

Review bot (plg-12, `docs/work-board/plugins-plan.md`) is the opt-in
trigger that turns a ready PR into a review request: every
`github.pull_request` delivery goes through `githubevent.Parse`, then
the filters in order — repo allow-list, author is not a bot, not a
draft, not already reviewed (marker file), daily cap not exceeded
(marker file) — and on a pass the review is requested through the same
path the `!review` chat command makes
(`reviewrequest.RequestReview`, `cmd/jarvis-chat/review.go`). Every
skip logs exactly one line with its reason; the live check reads those
lines. The plugin is off by default (`DefaultEnabled` false) until
Nathan switches it on at /settings.

## Interfaces

- Listens on `github.pull_request`, `github.pull_request_review` and
  `sched.hourly.tick` (the host binds the durable `plugin.review-bot`
  queue to the `events` exchange on those patterns).
- Health: `GET http://plugind:9120/plugins/review-bot/health`.
- The review request itself publishes a `review_request` to the
  reviewer's inbox queue and lands the reviewer job in the job store —
  the same effects as the `!review` chat command.

## Configuration

- Settings keys (the manifest's `Settings`, edited at /settings):
  `repos` (repo full names whose PRs get a review; empty reviews
  nothing; default `ImMakingAJarvis/ai-agent-build`), `reviewer`
  (sonnet|opus|local, the queue the request lands on —
  `config/review.yaml`), `max_reviews_per_day` (1-50, default 5; at
  the cap the bot DMs the owner once per PR and stops), `dm_chat_id`
  (Discord chat for that DM; empty means the owner DM Notify sends
  to), `bot_login` (the review bot's GitHub login), `fix_driver` (who
  fixes a PR after changes are requested), `authors` (logins the hourly
  reconcile reviews; empty means any), `require_label` (label the
  reconcile requires; empty means none). See `docs/review-bot.md`.
- Review config: `$REVIEW_CONFIG`, then `/config/review.yaml` (the
  compose mount), then `config/review.yaml`.
- `DefaultEnabled` false, `Concurrency` and `Timeout` at the host
  defaults; the attempt budget is `queue.MaxAttempts` (host-enforced).

## Data

- No store of its own. The marker files (already-reviewed, daily cap
  counter) live under `<data>/plugins/review-bot/` — the same tree the
  host keeps its plugin state in (`JARVIS_DATA_DIR`, which is what
  plugind's container gets).
- Emits no events; its effect is the review request (inbox message +
  reviewer job) and the skip lines in plugind's log.

## Deploy

- Part of the plugind image; no separate unit. Turning it on is the
  /settings switch (settings key `plugins.review-bot`), not a deploy.
- The repo allow-list default names only this repo, so switching it on
  reviews ai-agent-build PRs and nothing else until `repos` is edited.

## Verify live

- From inside the plugind container:
  `curl -s http://plugind:9120/plugins/review-bot/health` → 200.
- With the switch on, open a draft-free PR in an allow-listed repo:
  the plugin's log line for the delivery ends in a review request, and
  the reviewer's inbox shows the `review_request` message.
- A second delivery for the same PR logs the already-reviewed skip;
  the marker file appears under `<data>/plugins/review-bot/`.

## Failure modes

- A delivery that does not parse as a pull_request event is a skip
  (logged), not an error.
- A failing review request is an error: the host retries it
  (`queue.MaxAttempts`) and then dead-letters it — a request that
  never landed is worth seeing on the dead queue.
- The daily cap is per UTC day; at the cap the bot DMs the owner once
  per PR (marker file) and skips the rest — no error, no retry.