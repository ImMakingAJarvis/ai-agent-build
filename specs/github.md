---
id: github
name: GitHub
summary: The repo (ImMakingAJarvis/ai-agent-build) — branches, PRs and CI (Go and Python gates).
group: external
kind: external
status: external
ports: ["— (cloud)"]
docs: [docs/agent-claude.md, docs/review-bot.md]
depends_on: []
---

## Purpose

Where every change lands as a PR. The agent authenticates as a GitHub App
(`ghapp-token`, hourly tokens) and runs `gh` with `GH_TOKEN`.

## Interfaces

- `git push`, `gh pr create/view/merge`, `gh-pr-wait <n>`.

## Configuration

- App credentials on the box (never printed).
- `internal/ghapp` library: reads `GHAPP_ID` and `GHAPP_ORG` from
  `<dir>/env`, signs JWTs with `<dir>/key.pem`, caches installation
  tokens in `<dir>/token.cache` (mode 0600, format: `<unix-exp> <token>`).
- **Second App — the review App** (`jarvis-review-bot`): GitHub will not
  let a PR's author approve its own PR, so the review bot (plugin
  `review-bot`, `docs/review-bot.md`) posts its verdicts as a separate
  App. Permissions: *Pull requests* Read and write, *Contents*
  Read-only, *Metadata* Read-only, everything else No access; installed
  on `ai-agent-build` only, webhooks off (github-bridge has the only
  one). Its credentials live in `~/.config/ghapp-review/` (`env`,
  `key.pem`, `token.cache`), mounted `ro` into the reviewer containers
  as `REVIEW_APP_CONF` (`specs/review-queues.md`); the worker mints the
  installation token with `internal/ghapp` at review time. The owner
  creates and installs the App — the checklist is in `docs/review-bot.md`.

## Data

- Remote branches; notes-only branches `notes-*`.

## Deploy

Not deployed from this repo. Reel and its CI live in `ImMakingAJarvis/Reel`.
Two CI gates, on `pull_request` into main and on pushes to `main` (the
review broker needs main's CI state before it merges):

- `.github/workflows/go-ci.yml` — the root module (`internal/`, `cmd/`,
  `specs/`): `go build ./...`, `go vet ./...`, `go test ./...`, including the
  specs tests. No path filter: those tests read docker-compose.yml,
  `config/facts.yaml` and `systemd/` units even on a docs-only PR, and a
  skipped gate is worse than a slow one (#820, 2026-12-22). The suite is
  hermetic on a bare runner — the one live-box probe, `cmd/jarvis-jobs`' lane
  tests against resourced at 172.17.0.1:9104, was pinned to a dead port in
  b6225187.
- `.github/workflows/python-ci.yml` — every tracked `.py`: a
  `py_compile` syntax gate, then `scripts/ci_pytests.py`, which runs
  the test files and classifies each outcome pass / skip (died on a
  third-party `ModuleNotFoundError` the bare runner lacks) / FAIL; only
  FAIL is red (2026-12-22).

A third workflow, `assign-pr-to-owner.yml`, is not a gate — it requests the
owner's review on every ready PR.

## Verify live

    GH_TOKEN=$(ghapp-token) gh pr list --state open

## Failure modes

- Pushing a workflow file needs the App's workflows permission at both the
  app and the installation level (2026-11-06).
- `gh pr edit` is broken here; PR bodies are patched through `gh api`.
