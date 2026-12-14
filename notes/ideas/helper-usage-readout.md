# helper-usage-readout — the helper is a fine fast LLM, but a bad oracle: ~1/3 of its answers are right and the misses often invent

**Checked (2026-11-27 local):** engine `/metrics` at 127.0.0.1:11435, token-ledger
(`~/.local/share/jarvis/token-ledger/state.json`), all round transcripts
(`~/.local/share/jarvis/jobs/*/transcript.txt`, tool-use parsed), voice/chat
container logs (14 d), job store (driver counts), one live timed question.
Sister note: `helper-context-drift.md` (same day — the brief is stale).

## Who calls it, and for what

| caller | what | volume |
|---|---|---|
| `jarvis-helper` CLI (the agent) | setup Q&A ("how do I restart X") | **5 real questions in ~3 weeks** (10-28→11-26), + ~10 probe/benchmark calls from two think jobs |
| voice service (fallback LLM while the brain is mid-round) | conversation replies | 33 completions in 14 d — 2 on 11-18, **31 in a ~2-min burst 11-26 12:00–12:02 PST**, all returning the *identical* answer ("Today, we have a few tasks queued…") → looks like a retry/E2E loop, not organic talk |
| chat daemon (fallback while brain busy) | Discord replies | 4 fallback routes in 14 d (`LLM route -> fallback` in jarvis-chat logs) |
| health probes (`jarvis-stack-status`, e2e) | `/health`, `/v1/models` | every round; ~zero tokens |
| `!igpu` recovery jobs / igpu-driver jobs | full agent rounds | 47 igpu-driver jobs exist, but **none consumed engine tokens**: photos run as code (no model round), moe128k jobs run on the 4090 (the script "never touches :11435") |

Token ledger, whole life (since 10-28, PR #103): **1.15 M prompt / 55 K
generated** on the iGPU engine. First 11 d (10-28→11-08, systemd era): 388 K
prompt / 12.7 K generated — that era has no logs (e2e tests, early voice dev,
the Dory experiment swapped the model). Current container (since 11-08):
764 K prompt / 42.4 K generated. Prompt-cache is doing real work:
**1.12 M cached vs 0.76 M uncached** prompt tokens.

## Hit rate (the uncomfortable part)

Real Q&A across transcripts + the 11-26 drift probe — 9 questions, **3 right**:

- right: "what container/port serves the iGPU engine" (from brief); "restart
  voice" (drift probe control); "jellyfin restart" (derived from live
  snapshot, not the brief).
- honest miss (said "not in my context" + pointer): plane-bridge deploy — 1/9.
- vague/hedged: boot kill switch (generic "docker compose up -d" answer);
  photo-gallery port.
- **confident inventions: 3** — kafka port 9092 → "rabbitmq" (wrong); kshadow
  → invented purpose; Ring-camera capture → fake HA endpoint
  (`/api/states/<cam>/snapshot` doesn't exist) with a placeholder password.

So the failure mode is NOT the documented one. The brief says "say 'not in my
context'" and the model does so only 1/6 of the time it should; the other
misses are confident-wrong. A 3B model asked a 27B model's questions at
20–40 s latency, right 1/3 of the time.

## Latency vs the claimed ~13 s

- Claim (CLAUDE.md): "~13 s prompt processing + ~13 tok/s decode."
- Measured decode: 13.1 tok/s once (11-07, tiny prompt, warm); **1.3–4 tok/s on
  real Q&A calls** (CLI's own "took … tok/s" line); lifetime aggregate
  42.4 K gen tok / 6199 s = **6.8 tok/s**.
- End-to-end per question: **29–41 s cold** (first call of a session,
  11-07/11-26), **19 s for a fresh CLI call today** (brief answer, 1.3 tok/s),
  **2–4 s only when the same session stayed warm** (drift probe), 3–5 s in the
  voice burst (short prompts, streaming).
- Verdict: "~13 s" is a warm-cache median for prompt eval; the experience the
  agent actually gets is 19–40 s per question. The claim understates it.

## Does it earn its keep?

Cost is ~zero to run: 2 GiB on the iGPU (idle otherwise), no CPU cores. The
real costs are (a) brief upkeep/drift, (b) model-swap friction (Dory incident),
(c) the trust tax — the agent burns a third of a round on an oracle that is
usually wrong, then re-derives the answer by reading the same files anyway.

The split by caller is clear: for **voice and the chat daemon the helper is
irreplaceable** — when the 27B is 20 min into a round, a 3B that answers in
3–5 s is the only option, and that use is real (33+4 calls in 14 d). For
**agent setup questions it is the wrong tool**: the "knowledge base" is a
112-line file (`scripts/jarvis-helper-context.md`) the agent can read in ~2 s,
plus the specs and the vector graph — no paraphrase, no drift, no 20 s wait.

## Options

1. **Retarget the role (recommended).** Keep the engine for voice/chat
   fallback + probes; stop the agent from using it as an oracle. Rewrite the
   CLAUDE.md "Helper model" section: questions → read
   `scripts/jarvis-helper-context.md` / `specs/<id>.md` / the vector graph;
   the helper is "the fast LLM for interactive paths". Zero code, kills the
   trust tax.
2. **Log every call (2 lines).** `jarvis-helper` appends
   `{ts, session, q, a, ms, tok}` to
   `~/.local/share/jarvis/helper-calls.jsonl`. Today's readout needed
   transcript archaeology because there is no call log (drift note §6).
3. **Scrape the engine into Prometheus.** llama.cpp already serves `/metrics`;
   one target line in `docker/monitoring/prometheus/prometheus.yml` (not there
   today) gives call volume, prompt/decode tok/s and cache hit rate over time.
4. **Index the brief in the vector graph** (`repo-doc` source already exists)
   so "what does X service do" is a search, not a read — then the brief file's
   only job is the 3B's own prompt.
5. **Fold it in** (drop the helper role, keep nothing): not viable — voice
   needs a model that answers while the brain is busy; there is no fallback.
   Dropping the *engine* is off the table for as long as voice exists.

## Recommendation

Do **1 + 2 + 3** in one small PR: retarget the role in the docs, add the
call log to `scripts/jarvis-helper` (installed by `scripts/install_helper.sh`),
add the Prometheus target. Keep the engine, keep the brief (refresh it per the
drift note), and stop paying 20–40 s + a 2/3 error rate for an answer the
agent could have read out of a 112-line file. Re-run this readout after a
month: with the call log in place it takes five minutes instead of a round.
