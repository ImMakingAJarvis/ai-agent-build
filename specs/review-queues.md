---
id: review-queues
name: PR review queues (reviewers + five-minute check)
summary: CPU-only cloud reviewers (sonnet, opus, fable) on the review.<model> queues, the local reviewer on review.local (the planner engine, inside a planning window), and the five-minute check that revives missing jobs.
group: agent
kind: container
status: active
compose: [review-sonnet, review-opus, review-fable, review-local, review-sweep]
binaries: [cmd/review-worker, cmd/review-sweep, cmd/rev-seed]
ports: ["— (no listener)"]
docs: [docs/review-bot.md, docs/pr-review-build-plan.md, docs/event-driven.md]
assumes: [planner.default]
depends_on:
  - to: postgres
    why: "job store (dual/db mode)"
  - to: rabbitmq
    why: "consumes review.<model>; sweep publishes review and author jobs"
  - to: anthropic-api
    why: "the reviewers run the claude CLI against the API"
  - to: plane
    why: "review results and the sweep digest are posted as comments"
  - to: discord
    why: "the sweep's end of day digest (review-sweep only)"
  - to: github
    why: "pushes the PR branch from the review worktree (reviewers only)"
  - to: jarvis-worktree
    why: "review worktrees are cut from its bare mirror /var/lib/jarvis/repos/ai-agent-build.git (J4), mounted rw into the reviewer containers"
  - to: postgres
    why: "persists review and sweep state to the shared Postgres DB"
---

## Purpose

The PR review queues build (docs/pr-review-build-plan.md). Three
CPU-only cloud containers run the claude CLI against the Anthropic API and
review pull requests off `review.sonnet`, `review.opus`, `review.fable`
(prefetch 1, manual ack, nack without requeue on error). `review-sweep`
runs the five-minute check: it walks the review records, revives a
missing review or author job, and at 18:00 Los Angeles sends the end of
day digest. The **merge listener** that used to run here
(`cmd/review-sweep/mergelistener.go`, queue `review-merge-github`) was
cut over to the review-settle plugin (`internal/plugins/reviewsettle`)
on 2026-12-15 so the two never run as double listeners: the plugin
consumes the same `github.pull_request` stream (parsed with
`internal/githubevent`) and keeps the merge-counts-as-the-review-
approval semantics (Nathan, 2026-12-12) — `internal/reviewmerge`
settles the PR's review record (`settled_at`/`settled_by` on
`pr-<n>.json`, so the five-minute check never revives a merged PR) and
records the PR's review corr (`rev-<pr>-…`) as a merge-as-approval
result on any waiting author job, waking it exactly as a reviewer
answer would. review-sweep no longer declares or consumes
`review-merge-github`; the queue was retired at the live cutover with
depth 0. CPU-only on purpose — a reviewer must never load the 27B
onto the 4090; `TestComposeReviewNoGPU` in cmd/review-worker fails if a
review service block in docker-compose.yml gains a GPU.

**Local reviewer.** The local reviewer (`review-local`, queue `review.local`)
runs the DeepSeek reviewer served by the planner engine
(`PLANNER_ENGINE_URL`, `http://planner-engine:11437`, profile `planner`)
which exists only inside a planning window; the worker waits for the window —
the planner's planning-hold marker fresh and the engine answering `/health` —
and never opens one, because the planner controller owns the brain swap. The
model gets only the fixed tools in `internal/reviewlocal` (`list_dir`,
`read_file`, `search`, `pr_diff`, `run_gate`, and `write_file`/`git_commit`
behind a read-only switch the worker keeps on): no shell, no web tool, no HTTP
client, no docker socket and no credential. The worker always posts the verdict
itself with the review App's token (the bot path, even on a message with no
mode), so the model never sees a token and a merge still goes through
`merge_allow` and owner approval.

**Bot mode (rvb-4).** When a review message carries `mode: "bot"` (rvb-5
adds the field; a message without it keeps the old interactive path), the
worker runs the reviewer read-only and posts the verdict itself: it
disables the worktree's push URL before anything runs, asks for a
`review-verdict` block (`internal/reviewverdict`), checks afterwards that
HEAD is still the record's head and the worktree clean — resetting and
saying so when the reviewer changed files — and posts the parsed verdict
with the review App's token via `internal/ghreview`. The reviewer model
never sees a GitHub token. A failed gate is itself a
`changes_requested` verdict quoting the gate output. The record gains
`mode`, `last_verdict`, `last_reviewed_sha` and `last_review_id`; the
short summary still goes to the Plane item so the board keeps the round
history. The loop around bot mode — what requests a review, the skip
reasons, the round cap and the review App — is `docs/review-bot.md`,
specced in `specs/plugin-review-bot.md`.

