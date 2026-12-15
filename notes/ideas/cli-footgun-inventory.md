# cli-footgun-inventory — the jarvis-*/gh footgun graveyard: 7 named, 1 fixed, 2 clusters worth a PR

Scope: CLI/tooling footguns only — things the `jarvis-*`/`gh` surface does or
omits that cost rounds. Model-specific gotchas (vision-500, no mmproj) belong
to the model-swap-knowledge-gap thread; operational procedures (swap bracket,
429 raw-API workaround) to runbook-coverage. This note is the inventory and
the standardisation picks, not the runbooks.

## Inventory (where documented · what it cost · fix)

1. **`jarvis-jobs finish <id> <n>` exit-code semantics.** The second arg is
   the agent exit code (0=done, else failed); passing 1 on a successful round
   strands the job failed. Docs: memory `jarvis-jobs-finish-exit-code`,
   `notes/agent/system.md` (11-06 line), the round prompt itself. Cost: one
   logged incident (11-06, PR #175, 5 min to correct), but it feeds the
   `failed` pile — 67 failed jobs in the queue today, a mix of genuine engine
   deaths and finish-semantics casualties. Fix (CLI): optional code with
   explicit aliases `jarvis-jobs done <id>` / `fail <id>`; bare `finish` warns.

2. **`finish` on a non-running job is a silent no-op; mark-running/Recover
   race.** `Runner.finish` on Ready keeps it Ready and discards the exit
   code; `mark-running` writes Running *without a PID* and `Store.Recover`
   reaps PID-less running on every tick/`list`/PhotoReady (the dep sweep
   deliberately exempts them, Recover does not). Docs: memory
   `jarvis-jobs-finish-needs-running-status`, `system.md` (11-12, 11-13
   lines), `notes/ideas/standin-finish-race.md`, `notes/ideas/job-store-reliability.md`
   (12-06 root-cause analysis). Cost: **the most expensive cluster** — four
   loop incidents in one week (ELR-129/130/134, elr-m4-9e, all 11-29):
   finished work re-dispatched, stand-in rounds burned, Done cards regressed
   to In Progress on re-entry. Fix (CLI, one small PR): finish becomes a
   guarded transition — Ready→Done idempotent, any other surprise prints the
   exact next action instead of rc=0; Recover gets the PID-less exemption the
   sweep already has.

3. **Owner-message hook eats `jarvis-jobs message` briefs.** The hook drains
   `$JARVIS_DATA_DIR/inbox` and `rm -f`s each file on the *running* round's
   next hook fire, so an agent-queued brief never reaches the next round.
   Docs: memory `owner-message-hook-eats-agent-briefs`, `system.md` (11-18).
   Cost: one logged hit (11-18, MoE 128K handoff — brief lost, resent via
   mailbox). Fix (CLI + doc): the name is the trap — either `message` writes a
   next-round brief field the hook never drains, or it prints a loud
   "this round only" warning; handoff discipline stays `jarvis-mq tell`.

4. **`gh` 401 on stale stored token while git push works.** Docs: memory
   `gh-auth-stale-use-ghapp-token`, `docs/github-access.md`, `system.md`
   (10-28). Cost: recurring per-round 401s; the current workaround is a
   discipline prefix `GH_TOKEN=$(ghapp-token)` on every gh call. Fix (CLI): a
   `jarvis-gh` wrapper that injects the fresh app token — deletes the prefix
   from every future round.

5. **`gh pr edit` broken on this repo (Projects-classic GraphQL error) and
   the edit silently does not land.** Docs: memory
   `gh-pr-edit-broken-use-api-patch`, conversation note 11-09. Cost: one
   logged hit (11-02); worst failure mode in the set — a no-op that looks
   like success, so rounds retry or believe the PR was updated. Fix (CLI):
   `jarvis-gh pr-edit` via REST PATCH on `pulls/<n>` (natural home in #4).

6. **`jarvis-board` / `jarvis-discord notify --item` hang 2 min under Plane
   429 storms.** Docs: memory `plane-api-quirks` (longest footgun file in the
   graveyard), `system.md` lines from 11-22 → 11-29. Cost: the most
   *repeatedly* hit footgun — a 429 storm >1 h on 11-22, then per-round 2-min
   hangs with hand-rolled workarounds (raw v1 API with the admin key, send
   without `--item`) every time through 11-29. Sub-footgun: piping these CLIs
   through `| head`/`| tail` reports rc=0 for a dead write (ELR-17: two state
   transitions silently lost). Fix (CLI): honor Retry-After + fail fast with
   non-zero before the 2-min context dies; `notify --item` should resolve the
   board link *after* a successful send, not before; doc line: never pipe.

7. **`driver:` lines in a job body flip the spec driver to local.** agent-run
   extracted the driver with `sed -n 's/^driver: //p'` over `jarvis-jobs
   show`, which prints the resolved header *and* the body — a copied
   `driver:`/`status:` block in the body made the match multi-line and the
   job fell back to the last-round driver. Docs: memory
   `agent-run-driver-extract-bug`, `done.md` (12-05). Cost: 12-04, an
   ELR-83 sonnet job ("never run it from a local round") dispatched to the
   local brain **4× in one day**. Status: **fixed 12-05** (PR #321, `| head -1`
   in agent-run + jarvis-swap, deployed). Residual: warn at enqueue when a
   body starts with a `status:`/`driver:` header block.

Adjacent (noted, out of scope): `pkill -f` pattern kills the live deployment
and its own shell (CLAUDE.md hard rule #8 already); conflict-marker
contamination into main (doc: grep before commit); Nathan merging mid-round
stranding notes (discipline: check `state,mergedAt` at the final gate).

## Options / next steps

- **O1 — PR "jarvis-jobs finish semantics":** guarded finish (Ready→Done
  idempotent, loud otherwise), `done`/`fail` aliases, Recover PID-less
  exemption. ~50 lines in `internal/agentjob`; absorbs the
  `standin-finish-race.md` and `job-store-reliability.md` recommendations
  (do it once, as this PR).
- **O2 — PR "jarvis-gh wrapper":** auto `GH_TOKEN=$(ghapp-token)`, REST
  `pr-edit`, and a printed delivery/verification line for every mutation.
  Doc lines land in `docs/github-access.md` in the same PR.
- **O3 — PR "board CLIs 429 hardening":** Retry-After + fail-fast deadline +
  post-send `--item` link resolution in `jarvis-board`/`jarvis-discord`; the
  never-pipe line goes to `docs/agent-jobs.md`.
- **O4 — doc consolidation pass:** a "CLI footguns" appendix in
  `docs/agent-jobs.md` + `docs/github-access.md` distilled from the memory
  files — per-model memory does not survive a model swap; repo docs do.
  Cheapest way to make the graveyard durable.
- **O5 (optional) — `jarvis-jobs doctor`:** audit the 67-job failed pile for
  finish-semantics casualties (re-dispatched, exit-code no-ops) and report or
  re-finish them; detection half of `job-store-reliability.md`.

## Recommendation

**O1 first, then O2, with O4 folded into both** (definition of done: the doc
line ships with the code). O1 attacks the costliest root cause — the
re-dispatch loop that burned four incidents in one week — and the 12-06
`job-store-reliability` analysis already specifies the fix, so O1 is
well-bounded. O2 is small and deletes the single most-typed manual prefix in
every round. Hold O3 until the next 429 storm gives a concrete repro (the
workaround is known and cheap); run O5 only if the doctor's first audit
shows finish casualties hiding in the failed pile. #7 is already closed —
the only leftover is the enqueue-time header warning, which can ride in O1.
