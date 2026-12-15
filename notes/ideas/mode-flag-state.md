# mode-flag-state — the three NoBrakes switches: where they live, what they change, live values, doc gaps

## Where each flag persists

All in the stack's Redis (`jarvis-redis`, 127.0.0.1:6379, loopback-only, no password),
namespaced `nobrakes:`. Values are plain `"on"`/`"off"` strings; a missing or corrupt
key reads as `"off"` (fail-safe). Every control surface — the Discord commands
(jarvis-chat container), the `jarvis-jobs` CLI, the brain's hermes actions, and the
agent-run checkpoint buttons — funnels into the same `internal/nobrakes` store and the
same shared confirmation strings, so the owner hears identical words everywhere.

| Switch | Key | Written by | Read by (what it actually changes) |
|---|---|---|---|
| auto mode | `nobrakes:auto_mode` | `!automode on/off`, `jarvis-jobs automode`, brain `set_automode`, "Auto mode" checkpoint button | **Only the nightly gate**: `jarvis-jobs nightly` at the top of every loop iteration — when on and today's UTC window unprocessed (`nobrakes:nightly_flag`), moves all parked nightly-tagged jobs (kanban nightly designation canonical, job tag fallback) to ready, once per UTC day. Nothing else reads it. |
| full auto | `nobrakes:full_auto` | `!fullauto on <reviewer>` / `off`, `jarvis-jobs fullauto`, brain `set_fullauto`, "Full auto" button | **The dispatch path in `scripts/agent-run`**: when on, the loop skips the "who runs it?" checkpoint, runs the next ready job immediately on the job's spec driver (fallback: last round's driver, then local), DMs "Full auto: running …" once per job, and idle-polls every 60 s on an empty queue instead of asking. Auto rounds run via `run -auto`, which takes the `nobrakes:running` marker (at most one concurrent auto job). The spec driver is authoritative only under full auto. |
| keep going | `nobrakes:keep_going` | `!keepgoing on/off`, `jarvis-jobs keepgoing`, "Keep going" button | **Only the auto-failure path**: when an auto round ends failed, the loop calls `jarvis-jobs failnote` (Discord notice, no flag writes) instead of `jarvis-jobs autopause` (which sets `auto_mode` **and** `full_auto` off and notifies). `Pause` deliberately never touches keep_going. It starts nothing by itself. |
| (companion) | `nobrakes:full_auto_reviewer` | `!fullauto on <reviewer>` only — validated against `config/review.yaml` first; `!fullauto off` clears it | **No code reads it.** Only the Discord confirmation read-back. |
| (state) | `nobrakes:nightly_flag` | the nightly gate (UTC date stamp) | the nightly gate (idempotency) |
| (state) | `nobrakes:running` | `jarvis-jobs run -auto` (released when the round ends; stale markers taken over) | `run -auto` (one-auto-job guard) |

## Wake behaviour (an asymmetry worth knowing)

- `!fullauto on` (Discord) and brain `set_fullauto`: **wake the agent-run loop** if it
  is stopped (`nobrakes.WakeLoop` → `/usr/local/bin/agent-run-restart`, which respects
  inhibit files), and the confirmation appends a note about it.
- `jarvis-jobs fullauto on` (CLI): **no wake** — prints `on` and stops. With the loop
  stopped the flag sits inert until the loop starts. This difference is undocumented.
- `!automode on`: no wake on any surface; the Discord handler appends "the agent-run
  loop is stopped, so nothing will run until it is started" — deliberately does not
  start it.
- `!keepgoing`: no loop interaction at set time, on any surface.

## Live values (2026-11-27 17:44, `docker exec jarvis-redis redis-cli`)

`auto_mode=off`, `full_auto=on`, `full_auto_reviewer=sonnet`, `keep_going` **absent**
(reads off), `nightly_flag=2026-11-09` (stale), `running=think-mode-flag-state` —
i.e. this very round, dispatched under the full-auto guard. So the machine is currently:
loop runs every ready job without asking (why the think jobs come through unattended);
an auto failure would turn off both `auto_mode` and `full_auto` and DM; the nightly
window has been dormant since Nov 9 (consistent with auto_mode off).

## What is documented outside the agent's own CLAUDE.md

All three switches are well covered: `docs/nobrakes/redis.md` (canonical key table +
semantics + Go helper), `docs/nobrakes/safety.md` (the three guarantees + how to
verify), `docs/discord.md` (the commands), `docs/agent-run.md` (full auto + spec-driver
authority), `docs/idle-work.md` (leaving it on overnight + kill switches),
`specs/chat.md` and `specs/jarvis-jobs.md`. The agent's own CLAUDE.md carries only the
standing rule "a mode change is a switch, not a job" (source: `docs/agent-claude.md`
line 93). Nothing about the flags lives *only* in the agent's CLAUDE.md.

## Gaps found

1. **`full_auto_reviewer` is write-only.** Stored, validated, cleared, and read back in
   the confirmation — but no code routes reviews from it and no CLI can print it
   (`jarvis-jobs fullauto` prints only on/off). The confirmation's promise ("PRs it
   opens will be reviewed by sonnet") is convention-only: the agent's reviewer-flow rule
   happens to pick sonnet for code PRs anyway, but `!fullauto on planner` would change
   nothing in code.
2. **No live flag state on the dashboard/queue site.** The dashboard exposes only
   `GET /api/nobrakes/audit` (the audit log); no template shows the switch values. The
   owner can't see which mode the machine is in from any LAN surface — only by asking
   or digging in Redis.
3. **The CLI wake asymmetry** (above) is undocumented in `redis.md`.
4. **`reviewauto` caps are unwired.** `max_open_prs`, the $10/month cloud-review spend
   cap and the risk rating are built and unit-tested in `internal/reviewauto`, but have
   no non-test callers in the main tree — full auto's PR caps are convention-only too.
   Probably a still-unbuilt job of the 13-job pr-review-queues build; verify before
   treating as a bug.
5. **Minor:** `redis.md` says the flag keys are "pre-created at install time" and that
   `EnsureDefaults` fills gaps at runtime, but `EnsureDefaults` has no callers and
   `keep_going` is in fact absent, not `"off"`. Harmless (missing reads off) but the doc
   overstates the guarantee.

## Options

1. **NoBrakes tile on the dashboard**: flag values + running marker + latest audit line
   behind a small `/api/nobrakes/state` endpoint. The owner sees the machine's mode at
   a glance; this closes the biggest blind spot (gap 2).
2. **Give `full_auto_reviewer` a consumer**: cheapest = `jarvis-review request`
   defaults to the stored reviewer when `--reviewer` is omitted (plus print it in
   `jarvis-jobs fullauto`); stronger = the loop injects it. Or, if it is meant to be
   decorative, say so in the confirmation and `redis.md`.
3. **One-liner**: make `cmdFullAuto` call `WakeLoop` like the other surfaces, or
   document the asymmetry in `redis.md`.
4. **Verify the `reviewauto` wiring status** against the pr-review-queues build plan;
   if a job is missing, that is the real work to queue.

## Recommendation

The flag system itself is sound — one store, fail-safe reads, shared confirmations,
documented at the canonical level — so leave the code as is. Highest value per line is
option 1 (the dashboard tile): today the owner has no way to check the mode from the
LAN UI, which is exactly the state a think round like this one exists to surface.
Option 2 next: either wire the reviewer key into `jarvis-review`'s default or mark it
informational in the confirmation. Options 3–4 are one-liners to fold into whichever
PR next touches those files. Nothing here is urgent while `full_auto=on` behaves; let
the 08:00 digest decide what becomes real work.
