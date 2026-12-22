# deploy-apply failure recovery — the runbook for a "needs a hand"

`jarvis-deploy-apply` (spec: [specs/jarvis-deploy-apply.md](../specs/jarvis-deploy-apply.md))
retries a failed range on the next run (`pending_old` in
`~/.local/share/jarvis/deploy-apply.state`), so most failures heal by
themselves within ~5 minutes. This runbook is for the case where they do
not: a service FAILED **and its rollback also FAILED** — the deploy's
`needs a hand` notification.

Worked example: the 2026-12-15 incident (deploy range `357c56d..d9884d5`
and `..92aad64`), below.

## 1. Spot it — three signals

| signal | where |
|---|---|
| `FAILED <svc>: …; rolling back` then `rollback of <svc> FAILED (…) — needs a hand` | Discord + `journalctl -t jarvis-deploy-apply` |
| a failed transient unit `jarvis-deploy-apply-<sha>-<ts>.service` | `systemctl --failed 'jarvis-deploy-apply-*'`; the unit name carries the `-old`/`-new` commits |
| an error-queue fix job `fix-deploy-<old>-<new>-1` | `jarvis-jobs show fix-deploy-…`; its notes are the agent's own investigation |

A failed transient unit is **noise until proven otherwise**: the journal
keeps the full story, and the next deploy usually already succeeded
(check the last `result:` line in the journal, or
`cat ~/.local/share/jarvis/deploy-apply.state` — an empty/absent
`pending_old` means the range is fully applied).

## 2. What state the box is left in (verified 2026-12-15)

After a failed-then-failed deploy:

- **No stale running container on an old tag.** The build retags the
  image before `up`; a failed `up`/verify leaves the container either on
  the new image (restart-looping or running) or untouched on the old
  one. `ha` after its verify failure ran fine on the new image once the
  real cause (empty rabbitmq user table) was fixed.
- **Half-built images**: a `jarvis/<svc>:local` tag can point at an
  image that never ran (kshadow's 16:03 build). Harmless;
  `jarvis-image-freshness -stale-only` reports it NO-CONTAINER.
- **Orphan containers**: services retired from compose (the 2026-12-15
  retire, `e10e4ed`, left four of them) leave exited containers behind.
  One of them referenced image `sha256:291da8ee…`, which **no longer
  exists in docker** — it can never start again. Pure garbage: compose
  never removes a container, so retirement does not clean up after
  itself.
- **Failed transient units accumulate**: the launcher
  (`scripts/jarvis-repo-refresh`) uses `systemd-run` without
  `--collect`, so every failed run stays in `systemctl --failed`
  (17 of them as of 2026-12-15).

## 3. The rollback failure itself

`Exec.rollback` (cmd/jarvis-deploy-apply/exec.go) does
`docker tag <oldImageID> <compose image>` → `compose up --force-recreate`
→ verify. `oldImageID` was captured at gather time by inspecting the
compose tag. It failed twice on 2026-12-15 with
`Error response from daemon: No such image: sha256:…` — the captured
image was **gone** by rollback time. Nothing in the repo prunes images;
the deletion mechanism is unproven (candidates: a `docker rmi`/prune by
one of the concurrent fix-job agents, or an unknown actor).

**Consequence: never trust the old-image retag as the recovery path.**
The rollback target may not exist. Recovery is by commit, not by image
id.

## 4. Recovery — by failure class

First, is the service actually down?

    docker inspect jarvis-<svc> --format '{{.State.Status}} {{.Image}}'
    docker logs --tail 30 jarvis-<svc>

**(a) Service running and healthy** (verify caught a transient state, or
the failure was a different target): do nothing. Confirm on the next
deploy's `result:` line. Clean up the failed unit:

    sudo systemctl reset-failed 'jarvis-deploy-apply-*'

**(b) Service down / restart-looping, and the OLD image still exists:**
the rollback simply failed to run; redo it by hand:

    docker tag <oldImageID> <compose image>          # from the fix job's log
    docker compose -p jarvis -f /home/agent/deploy/ai-agent-build/docker-compose.yml \
        up -d --no-deps --force-recreate <svc>

**(c) Service down and the OLD image is gone** (the 2026-12-15 case):
rebuild from the last known-good commit — the `-old` sha is in the failed
unit name (`systemctl list-units --all 'jarvis-deploy-apply-*'`) and in
`pending_old`. **Usually the better move is nothing at all**: the next
deploy retries the whole range from `pending_old` and, with a green
main, lands the new image (that is how kshadow/ha actually recovered).
Only rebuild the old image by hand if the service must stay up *now*:

    git -C /home/agent/deploy/ai-agent-build worktree add /tmp/recover-<svc> <oldsha>
    docker compose -p jarvis-recover -f /tmp/recover-<svc>/docker-compose.yml \
        build <svc>            # tags jarvis/<svc>:local — check the tag first!
    # then (b)'s up --force-recreate, and remove the worktree when done

**(d) Orphan containers from retired services** (exited, not in compose —
list them first, remove one name at a time):

    docker ps -a --filter status=exited --format '{{.Names}}	{{.Image}}'
    docker rm <name>

Before removing any exited container, check it is not a data store with
unbacked-up volume state (`docker inspect <c> --format '{{json .Mounts}}'`).

## 5. What is NOT recorded (gap — proposal filed)

`needs a hand` lives only in the Discord notification and whatever the
fix agent writes in its own job notes. Nothing persistent says "rollback
of <svc> failed; the recovery commands are …". Filed as an improve
proposal: a persistent rollback-failure record (state file + error-queue
payload carrying the old commit and the exact commands), a
rebuild-from-old-commit fallback in `rollback`, and `--collect` on the
`systemd-run` launcher. Until then, this runbook is the procedure.