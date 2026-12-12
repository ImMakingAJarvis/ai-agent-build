# Qwen4-35B-A3B UD-IQ4_XS — Unsloth's old file vs the current one (BOX-15)

Date 2026-12-12. Engine: Strata 0.2.29-cuda13, 256K ctx, q4_0 KV, MTP, VISION=gpu, 4090.
Harness: `scripts/bench_brain_decode.py` (streaming `/v1/chat/completions`, temp 0,
3 runs per prompt, MTP acceptance from the `vllm:spec_decode_*` counters).

## What differs between the two files

- OLD (running since 2026-12-08): shard 1 sha256 `513d029c…`, Unsloth's Dec 4 upload.
- NEW: shard 1 sha256 `9ac1d6d2…` (Unsloth `main`, commit 3260a77d; the file changed in
  9bf17588 "Official Qwen4 MTP update", 2026-12-07). Same size. Downloaded to
  `/mnt/ssd1t/strata-brain/models-unsloth-9ac1d6d2/` (shard 2 and mmproj hard-linked).
- Strata pins `GGUF_REVISION 85a51187…` and the old sha in `qwen4_family.py`; it does
  not download newer revisions. `MODEL_PATH=/data/models-unsloth-9ac1d6d2` makes it use
  the folder (no hash check against the pin; it prepared a trunk and pack from it).
- **The prepared trunk (`trunk40-UD-IQ4_XS.gguf`) built from the new file is
  byte-identical (`cmp`) to the one built from the old file.** Unsloth's change is the
  MTP layer at the end of shard 1, which Strata drops from the trunk: it builds its own
  drafter from Qwen's BF16 (`mtp-rt`). So the engine runs the same weights and the same
  drafter either way.

## Results (mean of 3 runs)

| prompt | old decode tok/s | old accept | new decode tok/s | new accept |
|---|---|---|---|---|
| short chat (34 tok in) | 288.5 | 0.624 | 304.1 | 0.684 |
| 2k-token code answer | 351.0 | 0.867 | 355.3 | 0.875 |
| 17k-token prompt, 256 out | 286.4 | 0.808 | 282.9 | 0.797 |
| cold ttfb, 17k prompt | 2.08 s | | 1.99 s | |

A second run on the old files after rollback gave short chat 312/0.72 (110 tokens out,
like the "new" run) and code 353/0.88, 17k 293/0.84. The short-chat gap is run-to-run
variation (completion length differed: 71–82 vs 110–125 tokens), not the file.

## Decision

Not clearly better: decode within 3% on the two long prompts, identical trunk, and the
acceptance differences reproduce on the old files. **Rolled back to the old files**
(no compose / `engine_cutover` change). The new download stays in
`models-unsloth-9ac1d6d2/` (20.5 GB) for reference; delete it if disk is needed.

To try a different revision later: download shard 1 to a new folder, hard-link shard 2
and `mmproj-BF16.gguf`, start with `-e MODEL_PATH=/data/<folder>`; to roll back, restore
`/data/install` and `/data/state` from a copy and start without `MODEL_PATH` (the saved
run settings remember `own_gguf_dir`).
