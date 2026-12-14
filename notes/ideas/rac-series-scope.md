# rac-series-scope — the RAC series: purpose, end state, the RAC-6 pivot, when to stop stacking

## What the series is, and where it stands

Origin: Nathan's ask in chat (2026-11-21) — a JS toy car on a small race
track, arrow-key drivable, plus a fake camera whose B/W recording feeds a
circuit of logic gates that can drive the car. "Black and white only." The
plan (PR #288, `docs/sim-racetrack.md`) states the point in one line:
*make a car go around a track with basic logic circuits* — an interactive
lesson in what combinational gates can do, framed as a race.

Built so far (5 chained jobs, 5 open PRs):
- RAC-2 track + arrow-key car (#294), RAC-3 fake camera (#295), RAC-3 fix —
  camera rebuilt as a top-down 16x8 view of the whole circuit, car = one
  black pixel, no orientation (#297), RAC-4 headless gate engine,
  `step(circuit, grid)` is a **pure** function — no state elements
  exist (#298), RAC-5 circuit editor UI + AUTO mode (#299).
- The PRs are cumulative: #299 sits 13 commits above main and contains
  everything. All six PRs in the window (#294-#299, incl. the unrelated
  #296 plan-task fix) are MERGEABLE; they opened today 01:00-05:00 UTC.
  The site is live at http://111.1.2.27:8200/ with editor + CAM panel.
- Plane: RAC-2..RAC-5 Done (at PR-open time), RAC-6 Backlog.

**RAC-6 — the payoff job — dead-ended.** It ran 7 h (2.5 kWh) and ran
seven independent searches (brute-force 3^14, 3-way map, hill-climb,
pursuit-derive, center-follower, simulated anneal, turn-radius match).
None laps: best ~0.5-1.5 laps, then stuck oscillating. No PR was opened;
the analysis lives in `notes/conversations/agent-2026-11-23.md`, tuning
scripts were left in `/tmp/rac-tune` (throwaway), work on the
`phase-rac-demo` branch/worktree is unpushed.

## The dead end, precisely (why this is a design decision, not a tuning gap)

Car turn radius R = maxSpeed/steerRate = 220/2.6 = **84.6 px**, tighter
than the 120 px corner radius. The car *can* turn the corner, but a
continuous on/off steer from the centerline cuts inside (turn-circle
nearest point d~49 < 68 px inner wall), so stable cornering is a **weave**
(steer / coast / steer) — and the weave's timing depends on the car's
**heading**, which is not in the camera input (the car is a single dot in
the 16x8 grid, 53 px/pixel). No static pixel->control map can therefore
close the lap; that is a geometric impossibility for this sensor, not a
search failure. Matching R to the corner (steerRate 1.833) was tested and
is only marginally better (1.3-1.5 laps from an outer start): the corner
is not a neutral element, it changes the lateral offset. Widen-the-radius
in the other direction is the wrong lever — the car must turn *tighter*
than the corner, not wider.

## Options for the RAC-6 pivot

**A. Heading in the camera + pursuit circuit** (the RAC-6 round's own
decision). Draw the car as a 2-3 px oriented arrow; the circuit then takes
(position, heading). Pursuit / heading-gated wall-following is a *static*
map over (x, y, psi) — it needs no memory elements, so the RAC-4/RAC-5
contracts stay untouched. The weave emerges from the heading error instead
of needing a timer. Risk: 53 px/pixel quantizes heading to ~8 directions
against an 84.6 px turn radius — possibly too coarse; the camera grid is
configurable, so 32x16 (~26 px/px) is a cheap fallback inside the same job.
Effort: 1-2 rounds, time-boxable.

**B. A circuit with memory.** Add latches/counters to the RAC-4 engine
(`step` becomes stateful), draw them in the RAC-5 editor, and build a
steer/coast sequencer. The biggest diff of the three — and it stacks on
the still-unmerged RAC-4/5 PRs. Memory makes the weave *possible* but does
not *find* it: the tuning/search problem RAC-6 failed remains, with more
expressivity. It is a good "phase 2" demo (the circuit remembers), not the
original ask.

**C. Accept the limit.** C1: redesign the track with very shallow
(stadium) corners so a plain wall-follower is robust by construction —
works, but the toy becomes a boring loop with a trivial circuit. C2
(preferred if A fails): **ship the partial-lap demo as the story.**
"Load demo" drives the car around the open sections and stops gracefully
at the corner that defeats it; the README makes the limit the headline —
the geometry above, gate by gate, is exactly the lesson the series exists
to teach. Small effort, honest end state.

## When to stop stacking

The chain is 13 cumulative commits across 5 PRs — still cheap to merge
while every link is MERGEABLE. Every new RAC job adds another link, and
nothing is on main (or part of any "end state") until the chain merges;
RAC-6's round also shows work leaking into /tmp and worktrees outside git.
Rules:
1. **Merge the chain before queueing further RAC work.** Bottom-up
   (#294 -> #295 -> #297 -> #298 -> #299) keeps each PR reviewable on its
   own; or squash-merge #299 and close the rest if speed matters more.
   (#296 is a different series — merge it too while it is fresh.)
2. Do not queue RAC-6's successor until the pivot (A/B/C) is chosen — no
   new PR stacked on a chain we might re-plan.
3. **The series is done when**: a demo circuit completes a headless 300 s
   lap with zero off-road, the README is in, and "Load demo" on the live
   :8200 page laps the track on its own. If A's time box fails, C2 is the
   terminal state — no RAC-7+.

## Recommendation

1. Merge the stack now (it has been mergeable for hours; the live site
   already serves RAC-5).
2. Take **A with a 2-round time box**: one round for the oriented arrow
   (plus 32x16 grid if 8-direction heading proves too coarse), one round
   for the pursuit circuit + headless lap test + README. Judge success on
   the headless 300 s / zero-off-road lap, not on the browser.
3. If the time box fails, close the series with **C2** (partial-lap demo +
   limit-explaining README) and record B (memory) as an optional future
   phase — do not queue it.
