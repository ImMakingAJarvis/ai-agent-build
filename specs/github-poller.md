---
id: github-poller
name: GitHub poller
summary: Polls the repo's pull requests over the REST API and publishes them to the events exchange — the webhook bridge's path that needs no repo admin.
group: plumbing
kind: host-service
status: active
units: [github-poller.service]
binaries: [cmd/github-poller]
ports: ["8104 (/healthz, /state)"]
health: http://host.docker.internal:8104/healthz  # host systemd unit, via the gateway
restart_on: [/home/agent/.config/jarvis/agent.env, /usr/local/bin/github-poller]
depends_on:
  - to: rabbitmq
    why: "publishes the events to the events exchange (github.pull_request)"
  - to: github
    why: "mints the App installation token and reads /repos/<repo>/pulls with it"
  - to: github-bridge
    why: "the webhook path this replaces; both publish the same routing key and payload shape, so the consumers see one stream"
---

## Purpose

The GitHub → events path without a webhook. It polls `GET
/repos/<repo>/pulls?state=all&sort=updated&direction=desc`, diffs the page
against its own persisted state, and publishes each change it recognises to the
RabbitMQ `events` exchange on routing key `github.pull_request` — the same key,
the same payload shape, the same wire contract as `cmd/github-bridge`, so
repo-refresh-listener, review-sweep, review-settle and review-bot read one
stream whichever path produced it.

**Why polling (2026-12-21, job chat-1797885797-b138).** The webhook has never
been deliverable on this box: the App token gets 403 on the hooks API, so
registering a hook is a manual step for a human with repo admin, and it has not
happened — `github-bridge` has run since 2026-12-12 with zero deliveries while
the 5-minute `jarvis-repo-refresh.timer` did the real refreshing (see
`specs/github-bridge.md`, "Current state"). Polling needs only the read access
the App already has, so it works today, and it survives a lost webhook, a
changed payload URL, and a bridge that was down for an hour — a poll after the
fact still sees the change.

The webhook bridge stays installed and running. Nothing here removes it: if a
hook is ever registered, both paths feed the same consumers and a consumer
dedupes on the message id.

## Interfaces

- `GET /healthz` on :8104 — `ok`, or 503 after 3 or more consecutive failed
  polls (the degraded state an operator should see, not a silent one).
- `GET /state` on :8104 — JSON: repo, seeded, last_poll, known_prs,
  consecutive_errors, published. What the poller believes, without reading the
  file.
- Publishes to the `events` topic exchange, routing key `github.pull_request`.
- CLI: `github-poller [-once | -migrate -since <RFC3339>] [-dry-run] [-state
  <path>] [-repo <owner/name>] [-listen <addr>] [-interval <secs>]`.

## Configuration

Environment (from `~/.config/jarvis/agent.env`; flags override):

- `GITHUB_POLLER_REPO` — `owner/name` (default `ImMakingAJarvis/ai-agent-build`).
- `GITHUB_POLLER_INTERVAL` — seconds between polls (default 60).
- `GITHUB_POLLER_STATE` — state file (default
  `~/.local/share/jarvis/github-poller/state.json`).
- `GITHUB_POLLER_LISTEN` — health address (default `:8104`; a value starting
  with `-` disables the health server).
- `GITHUB_POLLER_API` — API base (default `https://api.github.com`; the tests
  point it at a fake).
- `GITHUB_POLLER_TOKEN_FILE` — a token to use instead of minting one.
- `GHAPP_CONF_DIR` — the App's conf dir (default `~/.config/ghapp`).
- `RABBITMQ_URL` — RabbitMQ URL (default `amqp://localhost:5672`).

## Data

- **State file** (`version: 1`): the repo, a `seeded` flag, a per-PR map
  (updated_at, state, merged, head sha, title) capped at 500 entries, the last
  ETag per source, a bounded list (200) of published message ids, last poll
  time and a consecutive-error count. Written atomically (temp + fsync +
  rename) after every poll, so a crash leaves the previous state intact rather
  than a half-written file the next start would reject.
- A state file whose `version` is not 1, or that will not decode, is **refused**
  — the poller exits rather than starting fresh, because a fresh start on a
  repo with history would emit that history as events. Same for a state file
  belonging to a different repo.
- **Published messages**: routing key `github.pull_request`, body a
  `pull_request` webhook payload (the fields `internal/githubevent.Parse`
  reads: action, number, pull_request.{number,title,html_url,draft,merged,
  user.login,head{ref,sha,repo.full_name},base{ref,repo.full_name}},
  repository.full_name), persistent (`delivery_mode: 2`), confirm-waited, and
  `message_id` = `ghpoll-<repo>-<number>-<action>-<head12>` — deterministic, so
  a replay after a crash carries the id a consumer already saw.
- **Rate limits**: the page is fetched with `If-None-Match`; a 304 costs
  nothing against the budget. A spent budget (403 with
  `X-RateLimit-Remaining: 0`, or 429) sleeps until the reset instead of
  retrying; a 403 that is *not* the budget (permissions) is a plain error,
  because retrying will not help.

## Deploy

    scripts/install_github_poller.sh

