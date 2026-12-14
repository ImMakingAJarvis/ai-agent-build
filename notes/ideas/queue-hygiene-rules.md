# queue-hygiene-rules — a standing prune for the 150 dead jobs

## What I found

The store has 682 job dirs; only **4 are active** (1 ready, 1 running, 2
waiting). The other **150 in failed/parked are dead weight, and 148 of them
can never run**:

- **63 failed** — 53 distinct requests, 10 are repeats (7× "photo: CDJ",
  3× "test image", 3× "chatbot slow"). Every failure cause is environmental
  or transient and was never retried or cleaned: `no delivery marker`
  (photo), `Autocompact is thrashing` (context overflow), `500 image input
  is not supported` (brain has no mmproj), `Invalid API key` (expired sonnet
  key). None is a job we'd want to run twice.
- **87 parked — 85 are chain-dead.** `SweepDeps` parks a ready job whose
  dependency is failed/skipped/**missing**, and nothing reaps them: once
  parked behind a terminal blocker a job stays parked forever. The blockers:
  `j0-2:missing` kills **59** (the whole PostgreSQL→dashboard→events→
  Discord-bot plan, blocked on a job that does not exist in the store),
  Reel `-6:failed` kills 10, `moe128k-glm-400:failed` 6, t2i `-2/-3:failed`
  10, epic `-18:failed` 5. Only **2 parked are live** (manually stopped, no
  broken chain): `chat-1793872182-6ee3`, `chat-1795122486-b174`.
- **Age**: nothing is >32 days old; failed skews 7–32d (34 of 63 are ≥30d).

So the queue is not *deep* (4 active) — it is **cluttered**: a third of all
job records are dead, and they muddle `jarvis-jobs list`, the dashboard
panel, and the vector-graph job index.

## How the store supports — and lacks — a prune

- `state.json` carries `status`, `dep_block`, and for failed jobs
  `finished_at` (so failed age is exact). Parked jobs have no terminal
  timestamp — age must fall back to `created_at` (over-states age; safe but
  imprecise). There is no `changed_at` field.
- The only removal primitive is `skip` (`SetStatus(id, Skipped)` →
  `SweepDeps`). There is no `delete` and no `prune`.
- **Skipping a chain head does not release its dependents**: `DepBlocker`
  treats `skipped` as a broken dep exactly like `failed`, so the 59 `j0-2`
  dependents would just re-park as `dep:skipped`. Clearing a dead chain
  requires skipping each member. No chain-aware command exists.
- `jarvis-jobs audit` is the NoBrakes auto-execution log, not queue hygiene.
  There is no hygiene audit today.

## Options

1. **`jarvis-jobs prune`** (new, ~100 LoC): compute the dead set — `failed`
   with age > 7d, or `parked` with a transitive ancestor in {failed,
   skipped, missing} and time-since-dead > 7d — print it (dry-run default),
   and with `--yes` skip each. Reuses `DepBlocker`/the sweep's transitive
   logic. Pure file I/O, no model, idempotent, auditable. One-time payoff:
   `jarvis-jobs prune --yes` clears the current 148 in a single run.
2. **Daily timer** `jarvis-jobs-prune.timer` (systemd/, same pattern as
   `think_topup`) running `jarvis-jobs prune --yes --age 7d`, logging to a
   prune audit. Deterministic, and it runs even during photo swap windows
   (needs no GPU).
3. **Visibility**: add `active` and `dead` counts to the dashboard queue
   panel and to `think_digest.py`, so a spike DMs in the morning ("N dead
   jobs pruned; M remain").
4. **Chain-aware prune** (bigger, defer): `skip-chain <head>` that skips a
   head plus all transitively-dead dependents at once, *or* make
   `SweepDeps` reap (auto-skip a parked job whose blocker is terminal and
   older than N days). The sweep-reap is the most structural fix but changes
   core queue semantics — higher risk, keep it separate.
5. **Add `changed_at` to `state.json`** so "time-since-dead" is exact for
   parked jobs instead of the `created_at` fallback.

## Recommendation

Ship **1 + 2 + 3**: the `prune` command, a daily timer, and dashboard/
digest visibility. The **trigger metric is the dead count**:

    dead = |{failed, now - finished_at > 7d} ∪
           {parked, broken-ancestor, time-since-dead > 7d}|

Run the prune on a **fixed daily cadence** (self-maintaining; dead weight
accrues slowly) and use `dead > 15` as the **alert threshold** in the digest
rather than a separate trigger — the cadence already prunes, the number
tells you when something is wrong. The 7-day window doubles as a **grace
period**: a chain head can still be requeued to revive its dependents within
a week; after that we assume abandoned and skip. Auto-skip is deliberately
conservative — it never touches the 2 live parked jobs (no broken chain) or
a fresh failure (under 7d). Defer options 4 and 5 until the per-job prune
has run for a couple of weeks.

Net effect: the queue stays at "small active + a think floor of 3", dead
weight trends to ~0, and the one-time `prune --yes` takes the store from 150
dead to ~2 — the two genuinely-parked jobs a human should decide on
(requeue or skip by hand).
