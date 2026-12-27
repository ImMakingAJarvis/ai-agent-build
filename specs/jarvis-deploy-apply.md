---
id: jarvis-deploy-apply
name: jarvis-deploy-apply
summary: After a merge reaches the deploy tree, rebuild and restart exactly the services the change touches.
group: plumbing
kind: cli
status: active
compose: []
units: []
binaries: [cmd/jarvis-deploy-apply]
ports: []
health: ""
docs: []
depends_on:
  - to: jarvis-repo-refresh
    why: "jarvis-repo-refresh (the 5-minute timer) calls it with the old and new commit of the deploy tree"
  - to: postgres
    why: "job store (dual/db mode)"
---

## Purpose

Deterministic deploy step (BOX-16, no AI). Given the old and new commit of
the deploy tree it runs `git diff --name-only`, maps files to actions with
the specs package and `go list -deps`, builds everything first, then
restarts only what changed and verifies each.

Verify probes the spec's `health` URL from the host: `host.docker.internal`
becomes the docker gateway `172.17.0.1` (services such as resourced listen
only there), `localhost`/`127.0.0.1` stay on loopback, other hosts are not
probed. Started by `systemd-run` with a bare PATH, it adds
`/usr/local/go/bin` when `go` is not on PATH, and loads `RABBITMQ_PASS`
from `~/.config/jarvis/rabbitmq-pass.env` (written 0600 by
`scripts/jarvis-rabbit-env`; specs/rabbitmq.md) when the variable is not
already set — docker-compose.yml interpolates it with `:?`, and without
it every image target's build fails (2026-12-15: deploy
357c56d..dc1b45b).

## Interfaces

    jarvis-deploy-apply -old <sha> -new <sha> [-tree DIR] [-dry-run] [-no-notify] [-lock-wait D]

