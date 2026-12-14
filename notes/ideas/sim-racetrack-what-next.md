# sim-racetrack-what-next — keep it; the payoff (auto-lap circuit) was never shipped

Think job 2026-12-12. Question: is the racetrack sim earning its container —
three concrete features that would make it a real demo, or kill it?

## What I found

**The container is nearly free.** `jarvis-sim-racetrack` is a static nginx
page: 15 MiB RAM, 0.00% CPU, no dependencies, no state (`docker rm` is
safe, spec `specs/sim-racetrack.md`). Resource-wise there is no case to
kill it; the only real cost is attention.

**80% of the sim exists and works.** Merged and live at
`http://111.1.2.27:8200/` (verified this round): RAC-2 track + arrow-key
car (#294), RAC-3 top-down 16x8 fake camera (#295/#297), RAC-4 pure
logic-gate engine (#298), RAC-5 circuit editor with MANUAL/AUTO, RESET,
SAVE/LOAD (#299). Every layer has headless node tests.

**The payoff — RAC-6 — was never shipped, and the job is mislabeled
`done`.** Job `sim-rac-demo-docs` ran 6h59m on 2026-11-23 and its own
summary admits the wall-follower circuit could not complete a lap: the
top-down camera shows the car as a single dot, so **heading is invisible
to the circuit**, and corner geometry defeats position-only steering.
No `phase-rac-demo` PR exists; no demo circuit, no "Load demo" button,
no README anywhere in `sim/racetrack/` (grep confirms). The job's own
recorded next step: *make the heading visible (oriented arrow in the
camera), re-derive the circuit over (position, heading) as a pursuit
controller, verify a 300s lap headless, then write the README.*

So the sim is a working editor with nothing to drive: Nathan's original
idea — "make a car go around a track with basic logic circuits" — has
never been demonstrated on the running system. The plan doc
(`docs/sim-racetrack.md`) even anticipated this: the RAC-6 wall-follower
sketch was written for a forward view and had to be re-derived for the
top-down camera Nathan corrected RAC-3 to.

## Concrete options

**F1 — Heading-visible camera (camera v2).** Draw the car in the 16x8
grid as a short oriented arrow (3 pixels: head + two wing pixels)
instead of a single dot. Pure change to `camera.js` (grid stays
`number[][]`, convention unchanged: 1 = car/road-present marker). This
is the unlock — without heading, no gate circuit can steer through the
stadium's semicircular ends. Small, testable, and it fixes exactly the
failure the RAC-6 job recorded.

**F2 — The demo circuit itself.** With F1, re-derive the wall-follower
as a pursuit controller: OR-reduce left/right pixels ahead of the arrow
into `roadOnLeft`/`roadOnRight`; steer toward the open side; throttle
unless both sides are gone. Ship it as `sim/racetrack/demo.json` with a
"Load demo" button (installs the circuit, switches to AUTO) plus the
README (pixel convention, how to wire a circuit, gate-by-gate demo
explanation). Acceptance is the headless lap test the RAC-6 job already
specified: simulate with real physics + camera + `Gates.step()`, assert
≥1 full lap and zero off-road over ~300s. No browser needed to prove it.

**F3 — Headless lap runner CLI.** `node sim/racetrack/lap.js <circuit.json>`
runs any circuit against `sim.js` physics and prints lap time(s),
off-road events, final heading. It is ~90% of the F2 test harness
extracted into a tool. This is what turns the sim from a LAN page into
a **testbed**: future work (e.g. letting `llm.small` or the brain
*search* for circuits — `gates.js` is pure and headless already — or
regression-testing camera/physics changes against known-good circuits)
runs through it. Cheap to add once F2's test exists, and it gives the
container a second audience beyond a human with a browser.

**Rejected/deferred alternatives.**
- *Forward-looking sensor strip* (car-relative proximity row): more
  faithful to "the car sees the road ahead", but Nathan explicitly
  corrected the camera to top-down ("the circuit determines where the
  camera is", 2026-11-22) — don't re-litigate that; F1 gets heading
  without changing the view contract.
- *Kill it*: saves 15 MiB. Not a reason. If Nathan no longer wants the
  demo, the honest move is to freeze (leave the container, close RAC on
  the board), not delete working, tested code.
- *Polish-only (README + dashboard link)*: pointless while AUTO mode
  has nothing to auto with.

## Recommendation

**Keep it, and finish the payoff in one bounded job: F1 + F2 + F3.**
They are one coherent change (camera arrow → pursuit circuit → headless
lap proof → CLI), the approach is already written down in the RAC-6 job
summary, and everything is verifiable headless (`node --test`), so the
round does not need the owner's ears or a browser to prove the lap —
only to *watch* it. Until that ships, the sim is a demo of an editor;
after it, pressing one button makes a logic circuit drive a car around
a track, which is the original idea. Suggested single job: "RAC-6
redo: heading arrow + pursuit demo circuit + lap test + Load demo +
README + lap.js", effort medium, driver local (all headless JS).
Also worth fixing regardless: mark `sim-rac-demo-docs` honestly
(it is `done` but shipped nothing) and move RAC-6 on the Plane board to
its real state.

Cost if done: one round, no GPU, no swap window, no new services.
Risk: the pursuit tuning may need a couple of iterations — but the
headless lap test makes each iteration seconds, not the 7-hour manual
grind the first attempt hit.