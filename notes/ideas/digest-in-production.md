# digest-in-production — the 08:00 DM works, but it re-sends stale titles, hides half the notes, and nobody can tell if it is read

2026-12-06, think job. Scope: the artifact itself — `scripts/think_digest.py`
(127 lines, unchanged since it landed) in 17 days of production. Distinct
from `digest-design.md` (the unbuilt night-report spec) and
`think-loop-readout.md` (cadence, floor, backlog consumption).

## What it actually sends

Header + ≤8 one-line titles + overflow + question:

    Overnight thinking: 24 think job(s) done
    - <title>  (notes/ideas/<file>)   × up to 8
    - …and 16 more in notes/ideas/
    Which of these should become real work?

- **Length:** capped message ≈ 1,012 chars (fits). Uncapped on today's
  24-note night it would be 3,687 chars — **1,687 over Discord's 2,000
  limit**. `MAX_NOTES=8` is therefore a hard limit, not a style choice.
- **Journal (11-19 → 12-06, 17 days):** 1 miss (11-19 ENOENT — the timer's
  `ExecStart` points at the working tree, and the tree was on a branch
  without the file), 11 sent, 5 silent ("nothing new"). Heavy nights ran
  15–24 think jobs, so on every heavy night 7–16 titles were hidden behind
  "…and K more".
- **Queue state: none.** The digest carries think-job counts only. The real
  queue — today `ready 5 / failed 67 / parked 87` — never appears, and the
  failed pile's growth (62 on 11-20 → 67 on 12-06) is invisible in the DM.
  The "FAILED (check the Agent Jobs page)" line points at a page that shows
  *all* failures, not just think's.
- **Job counts are also mtime-based** (`state.json` mtime > marker), the
  same fragile signal as the note list — a state file touched by recover or
  requeue re-counts.

## The verified re-send bug

11-21 sent "21 notes, 0 done" — the *same 21 titles* as 11-20. Cause
(confirmed): the notes-only commit `1a07ca7` (11-20 14:31, "notes: … +
notes/ideas", 21 files) rewrote the files, bumping mtimes; `notes_since()`
selects by `mtime > marker`. Notes-only commits are the standing workflow
(nearly daily), so this artifact **systematically re-sends yesterday's list
whenever a notes commit lands** — the owner gets the same digest twice in a
row, with a "0 done" headline that looks like the loop stalled.

## Does Nathan open or react to it?

- **Unmeasurable from this machine.** 0 hits for "Overnight thinking" in the
  recorded Discord logs (`notes/conversations/discord-*.md` cover those
  days) — the bot→owner DMs are not captured, so delivery beyond the CLI's
  exit code is never evidenced.
- `notes/agent/asked.md`: zero digest references. The IDEAS.md vote board
  (the 11-25 decision surface built for exactly this list): **0 of 16
  votes**. The closing question has no recorded answer anywhere.
- `ideas-landing-audit` (11-27): ~7 of ~89 notes became real work; several
  reads as corroboration of things he had already asked, not digest→queue
  reactions. His stated stance (11-21): read everything himself and decide,
  no auto-queued follow-ups — the digest is the surface that honors that.

## Options

1. **Dedupe by content, not mtime** — marker state becomes `{epoch,
   [sha1 of digested notes]}`; a note is "new" iff its hash is absent (or
   select via the job store's `finished_at`, which exists and is
   model-free). ~15 lines; kills the 11-21-class re-send. Switch the
   done/failed counts to `finished_at` in the same edit.
2. **Fit more in the same 2,000** — drop the `(notes/ideas/<file>)` suffix
   from each line (~30 chars; the path is uniform and the overflow line
   already points there) and raise the cap to 15 → 15 of 24 titles visible
   on a heavy night at ~1,600 chars.
3. **One queue-state line** — `Queue: ready 5 · failed 67 (6 think) ·
   parked 87`, ~45 chars from the job store, no model. The only queue fact
   the owner currently gets from this DM is how many think jobs finished.
4. **Log what was sent** — append the message text to a state file (or the
   conversation log) after a successful notify, so "did it land / was it
   read" is answerable. Also recommended in `think-loop-readout` option 1;
   cheapest to do alongside 1.
5. **(Scope call, not a fix)** adopt the `digest-design` night-report spec
   (needs-you / failures / health / cost bands) or not. The evidence here
   is that reaction to the current artifact is unmeasurable — so fix
   1–3 first and let a few weeks of deduped, complete, queue-informed
   digests show whether he reacts before building the bigger spec.

## Recommendation

One small PR to `scripts/think_digest.py`: options **1 + 2 + 3 + 4**
(≤ ~40 lines, no new sources, still model-free at 08:00, still silent when
empty). Hold **5** until the deduped digests show a reaction: if he answers
the question or votes, the night-report spec earns its keep; if he still
doesn't, the fix is to stop asking in the DM and let IDEAS.md / the
dashboard carry the list, with the DM reduced to the queue-state line.
