# plane-bridge-coverage — webhooks fire everywhere; the silent part is the isWatched drop

**Date:** 2026-12-02 (think job `think-plane-bridge-coverage`)

## What I found

**The diff (2026-12-02).** Live Plane workspace `jarvis` has **91 projects**:
19 match `PLANE_PROJECTS` in `agent.env` exactly (E2E, TST, NBR, MOE, QDB, VCH,
T2I, WBD, GLM, RCL, EVB, DRY, WRD, CTX, REV, BWT, RAC, ODO, ELR) — every env
entry resolves, so there is no dead ref today. The other 72 are test junk left
active by the live tests (`p3_test_*`, `p4_live_*`, `p6b_test_*`, probe
projects) plus legacy `AAB`. Three watched projects are archived (TST, NBR,
DRY) — the 5-minute catch-up polls three dead boards needlessly.

**The webhooks are NOT the blind spot.** The webhook is registered
workspace-wide (`EnsureWebhook`, subscribed to `issue` + `issue_comment`), so
it fires for *every* project. The blind spot is the bridge itself:
`HandleWebhook` (internal/bridge/bridge.go:361) drops any event whose
`project_id` is not in `b.cfg.Projects` — a fixed list resolved once at
startup. It logs a generic `webhook event` line (no "dropped: unwatched"
marker), queues no job, and exposes nothing: `/healthz` is bare `ok`, and
`jarvis-stack-status` only checks the systemd unit is active.

**Forensics prove it is active, not theoretical.** Scanning
`~/.local/share/jarvis/plane-bridge/events.jsonl` (711 events): **219 (31%)
fired on unwatched projects and were silently dropped** — including 3 on
`AAB` (a human actor) and events on still-active test projects. The historical
instance of this exact drift: `elr-m2-4-config` (2026-11-25) found `ELR`
missing from `PLANE_PROJECTS` — discovered by an agent noticing by accident,
not by any check.

**The creation path is unverified.** `plane-epic create` appends the
identifier to `PLANE_PROJECTS`, runs `systemctl restart plane-bridge`, prints
"plane-bridge restarted" and exits 0 (cmd/plane-epic/main.go:146). It never
waits for the bridge to come up, never confirms the new project is in the
watch set. If the restart races, the unit fails (Restart=on-failure retries
silently), or a resolve error kills startup, the creator still sees success —
and the new project sits in the blind spot until someone notices.

Secondary signal: the last webhook event is 2026-11-30T03:00Z — with no
heartbeat, "quiet board" and "broken webhook" are indistinguishable.

## Options

1. **plane-epic verifies its own restart (synchronous gate).** After
   `restartBridge()`, poll the bridge for a new `GET /watchlist` endpoint
   (identifiers, from the already-resolved set) and fail non-zero until the
   new identifier appears (timeout ~30 s). This is the direct answer to
   "the check after every plane-epic create": the creating round can no
   longer claim success without proof the bridge watches the project.
2. **Bridge-side coverage probe on the catch-up tick (catches any drift
   source).** Each 5-minute tick also calls `ListProjects(workspace)` (the
   client already has it — main.go:366 uses it) and warn-logs every **active,
   non-test** project not in the watch set; expose the unwatched list +
   last-event timestamp in healthz. Catches manual creation, `--no-env`,
   direct-API projects, and any future drift path. Needs a test-noise filter
   (name prefixes `p3_test_`, `p4_live_`, `p6b_test_`, `probe`, or a
   `PLANE_IGNORE` env list) — 72 active junk projects would otherwise
   scream every 5 minutes.
3. **Surface it in the machine snapshot (passive, every round).**
   `jarvis-stack-status` gains one line, e.g.
   `plane-bridge: 19 watched, unwatched-active: AAB | last webhook 1.2d ago`
   (one cheap Plane API call). The snapshot is in every round prompt, so the
   brain sees drift without running anything — this is the check that runs
   "after every plane-epic create" for free, on the next round.
4. **Structural: watch everything, filter noise (deferred).** Drop the
   allow-list; watch all active projects, ignore test junk by name. Drift
   becomes impossible by construction (new projects auto-covered within one
   catch-up tick). Deferred: it would re-activate `AAB` (board standard says
   no new work goes there) and make junk-job safety depend entirely on the
   ignore filter. Revisit after the test-project cleanup below.
5. **Test-project hygiene (prerequisite for 2/3/4 noise).** The live tests
   (`internal/plane`, `internal/bridge` live tests) create 70+ active
   `p*_test_*`/`p*_live_*` projects and never archive them. Have test
   cleanup archive the project it created; one-off sweep to archive the
   existing 72. Shrinks the Plane UI and makes any unwatched-project signal
   meaningful.

## Recommendation

Do **2 + 3** (small, no behavior change: one probe per tick, one API call per
stack-status; the brain sees unwatched-active projects and webhook staleness
in every round prompt), plus **1** as the synchronous gate so `plane-epic
create` fails loudly instead of printing "restarted" on a bridge that may not
watch the project. Keep **4** parked until **5** (test-project cleanup) lands.
Expected size: bridge ~50 lines (watchlist endpoint + tick probe), plane-epic
~30, stack-status ~15, test cleanup a few lines each.
