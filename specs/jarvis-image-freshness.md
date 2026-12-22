---
id: jarvis-image-freshness
name: jarvis-image-freshness (compose image freshness audit)
summary: Read-only CLI that compares every built compose image's build time with the newest commit its image is built from, and prints the rebuild command for anything stale.
group: plumbing
kind: cli
status: active
binaries: [cmd/jarvis-image-freshness, scripts/install_image_freshness.sh]
ports: ["— (CLI)"]
docs: [docs/image-freshness.md]
depends_on: []
---

## Purpose

`jarvis/*:local` images are only as new as the last `docker compose build`
for that service. `jarvis-deploy-apply` rebuilds on a merge, but a merge it
failed on, a service its planner never saw, or a build that errored leaves
the running container on an older image and nothing says so — the box has
carried a months-old image without a complaint.

`jarvis-image-freshness` is the read-only answer: one row per compose
service with a `build:` block — the image's build time, the newest commit
behind it, a verdict, and the exact rebuild command when stale.

Verdicts:

- `FRESH` — the image is newer than every path it is built from.
- `STALE` — a source commit is newer than the image, or the running
  container is on a different image id than the tag now points at.
- `RUNTIME-ONLY` — the Dockerfile copies no repo code (docker/memory,
  docker/art, docker/engine-igpu): the service's code is bind-mounted, so
  the image date says nothing about what runs. The row names the mounted
  path to check instead.
- `NO-IMAGE` / `NO-CONTAINER` / `UNKNOWN` — tag absent, service never
  started, or no date to compare.

**Shared images.** A service may run an image another service builds — the
cpu placement of a capability worker shares its tag with the gpu one
(`llm-small-worker-cpu` and `image-describe-worker-cpu` run
`jarvis/llm-small-worker:local` and `jarvis/image-describe-worker:local`,
built by their `-gpu` siblings; `bench`/`memory-reindex` likewise). Only the
builder's compose block names the Dockerfile and `BIN`, so such a service
inherits them and the row carries `built_by`. Reading it on its own found no
`COPY` at all and returned `RUNTIME-ONLY` — "its code is bind-mounted",
which is false — hiding real drift behind a verdict that says to look
elsewhere. Those two cpu containers sat on images older than the tag for
days with nothing reported.

The rebuild command for an inheriting service builds the **builder** and
recreates **that** service: `docker compose build <service-with-no-build>`
is a no-op that exits 0 and rebuilds nothing, so printing it would send the
reader to a command that cannot fix the row.

## Interfaces

    jarvis-image-freshness [-tree DIR] [-json] [-stale-only] [-all] [-project NAME]

- `-tree` (default: the working directory when it holds `docker-compose.yml`,
  else `/home/agent/deploy/ai-agent-build`) — the repo the compose file, the
  git history and `go list` are read from.
- `-json` — the same rows as a JSON array (field names in the struct tags).
- `-stale-only` — drop the FRESH rows. `-all` — include services with no
  `build:` block. `-project` — compose project used in the rebuild command
  (default `ai-agent-build`, what `jarvis-deploy-apply` uses).
- Input: `docker-compose.yml`, `git log`, `go list -deps ./cmd/...`,
  `docker image inspect`, `docker ps`, `docker inspect`. Read-only: it never
  builds, starts, restarts or stops anything. Exits 0 on success, 1 on error
  (a stale row is a result, not a failure).

## Configuration

- No environment variables and no state files. `go` off PATH or unavailable
  only narrows the source paths to the Dockerfile and its COPYs — the audit
  still runs, less precisely.

## Data

None of its own. It reads docker and git state; it writes nothing.

## Deploy

    go build -o /tmp/jif ./cmd/jarvis-image-freshness && sudo install -m 755 /tmp/jif /usr/local/bin/jarvis-image-freshness

or `sudo scripts/install_image_freshness.sh` (builds from the checkout it
lives in, and refuses to install a binary built from a tree behind
`origin/main`).

## Verify live

    jarvis-image-freshness                       # the whole box, from the deploy tree
    jarvis-image-freshness -stale-only           # only what needs a rebuild
    jarvis-image-freshness -json | jq '.[] | select(.verdict=="STALE")'

Run from the repo it audits the working checkout; from anywhere else it
audits `/home/agent/deploy/ai-agent-build`. A row is only trustworthy when
the tree it reads is at the commit you think it is — check
`git -C <tree> log -1` when in doubt.

## Failure modes

- **Stale rows are expected, not an error.** The audit reports; rebuilding is
  a deploy action (`jarvis-deploy-apply`, or the printed
  `docker compose build <svc> && up -d <svc>`).
- `RUNTIME-ONLY` rows need a different check: the code lives outside the
  image, so compare the mounted path with the repo (memory's
  `/opt/jarvis-memory/DEPLOYED_FROM` records where its copy came from).
- A `STALE` row caused by a failed `jarvis-deploy-apply` run is the
  interesting one: `systemctl list-units 'jarvis-deploy-apply*'` and
  `journalctl -t jarvis-deploy-apply` show why the merge never rebuilt it.
- `docker` unavailable: every row is `NO-IMAGE`/`UNKNOWN`. The CLI does not
  fail loudly on a missing daemon — read the verdicts, not the exit code.