# Improve refill — 2026-12-16 (job improve-refill-20261216-1)

The backlog ran out again (107 live entries, 132 improve-* job slugs ever
taken). This round inspected the live box and appended 9 new targets.

## How I inspected

- `jarvis-stack-status` from the round prompt (40 containers, 2 engines).
- Diffed the deploy tree's compose services against running containers —
  7 services had no container (`art`, `bench`, `engine-voice`, `moshi`,
  `voicechat`, `wake-queue`, `plugind`). Four of those are profile-gated
  (`voice`, `optional`) and two are the photo swap window, so the only
  unexplained one was **plugind** — and that turned out to be the round's
  biggest find.
- Recent merged PRs (`gh pr list --state merged --limit 30`) and the ~60
  open ones: the jobs-db part-1 epic (t25–t63), the plugins epic
  (plg-5…plg-20), the review-bot epic (rvb-5…rvb-8), the Kafka retire.
- Disk: `df`, `du`, `docker system df`, `docker info`.
- Worker logs (`docker logs --since`), deploy-apply journal, systemd
  timers, the dashboard's routes, `settings.json`.
- `go test ./...` — green on main (0 FAIL), so the drift gate is fixed;
  that is *not* a target anymore.

## What I picked and why

**plugind-never-started** is the headline. The plugins epic shipped five
plugins (echo, messageboard, reviewbot, reviewsettle, weeklyaudit) with
specs, a compose service and a health probe — and none of it has ever run:
no container, no image on the box, no `plugin.*` queues in RabbitMQ, and
`settings.json` has no `plugins` key. A whole epic is dark. I did not
"fix" it: whether `status: optional` in the spec is why deploy-apply
skipped it, or whether the plugins are meant to stay off, is a decision.

**review-settle-cutover-gap** is the same story from the other side —
#662 dropped the review-sweep merge listener and named the reviewsettle
plugin as its replacement, but that plugin only runs inside plugind, so
today nothing settles a merged PR's review request. It is a distinct
target (the cutover's own gap, not the host's).

**containerd-snapshot-disk-pressure** is the one that cannot wait: / is at
89% (101G free) after being 74% two days ago, 184G of it in containerd
snapshots, and no prune automation exists. The watchdog already hit ENOSPC
once. I posted this as a **proposal** (`imp-20261216-4572c2`) rather than
a backlog line, because pruning is the one thing here I should not do on
my own initiative — a careless prune can take the strata brain image.

The rest are bounded inspections of things that just shipped or are
actively hurting: the deploy-apply rollback that failed *and* said "needs
a hand" (17 failed transient units), the broker password printed inline in
every worker's AMQP error, the 22G job store and 12G of orphaned
`slots/*.bin`, the blocked db-mode flip (#700/#693), the RabbitMQ queue
count (11 now vs 642 recorded on 12-14 — fixed or just drained?), and the
missing plugin UI (#648/#650 still open).

## What I deliberately did not queue

- The transcript-prune timer — `transcript-prune-timer-verify` is already
  taken and PR #708 is open on it. I queued only the *slots* half, which
  is untouched.
- `go test ./specs/` drift — green now; re-queueing it would be noise.
- Anything overlapping an existing slug: `deploy-failure-notification`,
  `review-request-automation-gap`, `review-job-failure-triage`,
  `rabbitmq-queue-leak`, `worktree-prune-verify`, `secrets-writeonly-audit`
  all cover ground my nine touch. I checked all 107 live slugs, the 18 in
  `config/improve-backlog.md` and the 132 job-store slugs before writing,
  and re-checked the nine I chose against the union.
- The 65 per-job worktrees and the `jobs.jsonl` file — the first is
  covered by `worktree-prune-verify`, the second by
  `jobs-jsonl-spec-drift` (and note: `jobs.jsonl` *does* exist, 50M, live
  as of 18:29 today, at `~/.local/share/jarvis/jobs.jsonl` — the earlier
  entry's "no jobs.jsonl exists" is wrong about its location).

## Mid-round: Nathan asked "you're not going to make a per-file
## rabbitMQ queue are you?"

No. I checked the source rather than answering from memory:
`internal/plugins/messageboard/messageboard.go` stores posts in a **Redis
stream + a JSONL record** (it errors with "no redis client" if
`JARVIS_REDIS` is off) and declares **no AMQP queues at all**. The only
RabbitMQ queues in the plugin design are `plugin.<id>` — one per plugin,
five total — plus the per-job `flow.<job-id>` queues that already exist.
Claims are Redis keys with a 5-min TTL, not queues.

The question was worth asking anyway, because checking it found a live
bug. `scripts/git-hooks/pre-commit` execs
`jarvis-mq claim check-staged`, but `claim` is not a subcommand of the
installed `jarvis-mq` — the real path is `jarvis-mq board check-staged`
(exits 0 with "message-board plugin is off — nothing to do"). So the hook
exits **2 on every commit in every job worktree**, on or off the plugin.
Reproduced in this worktree. PR #708 already edits that file; it is open
and bundled with the transcript-prune timer work. I asked Nathan whether
to merge #708 or land the one-line fix alone, and appended a
`correction-hooks-path-precommit-check` line to the backlog so the stale
2026-12-14 entry is not picked up as merely "unverified".

## Open

- `imp-20261216-4572c2` needs Nathan's policy choice before any prune.
- Nathan's answer on #708 (merge it vs. land the hook fix alone) is pending.
- If plugind turns out to be intentionally dark, the plugins epic needs a
  "not yet enabled" marker on the dashboard so it stops looking shipped.