**Request mode (rvb-5).** `reviewrequest.RequestReviewMode` carries a
review mode on the request: `"mode": "bot"` on the queue message (an
empty mode leaves the key out, so the old interactive message shape is
unchanged) and on the record's `mode` field. `RequestReview` is the
empty-mode wrapper the `!review` chat command uses; the review-bot
plugin (plg-12) requests every review in bot mode. The in-flight
dedupe is unchanged: the same reviewer at the same unheld head
publishes nothing and returns an empty job id. The `reviewer` setting
`local` is served by `review-local` on `review.local`; the worker waits for
the planner window rather than mapping the request to `sonnet`. A held bot
request keeps its mode through `!review-release`: the released message
carries it.

## Interfaces

- Reviewers consume their queue; the sweep publishes jobs (same
  publisher as the review request path) and appends revival log lines.
- `review-local` consumes `review.local`; a message that arrives with the window
  closed is neither acked nor nacked — the worker waits (30 s poll, a log line
  every 5 minutes) and, if it is stopped first, leaves the delivery unsettled
  so the broker redelivers it.
- The sweep's merge listener consumes `github.pull_request`
  (action=closed, merged=true, base=main) from the `events` exchange —
  the stream `cmd/github-bridge` publishes and
  `cmd/repo-refresh-listener` consumes for refreshes. It settles review
  records and wakes parked authors (`internal/reviewmerge`); it never
  runs a model. The review-settle plugin (plugind) listens on the same
  pattern and does the same job with host retries — after the cutover
  the listener block leaves `cmd/review-sweep/main.go`.
- `rev-seed` is the one-shot seeder for the REV Plane board; re-runs
  match the `plan-task: <id>` marker in a card's description and do not
  create second cards.
- Fable is the release gate: the worker refuses a held record until
  `!review-release` (chat side).

## Configuration

- `agent.env` (env_file): `ANTHROPIC_API_KEY`, the `PLANE_*` set.
  `review-sweep` also loads `discord.env` (`DISCORD_BOT_TOKEN`,
  `DISCORD_OWNER_ID`) — it reads the token from the environment.
- `review-local` loads only `rabbitmq.env` (no `agent.env`, so no
  `ANTHROPIC_API_KEY`), sets `PLANNER_ENGINE_URL=http://planner-engine:11437`,
  mounts `~/.local/state/jarvis` for the planning-hold marker and the review App
  dir read-only, and has no GPU, no docker socket and no push credential.
- `RABBITMQ_URL`, `REVIEW_WORKTREE_BASE=/worktrees` (reviewers);
  `REVIEW_REPO=/var/lib/jarvis/repos/ai-agent-build.git` — the shared
  mainline store's bare mirror (J4); the binary defaults to the same
  path even without the env var. The checkout is no longer mounted into
  the reviewer containers; `/var/lib/jarvis/repos` is (rw: `git worktree
  add` writes the registration and the local branch into the mirror).
  `JARVIS_REVIEW_CFG=/config/review.yaml` (sweep).
- Bot mode (rvb-4), on `review-sonnet` and `review-opus` only (fable is
  not wired to it): `REVIEW_APP_CONF=/config/ghapp-review` (mounted
  `ro` from `/home/agent/.config/ghapp-review`, holding `env` and
  `key.pem` of the `jarvis-review-bot` GitHub App) and
  `REVIEW_REPO_SLUG=ImMakingAJarvis/ai-agent-build`. The dir is read
  only on purpose: the worker mints the App's installation token with
  `internal/ghapp` and its best-effort token cache write fails there —
  logged once, then ignored, so every call mints again.
- Per-model Plane keys live in the local secrets store
  (`reviewplane.KeyName`, `~/.local/share/jarvis/secrets`).
- The fable model id defaults to claude-fable-5-1; `AGENT_FABLE_MODEL`
  overrides it.

