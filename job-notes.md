# Job notes: dashboard spec — document /api/machines, /machines, probes and polling

**Status**: Complete

## What was done

Added comprehensive documentation to `specs/dashboard.md` for the Machines view (MVW):
- `GET /api/machines` — full JSON response schema with all fields (nodes, leases, waiting, errors)
- `GET /machines` — server-rendered HTML page, first paint from gatherMachines
- Probe failure semantics — parallel probes under 2s timeout, failure isolation, errors array
- Client polling behavior — 3s fetch-redraw pattern, keeps last content on failure
- Configuration — all env vars (RESOURCED_URL, NVIDIA_EXPORTER_URL, LOOPD_URL, JARVIS_BRAIN_URL, etc.)

## Decisions

- Inserted the new section after `/api/infra` and before `/api/board-outbox` to keep related resource/machine endpoints together
- Documented the exact wire types from `machines.go` (Node, Slot, Bar, Lease, Wait) to match the implementation
- Included probe semantics and error handling as required by the job
- Documented all config env vars discovered in `proberFromEnv()`

## Discovery notes

The implementation was already merged (commit 25014b02, 2026-12-20) with:
- `internal/dashboard/machines.go` — gatherMachines aggregator and wire types
- `internal/dashboard/pages.go` — handleMachinesPage and handleMachinesAPI handlers
- `internal/dashboard/dashboard.go` — route registration for GET /machines and GET /api/machines
- `internal/dashboard/machines_render_test.go` — test coverage

The spec now matches the implementation.

## Acceptance criteria

✅ `grep -q '/api/machines' specs/dashboard.md` — passes
✅ `grep -q '/machines' specs/dashboard.md` — passes
✅ All existing spec text intact (additive change only)
✅ Documentation matches implementation (verified against commit 25014b02)

## Left for future rounds

- The `/machines` page and `/api/machines` endpoint need to be verified live on the running dashboard (the job only asked for spec documentation)
- The MVW plan may have additional cards (mv-6 buildWaiting, etc.) that could benefit from more detailed documentation if they expand the API