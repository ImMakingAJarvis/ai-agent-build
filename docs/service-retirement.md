# Retiring a service — checklist

A service retirement (Nathan's "Retire" on Discord, or an explicit job)
is **not done when the code PR merges**. The 2026-12-15 Kafka retirement
(PR #701) removed the code, the compose stanzas, `specs/kafka.md` /
`specs/kshadow.md`, the Prometheus scrape job and the dashboard's /kafka
page cleanly — but its "post-merge round" never ran. Six days later the
box still held four exited containers (`jarvis-kafka`, `jarvis-kafka-init`,
`jarvis-kafka-exporter`, `jarvis-kshadow`), three images (~1.3 GB:
`bitnamilegacy/kafka:3.7`, `jarvis/kafka-exporter:local`,
`jarvis/kshadow:local`), the orphaned `ai-agent-build_kafka_data` volume,
and the volume's 2027-01-14 deletion date had no named owner. `docker
compose` never removes containers and nothing deletes built images, so
section 2 below is always manual — which is exactly why it needs a
checklist and an owner in the PR body.

## 1. The code PR

- [ ] Delete the service's code: `cmd/<svc>`, its `internal/<pkg>`s, any
      `docker/<svc>/` config dir it mounted, dashboard pages/templates/
      nav entries/API handlers; `go mod tidy` drops the deps.
- [ ] Remove the compose stanza(s), including top-level volume
      declarations and env other services pass it; `docker compose
      config -q` passes.
- [ ] Remove monitoring references (Prometheus scrape jobs, Grafana
      dashboards and alerts that name it).
- [ ] Delete `specs/<svc>.md` in the same PR — `go test ./specs/` fails
      when a spec names something that no longer exists.
- [ ] Sweep cross-references with `jarvis-impact --base origin/main` plus
      a repo-wide grep for the service name. Historical records (notes/,
      audits, a migration plan's RETIRED banner) stay as they are;
      *live-behaviour* claims in specs/docs get fixed. PR #701 left
      `specs/dashboard.md` describing "a queue tile and a kshadow tile"
      as current behaviour after the kshadow tile was deleted.
- [ ] Lines in shared specs that quote code which still exists stay
      (e.g. the `kafka*` prefix in `jarvis-deploy-apply`'s `never()` at
      `cmd/jarvis-deploy-apply/plan.go` survived the retirement, so
      `specs/README.md` and `specs/jarvis-deploy-apply.md` keep saying
      it).

## 2. The live follow-up — name the round and the owner in the PR body

The PR body must state the follow-up's exact commands, its deadline and
**who runs it** (a named job, a round, or the watchdog). "Post-merge
round" with no owner is how #701's containers survived six days.

- [ ] **Containers**: `docker rm` every exited container of the service
      (`docker ps -a --filter name=<svc>`). Guard: the *name* must match
      the retiring service — never remove a container that merely shares
      an image with something live.
- [ ] **Images**: `docker rmi` each image the service built. Guard, per
      image: no container (running **or** exited) references it —
      `docker ps -a --filter ancestor=<image>` — and no compose file
      declares it. Remove containers first; `rmi` fails on a referenced
      image anyway. Rollback artifacts named in a spec (the brain's
      rollback GGUF, an older `strata:` tag kept for rollback) and
      build-tool images (`golang:`) are **not** leftovers — leave them.
- [ ] **Volumes**: a data volume is kept for the retention the retire
      decision states (Kafka: 30 days from merge → delete on/after
      2027-01-14), then `docker volume rm <project>_<volume>`. The PR
      body carries the deletion date *and* the owner; check the date has
      actually passed before removing.
- [ ] **Verify**: run `scripts/retire-leftovers.sh` (read-only sweep —
      exited containers whose image no compose service declares, and
      images no container references) and confirm nothing remains for
      the retired service. Record the outcome in the PR and
      `jarvis-notes add done "<svc> retirement leftovers removed"`.

## 3. Ongoing sweep

`scripts/retire-leftovers.sh` is the standing guard: run it after any
retirement, and occasionally on its own. It reports only — a hit is a
candidate, and the operator's judgment (section 2's guards) decides.