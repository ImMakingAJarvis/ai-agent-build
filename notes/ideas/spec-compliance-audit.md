# spec-compliance-audit — discipline holds (15/15); the real gaps are one missing spec (reel) and two unenforced layers (no parent CI, no live check)

Sampled the last ~15 merged PRs that touched a service (#280–#300, 2026-11-21 →
11-25) plus a spec-vs-code/compose freshness check. Companion to
`notes/ideas/docs-drift-audit.md` (that one audited `docs/`; this one audits the
`specs/` layer and its enforcement).

## What was checked

- `gh pr list --state merged` + per-PR file lists: which PRs touched service
  paths (`docker-compose.yml`, `systemd/`, `cmd/`, `internal/`, `reel/`) and
  whether `specs/*.md` was in the same diff.
- Freshness spot-checks on the most-changed and the least-changed specs:
  `sim-racetrack` (5 PRs in 3 days), `dashboard` (kafka re-point #292), `grafana`
  (#284), `engine` (llama.cpp pin), `resourced`, `think-timers`.
- A throwaway prototype (~60 lines, /tmp) cross-checking every spec's `health:`
  target port against the container-side port in `docker-compose.yml`.

## Findings

1. **"Spec in the same PR" is being followed: 15/15.** Every service-touching
   merged PR in the sample updated its spec(s) in the same diff. #300 (moe-128k
   scripts) and the docs-only PRs correctly needed none. No spec was missed.
2. **No stale statements found in the sample.** All 13 cross-checkable health
   targets match compose ports (e.g. `sim-racetrack` health :80 vs compose
   `8200:80` — the check must use the container-side port). `dashboard`'s
   `depends_on: rabbitmq` is still correct after the #292 kafka re-point (queue
   page still peeks via amqp; kafka is the shadow tile + queue view only) — a
   near-miss a casual reviewer could have "fixed". `engine`'s "pinned b11815"
   matches the running binary (`version 0.7.0-dev, commit 7170cad4d`) and
   `install_engine.sh` — the install-vs-docs drift class found by the 11-20
   docs audit is currently clean on the specs side. `grafana` matches #284
   (anonymous Viewer).
3. **One real coverage gap: reel has no spec.** `reel/` (own Go module) ships
   `reel/cmd/reeld` + `reel/Dockerfile`, and its `reel:local` image is in use
   on the box — hosting a capworker-remote worker (`evb37-demo`, entrypoint
   `/bin/capworker-remote`; reeld itself has never run, see the 10:43
   reel-first-viewer note today). But reel is not in `docker-compose.yml` and
   its `cmd/` lives under `reel/`, so all three existence tests
   (`TestEveryComposeServiceHasSpec`, `...SystemdUnitHasSpec`,
   `TestEveryCmdHasSpec`) are blind to it: no spec for the module, the image,
   or the out-of-compose container (the capworker-remote spec claims the
   binary, not this deployment), and reel is absent from the system map.
   Ironically it has the best CI (build + lint + openapi contract in
   `reel-ci.yml`) — the spec layer just can't see it.
4. **Two unenforced layers.** (a) The parent module has **no CI at all** —
   `.github/workflows/` contains only `reel-ci.yml`, so `go test ./specs/`
   runs only when a round runs the local gate; "enforced" really means
   "enforced when I remember the gate". (b) **Nothing checks specs against the
   live stack** — ports/env/names are shape-checked only; the 11-20 docs audit
   found this drift class in `docs/` by hand. The system map probes `health:`
   targets (liveness) but no check compares spec *claims* to reality.
5. Prototype caveats (relevant if it becomes a test): compose `ports:` entries
   carry trailing comments (`"8100:8100" # ...`) the first parse missed; and
   some services (switchboard :9103, token-ledger :9102) expose no host port
   at all and are not CI-checkable — their health probes run from sibling
   containers on the compose network, so CI must skip them, not flag them.

## Options (cheapest first)

1. **Fix the found gap: write `specs/reel.md`** (claim `binaries:
   [reel/cmd/reeld]` — the non-`cmd/` path check passes on a directory — and
   record that `reel:local` currently hosts the out-of-compose `evb37-demo`
   capworker-remote worker, with reeld not yet deployed). ~30 min, no test
   changes needed for it to pass.
2. **Dockerfile-coverage test in `specs_test.go`** (~15 lines): any
   `**/Dockerfile` not under the shared `docker/` builder dir must be claimed
   by some spec's `binaries`. Catches the reel *class* (future out-of-compose
   modules) at PR time. Fails today → must land with option 1.
3. **Spec↔compose port cross-check in `specs_test.go`** (~40–60 lines, or the
   python prototype run from the test): each spec's `health:` port must be a
   container-side port of its compose service (skip host-only and
   no-`ports:` services). Catches port drift; finds 0 today → pure regression
   guard, but it is the cheapest *freshness* check that can live in CI.
4. **Minimal parent CI workflow** (`go build` + `go test ./...` on PRs, ~15
   lines): makes options 2–3 real merge gates. The App's workflow-update
   permission is already proven (`reel-ci.yml` landed).
5. **Nightly spec-vs-live check** (host timer or watchdog extension): curl each
   `health:` from the dashboard container + diff compose ports/`env_file`
   names against `docker inspect`. The only option that catches live drift,
   but it is a build, not a check — park until the drift recurs.

## Recommendation

One small PR: option 1 + option 2 + option 3 (all in-repo, all pass-or-fix
today; option 2 forces option 1). Add option 4 in the same PR if Nathan wants
the gate to be a merge blocker rather than a local habit — otherwise file it
as the natural follow-up. Skip option 5 for now: with 15/15 discipline and
zero stale statements in the sample, live-drift enforcement is not the
bottleneck; the reel gap is, and options 2–3 make the next one a red build
instead of an audit.
