# queue-page-redesign-status — the redesign was planned, never started; the old page kept absorbing features instead

## What was asked (2026-11-10, chat-1794263128-a1f4)

Total redesign of the queue webpage: "incohesive… consider all current features, potential
additional features, good design. Use graphics, moving features, make it mobile friendly.
Intuitive. I like purple — use it as a color… don't break the old site. Just make a better
one. When we're happy, we can sunset the old one."

That became Plane project **WRD** (Website Redesign, project id `930ca4b4`): epic WRD-1 plus
12 tasks WRD-2..13 (inventory → design spec → scaffold on a new route → core views →
extras → visual pass → mobile pass → a11y → parity → cutover/sunset). **All 13 items are
still in Backlog** (checked live 2026-12-02). The 11-09 note says the first build tasks "await his go" — the plan has been waiting on
his sign-off for ~3 weeks.

A second, overlapping plan exists: kanban epic "Make new interactive queue dashboard"
(2026-10-27) — 4 stacked queue lists with drag between queues — 6 tasks, also all backlog.

## What actually shipped since (all in-place on the old page, no new page)

- **System map** `/map` — real SVG graphic, 52 nodes/122 edges, live health per spec;
  deployed 11-20 (PR #273), linked from the queue page.
- **Benchmarks** `/benchmarks` — MoE runs page (PR #260, 11-18).
- **Machine view** (EVB-30) + swap-window panel (EVB-27) + measured-VRAM card (EVB-28).
- **Secrets page** (write-only), **kanban page** with comment threads, **plans section**,
  **job-log pages** `/logs` + `/jobs/{id}` with live streaming transcript.
- **Pagination** — Agent Jobs / Approvals / Jobs lists load 25 at a time, "older stay on disk".
- **Queue section** itself: photo band with in-flight job + live log, drag-reorder within a
  band, drop into another band to reclassify, band-order control, Edit job text, Gallery link.

## Gap against the ask

| Ask | State |
|---|---|
| Purple as **anchor** color | ✗ — page is the GitHub-dark palette; `--purple: #bc8cff` exists but is one accent (photo band, cost numbers, machine warn) |
| Graphics, moving features | ~ — `/map` is a genuine graphic; the queue page is plain text lists with 5 s polling, no motion, no icons |
| Mobile friendly | ~ — viewport meta + two bolted-on media queries (900/640 px: grid collapse, bigger drag handle); desktop-first 960 px single column, no mobile nav |
| Intuitive | ? — the queue section needs a dense explanatory paragraph under its title, which is the tell |
| Build **beside** the old (new route) | ✗ — nothing new exists; the ask was effectively executed as in-place iteration |
| Sunset the old | N/A — nothing to sunset yet; WRD-13 (cutover/sunset, gated on sign-off) is the designated task |

Net: the old page is healthier and more featureful than on 11-10, but the incoherence
Nathan named got *worse* (queue + machine + kafka + cost + jobs + plans + approvals +
talk-to-worker + link row, no nav, no shared visual system). The redesign is still the
right call; it just never started.

## Options

1. **Design-first unblock (recommended).** Run WRD-2 (inventory — this note is ~80 % of
   it) + WRD-3 (design spec: purple design tokens, motion budget, mobile layout, nav) as
   one small job, and get Nathan's sign-off on the spec before any code. De-risks 11 of
   12 tasks for a fraction of the cost, and converts 3 weeks of "awaiting go" into a
   concrete yes/no.
2. **Full WRD plan as written.** After sign-off, WRD-4 scaffolds the new site on a new
   route (`/v2`, old stays at `/`), then core views → passes → parity → cutover. This is
   the only option that honors "build beside the old, sunset later" literally. ~2–3 weeks
   of rounds.
3. **Visual+mobile pass on the old page (WRD-9/10/11 only, no new route).** Cheapest;
   keeps one page; but leaves the incoherence unaddressed and there is nothing to sunset —
   the ask's core ("make a better one") is unmet.
4. **Fold the 10-27 kanban epic in.** The 4-stacked-lists + drag-between-queues work is a
   duplicate of WRD-5 (queue overview). Build it once, in the new page; close or
   re-parent the kanban tasks so there aren't two plans for the same feature.

Recommendation: **option 1 now, then 2, with 4 applied as scoping** (re-parent the kanban
epic under WRD-5 before WRD-5 is built). Option 3 only if he says the old page is fine
and just needs a facelift.

## Sunset plan for the old page (when the new one exists)

1. **Gate:** WRD-12 parity — every old-page feature reachable from the new page: bands +
   drag/reorder/reclassify, edit, live logs, machine + swap window, cost, approvals,
   plans, kafka shadow, talk-to-worker, secrets/kanban/map/benchmarks links.
2. **Cutover (WRD-13):** new site at `/`, old site preserved one step at `/classic` (or
   `/v1`) — never deleted on day one; announce the change on Discord with the new URL.
3. **Bake:** ≥2 weeks without a regression report.
4. **Delete:** one PR removes the old template + dead JS (house pattern, cf. the kanban
   swap-in task: "delete the old section and its dead markup/JS; keep the `/api/queue*`
   endpoints the new view uses"), build+vet+test green, live-verified on :8080 with the
   real queue, mobile-width check, spec (`specs/dashboard.md`) updated in the same PR,
   dashboard image rebuilt and recreated.
