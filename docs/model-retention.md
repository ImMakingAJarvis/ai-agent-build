# Model retention — what lives where, what may be deleted

Audit of 2026-12-22 (job improve-modelfetch-store-retention-audit), after
PR #865 put the Hugging Face downloader on `/benchmarks`: one careless
fetch is a 4–200 GB GGUF, so the store needs a written retention rule
before the first big download, not after.

## Where models live

| Path | What | Size (2026-12-22) |
|---|---|---|
| `/mnt/data2t/models/library/` | **jarvis-modelfetch store** — everything the dashboard downloads, as `<org>/<repo>/<file>.gguf` + `.source.json` sidecar (repo, revision, sha256, fetched_at) | 26 MB (1 download so far) |
| `/mnt/ssd1t/strata-brain/` | **live brain model store** — the `engine` container bind-mounts this (`Strata-data/models/…` plus the `models-unsloth-*` staging tree) | ~120 GB |
| `/opt/jarvis-engine/models/` | **rollback GGUF** `jarvis-brain.gguf` (compose `engine-voice` + the pre-cutover llama.cpp path) + `.bak.q4` / `.bak.q6` | 16 + 37 GB |
| `/opt/jarvis-igpu/models/` | helper model (`qwen3.5-4b.gguf`, live on 11435), `cascade-3`, older quants | ~25 GB |
| `/mnt/ssd1t/models/` | bench + art + voice model families (`bench-models`, `art-model(s)`, `vlm-models`, `moshi-hf`, `glm5.3-flash`, `qwen3.8-flash-next`, `ollama-models`) | ~360 GB |
| `/opt/jarvis-moshi/hf/` | voice (moshi) HF cache, compose-managed | ~15 GB |

jarvis-modelfetch also **scans** `/mnt/ssd1t`, `/opt/jarvis-engine/models`,
`/opt/jarvis-igpu/models`, `/opt/jarvis-llm-small/models` read-only
(`MODELFETCH_SCAN`) to list what is on the drives. Scanning never writes.

## What is tracked today (and what is not)

`DATA/library.json` (rewritten every 2 s) records per model: name, path,
file count, **size**, repo, **mtime**. That is all.

- **No last-use tracking.** Nothing records which model an engine,
  benchmark or job actually loaded. mtime is download time, not use time.
- **No age or retention policy in code.** The service deletes nothing but
  a cancelled partial download (`specs/jarvis-modelfetch.md`, Rules:
  "Nothing else is ever deleted").
- **One free-space gate**: a download is refused up front when it would
  leave less than 100 GB (`MODELFETCH_KEEP_FREE_GB`) free **on the store
  drive** — `/mnt/data2t` has 904 GB free, so that gate is loose today.
  It says nothing about `/` (88% used, 113 GB free) or `/mnt/ssd1t`
  (79% used, 190 GB free), where the scanned models live.

So the honest answer to "what would a retention story cost": the data for
a size/age rule already exists (library.json); a last-use rule would need
new instrumentation (engine load logs or a job→model map), which is system
work and belongs in a planned job, not here.

## Retention rule (manual, owner-gated)

1. **Never delete, ever, without a fresh owner decision:**
   - `/mnt/ssd1t/strata-brain/Strata-data/` — the live brain. Deleting it
     strands the engine (it is serving every round).
   - `/opt/jarvis-engine/models/jarvis-brain.gguf` — the documented
     rollback GGUF (CLAUDE.md machine state; `scripts/engine_cutover`).
   - `/opt/jarvis-igpu/models/qwen3.5-4b.gguf` — the live helper model.
   - `/opt/jarvis-moshi/hf/` — voice; compose re-pulls it, but a gap means
     no voice calls.
2. **Bench models stay while a recipe names them.** `jarvis-benchrun
   recipes` (cascade3, nano-compact, nano-ultra, qwen4) own
   `/opt/jarvis-igpu/models/cascade-3` and the strata-brain quants. Check
   `jarvis-benchrun recipes` and `scripts/*bench*` before deleting any
   bench-family model.
3. **A model is a deletion candidate only when all three hold:**
   it is ≥30 days past mtime, no file under `config/`, `docker-compose.yml`,
   `scripts/`, `specs/` or a bench recipe references its path, and the
   experiment that fetched it is over. Then ask Nathan on Discord with the
   path and size; delete only on his yes. **No automatic cleanup cron** —
   mtime alone cannot tell an unused quant from a load-bearing one, and a
   wrong auto-delete of a brain weight is unrecoverable without a re-fetch.
4. **Dashboard downloads are kept.** The store drive has ~900 GB free; the
   100 GB gate is the only limit. Review the library only when
   `jarvis-modelfetch list` shows the store past ~50% full.
5. **Split models are one decision.** `library.json` groups parts
   (`files: N`); delete every part or none, plus the `.source.json`.

## Known candidates (as of 2026-12-22 — ask before touching)

- `/mnt/ssd1t/models/glm5.3-flash` — 95 GB, mtime 2026-10-23, referenced
  only by the one-off `scripts/moe-128k-*.sh` bench scripts.
- `/mnt/ssd1t/models/qwen3.8-flash-next` — 93 GB, mtime Oct 23–26, same
  situation (`scripts/benchmark_qwen38_flash_next.py` concluded the model
  is cloud-only and could not load it).
- `/opt/jarvis-engine/models/jarvis-brain.gguf.bak.q4` + `.bak.q6` —
  37 GB of pre-cutover quant backups from 2026-10-23. The cutover is done
  and the live store is Strata; the *primary* rollback GGUF must stay
  (rule 1), but the two `.bak` quants are candidates.
- Duplicate strata-brain trees: `/mnt/ssd1t/strata-brain/models-unsloth-*`
  and `Strata-data/models/…` hold the same weights twice (~50 GB overlap).
  Do **not** dedupe by hand — Strata owns that directory; raise it with
  the engine docs (`docs/engine-choice.md`) first.

## What automation would cost (for a future planned job)

A `jarvis-modelfetch prune` that reports (never deletes) candidates using
rule 3 would need: a last-use signal (engine `/metrics` model name, or a
line in job specs), the reference grep above, and a `--report` mode on the
existing `list`. Everything else (the keep-list, the owner gate) is
policy, already written here.