which builds `cmd/github-poller`, installs the binary and unit, writes the
broker drop-in (`github-poller.service.d/rabbitmq.conf` →
`EnvironmentFile=/home/agent/.config/jarvis/rabbitmq-host.env`, the same file
github-bridge and repo-refresh-listener read — the broker credentials stay out
of the unit and out of this repo), appends the `GITHUB_POLLER_*` block to
`agent.env` (once), enables and starts the service, and prints the health
checks. Manual equivalent:

    go build -o /usr/local/bin/github-poller ./cmd/github-poller
    sudo install -m 644 systemd/github-poller.service /etc/systemd/system/
    sudo mkdir -p /etc/systemd/system/github-poller.service.d
    printf '[Service]\nEnvironmentFile=/home/agent/.config/jarvis/rabbitmq-host.env\n' \
      | sudo tee /etc/systemd/system/github-poller.service.d/rabbitmq.conf
    sudo systemctl daemon-reload && sudo systemctl enable --now github-poller

`restart_on` names the binary and `agent.env`, so `jarvis-deploy-apply`
restarts the service after a merge that touches either.

**Migration from the hook path** (the cutover, in this order):

1. Install and start the poller. Its first poll **seeds**: it records every PR
   on the page and emits nothing, so adopting it never replays the repo's
   history into the exchange (review-settle and the review-bot would treat
   hundreds of old PRs as news, and the daily review cap would swallow the ones
   that matter).
2. Decide whether anything was missed. The hook path delivered nothing, but the
   5-minute refresh timer has been merging quietly; if a window of merges should
   reach the consumers, name it and replay it:

       sudo -u agent /usr/local/bin/github-poller -migrate -since 2026-12-12T00:00:00Z

   `Migrate` seeds the state *and* publishes an event for every PR on the page
   updated at or after `since` (capped at 50; a `-since` of zero is refused
   rather than replaying the repo's history). A replayed merge carries
   `action=closed` + `merged=true`, which is what repo-refresh's filter waits
   for.
3. Leave `github-bridge` running (it is inert without a hook) or stop it if one
   path is wanted. Both publish the same contract, so leaving it on costs
   nothing and covers a hook registered later.
4. Leave `jarvis-repo-refresh.timer` at 5 minutes until a real event has been
   seen on the exchange, then stretch it as a safety net — the same rule
   `specs/jarvis-repo-refresh.md` states for the webhook path.

## Verify live

- `systemctl is-active github-poller` — active.
- `curl http://111.1.2.27:8104/healthz` — `ok`.
- `curl http://111.1.2.27:8104/state` — `seeded: true`, `known_prs` > 0,
  `last_poll` within the interval, `consecutive_errors: 0`.
- One poll by hand, without publishing: `sudo -u agent
  /usr/local/bin/github-poller -once -dry-run` — logs the events it would send.
- A real event on the wire: open or merge a PR, then
  `journalctl -u github-poller | grep "published event"` and the RabbitMQ
  management UI (:15672) → Events exchange → `github.pull_request` message
  rate. The management API also shows `delivery_mode: 2` and the `message_id`.
- The seed really is silent: after a fresh install, the first poll's log line
  says `"seeded":true` with no `published event` lines.
- Downstream: a merged PR reaches `repo-refresh-listener` (its journal shows the
  refresh) and the review-bot's marker file for that PR appears.

## Failure modes

- **Rate limit spent** — the poller sleeps until `X-RateLimit-Reset` (capped at
  15 minutes) and then polls again; `/healthz` stays `ok` unless three polls in
  a row failed. A 60 s poll of one page is ~1440 conditional requests a day,
  most of them free 304s, against a 5000/hour budget.
- **Token cannot read the repo** (403 that is not the budget) — every poll
  fails, `/healthz` goes 503 after 3, and the unit restarts every 10 s. Check
  the App's repository permissions; `GITHUB_POLLER_TOKEN_FILE` overrides the
  token without a rebuild.
- **GitHub App mint fails at start-up** — `newSource` proves the App by
  minting a token before the service listens, so a mint failure (expired
  cache plus an API error, bad key, missing conf) exits the unit and
  systemd restarts it every 10 s: a crash loop with no events reaching the
  broker. PRs opened while the unit is down are recorded as known by the
  seed without an event — recover such a window with `-migrate -since`.
  `ghapp.Token` treats a nil `*http.Client` as `http.DefaultClient`;
  before 2026-12-22 it panicked on the mint path (SIGSEGV in
  `getInstallationID`, journal 2026-12-21), which was one way to land in
  this loop.
- **State file corrupt or from another schema** — the service exits at startup
  with the reason rather than seeding over it. Fix by moving the file aside
  (`state.json.bad`) and restarting: the next poll seeds, and any missed window
  is recovered with `-migrate -since`.
- **Broker down** — the publish fails, the PR is rolled back to its previously
  recorded view, the poll returns an error, and the next poll emits the event
  again with the same message id. Nothing is reported delivered that the broker
  did not take.
- **Crash between publishing and saving** — at most the last page is
  replayed, and the replay carries the ids already in the state's published
  list, so a consumer that dedupes on `message_id` sees them once.
- **A PR the poller never saw** (opened and merged between two polls) — emits
  `closed` with `merged` set, not `opened`: the merge is what the consumers act
  on.
- **The page window** — `per_page=50` sorted by `updated_at` desc. More than 50
  PRs changing in one interval would push an old one out of the window; at this
  repo's rate that has not happened, and a missed PR is recovered by
  `-migrate -since`.