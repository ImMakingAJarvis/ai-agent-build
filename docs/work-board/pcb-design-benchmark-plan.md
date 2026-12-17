# PCB design benchmark: Claude designs, Qwen builds

Nathan (2026-12-16, voice): benchmark the local model (Qwen) on PCB work.
Claude writes a small design brief; Qwen does the coding/layout work;
compare against Claude's own result, with tokens counted. Use the Fujitsu
AirStage ESP32 dongle as the reference design.

Reference (already built by Claude, the "gold" answer):
`~/Documents/Home Projects/fujitsu-airstage-esp32/` — `hardware/main.ato`
(atopile, 200 lines), `hardware/BOM.md`, `tools/layout_all.sh`
(netlist -> place -> route -> silkscreen -> KiCad DRC), `sim/run_sims.py`.

## Two handoffs

1. **Circuit**: Claude writes a light circuit spec (blocks, nets, key
   parts, pin map, constraints). Qwen writes the atopile `main.ato`
   (+ part files). Check: `ato build` passes, netlist matches the gold
   netlist (same parts/nets, ignoring refdes), `sim/run_sims.py` passes.
2. **Layout**: Claude writes a rough placement plan (board outline, where
   the connector, XIAO, buck, level shifters go). Qwen runs/edits the
   placement + routing. Check: KiCad DRC clean, board size/holes met,
   compare with gold layout.

## Steering levels (per stage; each is one task on the worker)

- **L-solo (control)** — Qwen gets only the one-line goal and works with no
  brief and no notes: it designs the circuit and the layout itself. This
  shows what the local model does unaided, and what Claude's briefs buy.
- L0 — goal only ("dongle for this heat pump port, fits the 46x34 slot").
- L1 — + block diagram and part list.
- L2 — + full pin/net map (the header docstring of main.ato).
- L3 — + near-final code skeleton / exact placement coordinates.

## Isolation (so the runs are fair)

Qwen works in an empty scratch directory, not the reference project: no
copy of `main.ato`, README, docs, BOM, `archive/`, or `notes/**` — and
the job must not read `notes/conversations/` either (agent notes may
describe the design). Only the brief for that level goes in.

What a worker can reach today (docs/agent-notes.md, specs/memory.md): the
**vector graph** (`memory` service :8101, `POST /search`) indexes every past
job spec/state/transcript, the queue, kanban comments, all repo docs and
`notes/**`; plus `notes/agent/{done,system,asked}.md` and `jarvis-notes`.
So a benchmark job could "remember" the AirStage design — including this
plan and today's conversation note. For every benchmark run:
- no network route to `memory:8101` (or run with it disabled);
- not in the repo checkout: scratch dir outside it, `notes/` absent;
- benchmark job transcripts excluded from the index (or re-indexed away)
  so run N+1 cannot read run N's answer — each run starts cold;
- Claude's own auto-memory is not loaded for Qwen.
To test what memory adds, make it a separate arm: same L-level, memory ON. Gold stays
outside, used only by the checker.

## Measure per run

Tokens in/out (local model + Claude's brief), wall time, pass/fail of
each check above, DRC error count, number of fix rounds. Report the cost
of "Claude briefs + Qwen builds" against "Claude builds alone".

## First step

Run stage 1 at L0..L3 on the AirStage circuit. Gold = current main.ato.
Checker: `scripts/pcb_bench_check.py GOLD.kicad_pcb CAND.kicad_pcb` (built
2026-12-16, tested in `scripts/pcb_bench_check_test.py`) compares parts and
wiring ignoring refdes/net names/placement; prints a wiring score, exit 0
only when identical. DRC and the SPICE sims still run separately.

Open: the Plane epic (`plane-epic create ... --identifier`) — not created:
`plane-epic`/`jarvis-board` and `~/.config/jarvis/agent.env` exist only on
the homeai box, not on this Mac. Run it there.