- `cmd/<x>` rebuilds `/usr/local/bin/<x>` (host-service, cli, timer specs) and restarts its units; `internal/<pkg>` does the same for every cmd whose deps include it.
- Container specs: `docker compose -p ai-agent-build build <svc>` then `up -d --no-deps <svc>`. Every compose command runs against a **snapshot** of `docker-compose.yml` taken at gather time (written into the run's temp dir), with `--project-directory <deploy tree>` so build contexts, `.env` and relative paths resolve exactly as when `-f` pointed inside the tree. The deploy tree can move to a newer merge while Apply runs; against the live file the plan and the execution would see different service sets.
- `systemd/<unit>` is installed (paths rewritten to the deploy tree), daemon-reload, restart. **A unit the host has never seen is neither installed nor restarted**: its `ExecStart` binary is not installed either and only the component's `scripts/install_*.sh` does that, so the plan turns it into a `MANUAL` step naming that script and the spec, and Discord gets the note. The next deploy after the hand install restarts it as usual.
- `config/runtime.yaml` restarts loopd; `config/models.yaml` plane-bridge and task-runner; `docker-compose.yml` the services whose block changed.
- `docs/**`, `specs/**`, `notes/**`, `*_test.go` do nothing.
- Spec hints: `restart_on: [paths]` adds triggers; `deploy_on: [paths]` runs
  the spec's `scripts/install_*.sh` to refresh a pinned deploy point; `restart:
  never|manual` opts out of restarts. A pinned install copies code without
  starting or restarting the associated container (art and bench therefore
  wait for their normal swap window).
- Never auto-restarted: engine, engine-voice, jarvis-stack; Discord gets "merge X needs a hand: <name> (<why>)".
- Which units exist is asked at gather time (`systemctl list-unit-files --no-legend`); a failed query logs a WARNING and plans as if every unit were installed. Apply re-checks before restarting a host target (a unit file in `/etc/systemd/system`, `/lib/systemd/system` or `/usr/lib/systemd/system`) and skips it with a notify instead of failing — the second line behind the planner's check, for a nil gather or a unit removed during the build phase. Such a target lands in the result's `Skipped`, reported as "needs a hand".
- **Restart order follows the specs' `depends_on`**: a target comes after every target whose spec it depends on (Kahn over the planned targets; a tie goes to the target that unblocks the most). Duplicate edges (the same dependency listed twice for different reasons) count once; every target is kept even when two share one spec id; a real cycle is broken by force-taking the target with the fewest unresolved deps, so the rest keep dep order — never an alphabetical dump. Without the ordering a dependent came up while its dependency was mid-restart — deploy 357c56d..92aad64 (2026-12-16) restarted `ha` next to `rabbitmq`, the publisher crash-looped on the dead MQTT link and verify rolled the deploy back. A 2026-12-21 dry-run of the same range against the first version of this sort found three further defects it now fixes: duplicated `to: postgres` edges (64c8f241) deadlocked `ha`/`loopd`/`chat` into the dump, the `art→dashboard→resourced→art` cycle put `chat` back before `loopd`, and taken-by-spec bookkeeping silently dropped 6 of 33 targets (the `-gpu` worker variants and `review-opus/sonnet/sweep` never restarted).
- chat and loopd wait until no reply is in flight (up to 2 min), one at a time.
- resourced waits until no brain swap is in flight (up to 15 min): it polls resourced's `GET /state` (`http://172.17.0.1:9104/state`) every 5 s for `swap.busy`. Unreachable, or a body without the field, counts as idle. Still busy at 15 min: resourced is NOT restarted (the new binary stays installed), the target is reported FAILED without a rollback and the range stays `pending_old`, so the next deploy restarts it. The plan shows it as `(when no swap in flight)`.

## Configuration

- Flags above; state under `~/.local/state/jarvis/deploy-apply.{lock,state}`.
- Discord via `jarvis-discord notify`.

## Data

- Lock and state file (a failed range is kept as `pending_old` so the next run covers it).
- Binary backups `<bin>.bak-<ts>`; previous image ids for rollback.
- Run temp dir: built binaries, rewritten unit copies, and the compose snapshot `docker-compose.yml` that every compose command executes against.

## Deploy

    go build -o /tmp/jda ./cmd/jarvis-deploy-apply && sudo install -m 755 /tmp/jda /usr/local/bin/jarvis-deploy-apply

Called from `scripts/jarvis-repo-refresh` after it moves the deploy tree.

## Verify live

    jarvis-deploy-apply -dry-run -old <sha> -new <sha>

prints the plan. A real run on a no-op change to one host service must rebuild and restart only that service; the journal shows the plan and result.

## Failure modes

- Any build fails: nothing is installed or restarted, Discord alert.
- Verify fails after a restart: binary restored from `.bak-<ts>` / previous image retagged, service restarted, Discord alert, non-zero exit.
- Verify's budget per target is 5 min (`Timeout`), not 90 s or 3 min: a container whose dependency (rabbitmq) is coming up crash-loops through docker's restart backoff (10 s doubling to 60 s), so one backoff cycle plus a healthy start outlasts 90 s. Deploy 357c56d..92aad64 (2026-12-16) and ca4c578..1102dd9 (2026-12-17) both failed with ha/worker crash-looping for the full 3-minute window while rabbitmq was recovering; 5 min gives the dependency time to come back even when it takes a while. Verify only runs after a successful restart, so the longer budget costs nothing when the target is fine.
- A failed verify reports the container's state, its `RestartCount` and its last three log lines, with any `scheme://user:password@` redacted — "ha is restarting/" alone did not say why (2026-12-16).
- Another deploy holds the lock: waits `-lock-wait`, then exits non-zero.
- A compose service with no container yet (new in the merge, image-only, no `build:`) is created with `up -d --no-deps`; `compose restart` on it is a silent no-op. Before this, deploy ec755e6 left livekit uncreated ("verify: no container for livekit") and the rollback failed with "no previous image recorded" — a new service has nothing to roll back to.
- A restart of resourced mid-swap killed its `jarvis-swap out --voice` child (2026-12-14 16:44, commit 2c39a64 touched `scripts/jarvis-swap`): the brain was stopped, the call engine never started, and the 90 min watchdog maintain kept the box without a brain until a hand `DELETE /window/voice`. Fixed by the swap gate above; resourced's own startup recovery (specs/resourced.md) is the second line.
- **A spec format newer than the binary dead-locked every deploy (2026-12-15).** `specs.Spec` grew a `plugins:` front-matter field; the installed `jarvis-deploy-apply` (Dec 14) parsed front matter strictly, so `gather` aborted with *"field plugins not found in type specs.Spec"* before a single binary was built — and building the binaries is the only thing that updates the tool. Every deploy from 15:13 to 15:23 died there and the pending range stayed stuck at `357c56d`. Fixed two ways: the current binary was installed by hand (state), and `loadSpecs` now falls back to `specs.LoadLenient` — unknown front-matter fields are ignored with a loud `WARNING: planning leniently` line instead of aborting the plan. A spec no reader can parse still fails the deploy.
- **The deploy tree moved mid-Apply and the restart hit a service the new compose no longer had (2026-12-15, deploy 357c56d..d9884d5).** The plan was built from the tree at d9884d5 (kshadow still in it); the multi-minute build phase let `jarvis-repo-refresh` check out the Kafka retire (e10e4ed); by 16:04 the live `docker-compose.yml` no longer defined kshadow, so `compose restart kshadow` died with *"no such service: kshadow"*, the deploy failed (pending range stuck, fix job filed) — and the rollback's retag failed too ("No such image"). Fixed: gather snapshots the compose file it parsed into the run's temp dir and every compose command runs `-f <snapshot> --project-directory <tree>`, so plan and execution see the same service set. A service retired mid-deploy is then restarted per the snapshot's definition (harmless); compose never removes containers, so its retirement still needs the manual stop the retire note prescribes.
- **A merge that introduces a service failed the whole deploy (2026-12-22, ab81767..c9274f5).** PR #831 added `jarvis-benchrun` (unit, scripts, spec). The plan said `install unit jarvis-benchrun.service` and `restart host jarvis-benchrun.service`; Apply found no unit file on the host, notified *"adds unit …: not installed (enable it by hand)"*, skipped the install — and then restarted the target anyway: *"Failed to restart jarvis-benchrun.service: Unit jarvis-benchrun.service not found."* The deploy failed, its rollback failed the same way ("needs a hand"), the range stayed pending and an error-queue fix job was filed, while resourced and dashboard had already been restarted for nothing. A first install needs the binary too, which only `scripts/install_benchrun.sh` does, so no automatic path could have succeeded. Fixed: the planner asks which units the host knows (`Input.HostUnits`) and turns an unknown one into a `MANUAL` step naming its install script; Apply skips such a target instead of failing it. The service was installed by hand the same day and the range redeployed clean.
- **A pinned install fails.** The installer runs from the deploy tree after all builds succeed. Its failure is reported, the range stays `pending_old`, and no unit, binary or service restart is attempted; rerun the range after fixing the installer. A pinned copy is not rolled back because it is not a running service.
- **Error queue (eq-3).** A failed deploy range (Apply returned an error) is reported to `internal/errq` (source `deploy-apply`, anchor entry `deploy-<old>-<new>`, tail = the apply log). The pending range is still retried on the next merge. A job store that will not open is logged, never fatal.