## Data

- Review records + revival log: `~/.local/share/jarvis/review/`
  (`pr-<n>.json`); a revival line in the log is a bug, not noise to
  delete.
- Offline reviewer outbox writes replace proposed files and `verdict.json`
  through a temporary file in the outbox root and rename. Scratch files stay
  outside `files/`, so readers see complete old or new contents, never a
  partial JSON verdict or temporary proposal.
- Worktrees: `/var/lib/jarvis/review-worktrees` (host dir, safe to clean
  between reviews) plus git worktree metadata under the store mirror
  (`/var/lib/jarvis/repos/ai-agent-build.git/worktrees`). Deliberately
  NOT under the store's trees root `/var/lib/jarvis/trees`: review
  worktrees are throwaways keyed by PR number (`pr-<n>`), while that
  root belongs to worktreestore's instance-id lifecycle — including an
  age-based `Prune` that could sweep a review mid-flight. Only the
  mirror is shared.
- The sweep reads the agent job store `~/.local/share/jarvis/jobs` and
  the merge listener writes to it: `RecordResult` (results sidecar +
  continuation refs) and `Wake` for jobs parked on a merged PR's review
  corr.
- A settled review record (`settled_at` non-empty) is the audit trail of
  a merge-without-review; the sweep skips it entirely — no revival, no
  ask. A new review request for the same PR clears the settlement.

## Deploy

    docker compose build review-sonnet review-opus review-fable review-local review-sweep
    docker compose up -d review-sonnet review-opus review-fable review-local review-sweep

Confirm the running thing is the new one: fresh `Created` timestamps,
the log line `review-worker: consuming review.<model> as <model>
(prefetch=1, manual ack)`, that every container runs the image its tag
points at now (below), and — per plan job 12a — `docker inspect`
shows an empty `HostConfig.DeviceRequests` on all five containers.

`review-sonnet`, `review-opus`, `review-fable` and `review-local` share ONE image name,
`jarvis/review-worker:local`, so a `docker compose build` moves the tag
for all four reviewer services at once while `docker compose up -d <svc>` recreates only
the services you name. The ones you did not name keep running the older
build, now unreachable by any tag — `docker images` then reports nothing
about what they run, and only `docker inspect` shows it. Always build and
up all five services together, and check the image id afterwards.
`jarvis-image-freshness -stale-only` is the drift check for the tag and
container image ids.

## Verify live

    docker logs --tail 50 jarvis-review-sonnet
    docker inspect jarvis-review-sonnet jarvis-review-opus jarvis-review-fable jarvis-review-sweep \
      --format '{{.Name}} {{json .HostConfig.DeviceRequests}}'   # all []
    docker exec jarvis-review-sonnet ls /config/ghapp-review    # env key.pem

Every container must run the image its tag points at *now*, not an older
build stranded under no tag (2026-12-21: `review-sonnet`/`review-opus`
ran `d2bf142c26f5` for four days while the tag moved to `97b6ba39e712`;
the binaries happened to be identical, but nothing on the box said so):

    docker inspect jarvis-review-sonnet jarvis-review-opus jarvis-review-fable \
      jarvis-review-local --format '{{.Name}} {{.Image}}'  # the four reviewers
    docker image inspect jarvis/review-worker:local --format 'tag {{.Id}}'
    docker inspect jarvis-review-sweep --format '{{.Name}} {{.Image}}'
    docker image inspect jarvis/review-sweep:local --format 'tag {{.Id}}'

The ids must match per image — four reviewers against
`review-worker:local`, the sweep against `review-sweep:local`. A
container whose id is not the tag's is stale: recreate it with
`docker compose up -d <svc>` (a `docker restart` keeps the old image).
`jarvis-image-freshness -stale-only` reports the same drift as
`container runs <id>, the tag is now <id>`.

**Local reviewer — NOT VERIFIED LIVE until the first run.** The checks are:

    docker inspect jarvis-review-local \
      --format '{{.Name}} {{json .HostConfig.DeviceRequests}}'   # []
    docker logs --tail 50 jarvis-review-local

