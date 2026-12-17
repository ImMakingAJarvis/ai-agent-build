# Memory origin tags: cloud workers cannot see local runs

Nathan (2026-12-16, voice): a cloud worker must not reach anything a
non-cloud (local) run produced, via the memory service / vector graph.
Local workers keep full access to everything, including what cloud did.
"Tags are fine"; a smart broker only if tags are not enough.
Motivation: the PCB benchmark (`pcb-design-benchmark-plan.md`) needs cold,
leak-free runs, and cloud agents should not see all notes/transcripts.

## Rule

Every doc gets `origin`: `cloud` or `local`. (`shared` may be written as a
label, e.g. for repo docs, but it is treated exactly as `local`: Nathan,
2026-12-16, "cloud only gets cloud".)
Caller class `cloud` sees only `cloud` docs. Caller class `local` sees all.
Unknown/missing origin = `local` (fail closed). Unknown caller = `cloud`
(fail closed).

## Where (scripts/memory_service.py, specs/memory.md)

1. Schema: `docs.origin TEXT NOT NULL DEFAULT 'local'`; add with
   `ALTER TABLE` at startup when the column is missing (existing DBs).
2. `upsert_doc(..., origin)` stores it; part of the doc hash is NOT needed
   but a changed origin must update the row.
3. Tagging per indexer:
   - `jobs` / `job`: from the job's driver/model fields in `job.json`
     (find the real field first; `agent-run` writes it). Cloud driver =
     `cloud`, anything else = `local`.
   - `repo-doc`: `local` (a cloud worker reads the repo from its own
     checkout, not through memory; only docs a cloud run itself wrote
     and indexed are `cloud`).
   - `kanban`: `local`. `queue`: `local`.
   - `POST /index` takes optional `origin` (default `local`);
     `jarvis-notes add` passes the writer's class.
4. Caller class: new request field `caller` (`local`|`cloud`) on `/search`.
   Search filters by origin at query time. While there: the vector cache
   is built once under the first call's `source` filter and reused — keep
   one cache of all chunks plus an origin/source array and mask per query
   (fixes that existing bug).
5. Who sets `caller`: `agent-run` exports `MEMORY_CALLER=cloud|local` by
   driver; the `jarvis-notes` / search CLI send it. A caller that sends
   nothing is treated as cloud.
6. Enforcement: the dashboard/compose network only lets cloud-driver
   containers reach memory through a thin proxy that forces
   `caller=cloud` (so a cloud job cannot just claim `local`). Do this
   after steps 1–5 work; it is the "broker", and it needs no model.

## Tests (go test ./specs/ must still pass; update specs/memory.md)

- a doc labelled `shared` is hidden from cloud like `local`;
- a cloud search never returns a `local` doc, for any query/source;
- a local search returns cloud, shared and local docs (everything);
- migration: old DB without `origin` opens, all rows become `local`;
- missing `caller` behaves as cloud.

## Out of scope

Smart classification of mixed docs (later, only if tagging leaks);
per-job allowlists.
