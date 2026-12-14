# verify-live-adherence — the done bar is mostly met; the gap is deploy + silent "not verified"

**Method.** Audited the last 23 PR-backed done jobs in `notes/agent/done.md`
(#290–#322, 2026-11-22 → 12-05; the last 20 done jobs overall are ~16 think
jobs, which ship no code). For each PR: body text for live-verify/deploy/NVL
evidence, file list for `specs/`, mergedAt, cross-checked against the running
stack (container start times, image build times). Corpus kept in
`/tmp/dod-audit/pr-*.json` (rebuildable with `gh pr view N --json ...`).

**Numbers (23 PRs; "applicable" = 18 behavior-changing code/script jobs).**

| axis | result |
|---|---|
| Verified live, strong evidence | **11/18** (61%) — in-container tests on the owner path, live TTFA, live HA `play_media`, live Plane API, live-log forensics |
| Honest `NOT VERIFIED LIVE` for a scoped path (browser drive) | 2/18 (#294, #299) — both used correctly |
| Verified on new code, but the **running service never got it** | 1/18 — **#304**: PR body "3 stuck jobs woken live", then "## Deploy (after merge)" that never ran. Mechanically confirmed: switchboard image built 2026-11-13, merged 2026-11-30, container started 2026-11-14. The wake-timeout fix is not live; the 12-05 mailbox-staleness think found the gap still open. Only a later *think* job caught it — no gate did. |
| Silent — no live evidence, no NVL marker | 3/18 (#305, #308, #321) — 22% of applicable jobs have neither proof nor an honest marker |
| Deployed (running thing = new thing) | 13/18 confirmed (several corroborated by container Up-times matching merge dates); 3 partial (#300 launcher only, #318/#321 PRs still open, #321 restart deferred); 1 no (#304); 1 undocumented (#305) |
| `NOT VERIFIED LIVE` marker present | 2/23 — never misused, but opt-in prose; missing in 4 places it was warranted |
| Spec updated in the same PR | 17/23. Real gaps: #318 (new `cast_audio` CLI + external system, no spec), #300 (launcher script, defensible). `go test ./specs` enforces spec *existence*, not *freshness*, and doesn't cover `scripts/`. |
| Marked done while PR still open | 4/23 (#318 open 5 days at audit) — done ≠ merged ≠ deployed |

**Where the bar stands vs existing gates.** (a) build+test is gated
(`go build/vet/test`); (d) spec existence is gated (spec test); the review
flow is a second pair of eyes on the PR. Nobody mechanically touches
(b) verified-live or (c) deployed: `jarvis-jobs finish <id> 0` calls
`Runner.Finish` (internal/agentjob/run.go:1055) with no verify field, and the
Job struct has no Verify/Deployed state — done is declared as a bare exit
code and the PR body is free text the owner merges.

**Options (cheapest first).**
1. **Digest adherence line** (~40 lines in `scripts/think_digest.py`): one
   line/day — last 10 done build jobs: live-attested %, NVL, deploy
   deferred/missing, spec-in-PR. Measurement only, zero risk; starts the
   standing record this note bootstraps.
2. **Finish-time attestation (the gate)** (~100–150 lines): `jarvis-jobs
   finish` requires, for `class=build` (exempt via `EffectiveClass`,
   think/docs pass), `--verify live|nvl|deferred <one line>` and
   `--deploy deployed|deferred|na <one line>`; stored on the Job in
   state.json; dashboard/digest render them. This is the done bar at the
   exact moment it is declared — distinct from the test gate (it re-tests
   nothing) and the review flow (it adds no second opinion); it forces the
   claim to exist and to be structured. #304-class jobs would have had to
   write `--deploy deferred <reason>` and become visible.
3. **Stack drift probe** (~200 lines): `jarvis-stack-status` compares each
   service's running image/binary build time vs the newest merged PR
   touching that service's files (specs already name services/units/
   binaries, so the mapping is free); watchdog DMs on drift > N days.
   Catches #304 mechanically, after the fact, with no self-report.
4. **Spec `verify_live` probe at finish (end-state)**: optional front-matter
   one-liner per spec (owner-path check) run by `finish 0`; done is refused
   if it fails. Strongest (no self-report at all) but needs 40+ probes and
   owner paths with ears/eyes/browsers flake — keep as the end-state.

Rejected: PR-body text lint (brittle grep; the merge gate is the owner's,
not ours) and Stop-hook note-file grep (free text, same brittleness).

**Recommendation.** Ship (1) first — it turns this one-off audit into a
daily number at trivial cost — then (2) as the actual gate on the done bar.
Add (3) if drift keeps slipping through; (4) as the end-state.
Immediate non-gate fix this note surfaced: #304's switchboard rebuild+up is
still owed (`docker compose build switchboard && up -d switchboard`) —
queue it as its own small job.