`docker logs` must show `review-worker: consuming review.local as <id>`.
A request with the window closed must log `PR <n> waiting for the planning
window` and leave the queue depth at 1 (`jarvis-mq queues | grep review.local`).
Inside a window, the planner `/health` must answer at
`http://planner-engine:11437/health`; a review request on a non-production test
PR must end with a posted verdict, `last_verdict` and `last_reviewed_sha` on
`pr-<n>.json`, and a Plane comment. These checks are not verified until that
first run has happened.

A healthy `review-sweep` is **completely silent** — not "quiet beyond
its startup lines": `cmd/review-sweep/main.go` writes no startup line at
all. Its only `log` calls are a `Fatalf` when the config, broker or job
store fails to open, a line per action it takes (a revival, or the
owner-ask action), the `pass:` and `end of day:` error lines, and
`stopping`. So
`docker logs jarvis-review-sweep` printing **nothing whatsoever** is
the normal state of a working sweep, not a dead container. Confirm
liveness from the container, not the log:

    docker inspect jarvis-review-sweep \
      --format '{{.State.Status}} started={{.State.StartedAt}} restarts={{.RestartCount}}'

and the absence of any `review-sweep: pass:` line (that line *is* an
error). Verified 2026-12-22: 7 h up, zero log lines, looping every five
minutes as designed.

The 18:00 digest reports **that day's revivals**, not the open PR pile:
`Digest` returns nothing when `RevivalsOn` is empty, so a day with
nothing to revive sends no digest and `last-digest` legitimately keeps
an older date. An unchanged `last-digest` is therefore not staleness —
read it as "no revival has happened since that day". Check the pile
elsewhere; see the failure mode below. Merge handling no longer lives in this
service — it is verified on the review-settle plugin side, and after a
real merge the record's `settled_at` field still appears in
`pr-<n>.json`. The retired queue is gone from the broker:
`jarvis-mq queues | grep review-merge-github` prints nothing.

## Failure modes

- Merge listener: a RabbitMQ dial failure at startup is fatal — the
  container restarts (`restart: always`) and retries; unparseable event
  bodies are rejected without requeue; a settle failure requeues the
  event. A missed event leaves the record live and the author parked on
  its 2h deadline — the five-minute check still revives per the old
  table, so a missed merge is visible as revivals for a merged PR.
  The review-settle plugin fixes the no-retry loss: unparseable and
  settle-failing deliveries retry through the host's attempt budget
  before dead-lettering (`specs/plugin-review-settle.md`).
- **The sweep cannot see a PR nobody asked it about.** `Once` walks
  `pr-<n>.json` in its dir and nothing else; a PR with no record is
  invisible, so the five-minute check never queues a review for it and
  never logs. Requesting the first review is the review-bot plugin's
  job (`specs/plugin-review-bot.md`), and that plugin is opt-in
  (`DefaultEnabled` false). With its switch off, open PRs accumulate
  unreviewed while *both* components stay completely silent — the
  sweep has no records to act on and the plugin logs nothing because
  the host skips every delivery. This is the 2026-12-22 state: 30 open
  PRs, 0 comments, 0 labels, one settled record (`pr-351`),
  `last-digest` 2026-12-12, and
  `GET /api/plugins` reporting `review-bot enabled=false state=disabled
  handled=0 skipped=87`. The symptom reads exactly like a dead sweep,
  so check the plugin switch before suspecting this service:

      curl -s http://111.1.2.27:8080/api/plugins | jq '.[] | {ID,Enabled,State,Handled,Skipped}'

  A rising `Skipped` with `Handled=0` is a disabled plugin, not a
  broken one.
- A review that arrives outside a window waits rather than failing; a review
  that starts inside a window and loses the engine is nacked like a cloud
  reviewer failure and revived by the five-minute check; the reviewer never
  opens a window, so a request made at noon waits for the next one.
- None yet: the services are defined but not brought up as of
  2026-11-19 (plan job 12 defers `docker compose up` to the merge).

## The offline loop

The offline reviewer path uses `cmd/review-broker` and `cmd/review-offline`
instead of the RabbitMQ consumer and the review App. The review-bot plugin
stays off on this path. `config/review.yaml` carries `batch` (`size` 10,
`cooldown_minutes` 60, `per_review_minutes` 45, `max_attempts` 2), `authors`
(`Nathan219`, `thisappismakingajarvis[bot]`), and the extra `sensitive_paths`.
See `specs/review-broker.md` for the round, socket and merge contract.
