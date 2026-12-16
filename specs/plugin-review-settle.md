---
id: plugin-review-settle
name: Review settle plugin
summary: A merged PR settles its review record and wakes jobs parked on its review — the merge listener moved out of review-sweep.
group: plugins
kind: plugin
status: optional
plugins: [review-settle]
health: http://plugind:9120/plugins/review-settle/health
docs: [docs/plugins.md]
depends_on:
  - to: plugind
    why: "the host that runs it (queue plugin.review-settle, the switch, the delivery)"
  - to: rabbitmq
    why: "plugin.review-settle bound to events on github.pull_request"
  - to: jarvis-jobs
    why: "Settle writes the review record, the merge-as-approval result and the wake in the job store"
---

## Purpose

Review settle (plg-11, `docs/work-board/plugins-plan.md`) replaces
`cmd/review-sweep`'s merge listener (`cmd/review-sweep/mergelistener.go`,
queue `review-merge-github`). A PR merging into main counts as its
review approval (Nathan, 2026-12-12): on each `github.pull_request`
event the plugin runs the existing filter — `reviewmerge.ShouldSettle`,
called as it stands (action=closed, merged, base main) — and on a match
`reviewmerge`'s `Settler.Settle`: the PR's review record is settled
(`settled_at`/`settled_by` on `pr-<n>.json`, so the five-minute check
never revives a merged PR) and the PR's review corr is recorded as a
merge-as-approval result on any waiting author job, waking it exactly as
a reviewer answer would.

## Interfaces

- Listens on `github.pull_request` (the host binds the durable
  `plugin.review-settle` queue to the `events` exchange on that pattern —
  the same stream `cmd/github-bridge` publishes).
- Parses the body with `internal/githubevent.Parse` — the same parser
  the review-bot trigger filters use.
- Health: `GET http://plugind:9120/plugins/review-settle/health`.
- Emits no events; its effect is on the review records and the job
  store (record settle + result + wake).

## Configuration

- No settings, deliberately: the old merge listener had no repo
  allow-list — it settled any repo's merge into main — and the manifest
  keeps that behaviour.
- `DefaultEnabled` true (the behaviour runs today in review-sweep).
  `Concurrency` 1 — settles run in order. `Timeout` 30 s, attempt
  budget `queue.MaxAttempts` (3, host-enforced).

## Data

- No store of its own. The default settler is built lazily on first
  use: the agentjob store at `agentjob.DataDir()` and the review
  records at `reviewstate.DefaultDir()` — the same paths (both honour
  `JARVIS_DATA_DIR`, which is what plugind's container gets) the old
  merge listener's process used. Settling is idempotent: a record
  already settled reports `RecordAlready` instead of double-writing.

## Deploy

- Ships inside the `plugind` image, registered in
  `internal/plugins/registry.go` (`reviewsettle.New()`); no deploy of
  its own.
- Cutover from the review-sweep merge listener (plan plg-11 — pending,
  the listener still runs today):
  1. deploy plugind with this plugin enabled; both consumers see a copy
     of every `github.pull_request` (two queues on the same routing
     key) and settling is idempotent, so the overlap is safe;
  2. verify with a real merge (below);
  3. stop the listener: remove the merge-listener block from
     `cmd/review-sweep/main.go` and delete `mergelistener.go`, then
     `jarvis-mq delete review-merge-github`;
  4. rebuild and restart `review-sweep` from main.
  Until step 3 both run; the record's `settled_at` audit trail is
  written once either way.

## Verify live

After a real PR merge into main:

```sh
docker logs --since 10m jarvis-plugind | grep "review-settle"
# review-settle: PR merged — review settled record_settled=... woken=...
grep -o '"settled_at":"[^"]*"' ~/.local/share/jarvis/review/pr-<n>.json
```

The woken author job resumes with the merge-as-approval result — the
same continuation a reviewer answer would have produced.

## Failure modes

- A parse error and a Settle failure are both returned: the host retries
  (up to `queue.MaxAttempts`) and dead-letters after that. The old
  listener rejected unparseable bodies with no retry, which lost them —
  the plugin's retry is the fix.
- An event that parses but is not a merge into main returns nil
  silently — no log noise for the ninety percent of PR traffic that is
  not a merge.
- A missed delivery (plugind down, breaker open) leaves the record live
  and the author parked on its 2h deadline — the five-minute check still
  revives per the old table, so a missed merge is visible as revivals
  for a merged PR.
- As with every plugin, a panic is recovered per delivery; the port is
  not published and the health route is the only observable.