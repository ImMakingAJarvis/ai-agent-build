# chat-ttfb-budget — the 0.3–0.5 s is prefix invalidation, not the engine

Measured live 2026-12-12 against the running Strata brain (port 11434) and
read out of `cmd/jarvis-chat` + `runtime/loop`. No code changed; this is a
budget note for the 08:00 digest.

## Where the time actually goes

Strata already reports per-request TTFB — `GET /metrics` on 11434 returns a
JSON blob whose `requests[]` carries `first_engine_token_s`, `prompt_ms`,
`prompt_read` and `reused` for the last 500 requests. That is ground truth;
no new instrumentation is needed to answer this question.

Over the 500 requests currently kept:

| quantity | p10 | p50 | p90 |
|---|---|---|---|
| `first_engine_token_s` | 0.228 | 0.453 | 0.733 |
| `prompt_ms` (prefill) | 0.211 | 0.410 | 0.472 |
| **gap** (TTFB − prefill) | 0.013 | **0.016** | 0.281 |

The gap is the part that is *not* prefill — slot wait, HTTP, SSE framing,
flush. At p50 it is **16 ms**. Stream flush is not the problem and never
was. Essentially all of engine TTFB is prefill.

Cold-prefill curve I measured with unique filler (so the conversation cache
cannot hit), one token of output each:

| prompt | TTFB |
|---|---|
| ~195 tok | 0.213 s |
| ~780 tok | 0.327 s |
| ~2 600 tok | 0.874 s |

That is a **fixed floor of ≈0.18 s** plus **≈0.2–0.3 ms per non-cached
token**. The engine's own regression over the requests it keeps agrees on
the floor (≈216 ms intercept), though that fit is over only 12 requests and
its per-token slope is confounded, so I trust my curve for the slope.

And the warm case, which is the one that matters:

| Discord-shaped prompt (~860 tok: 2.6 KB system prompt + status line + 6 history turns + a 1.2 KB RAG block) | TTFB |
|---|---|
| cold | 0.209 s |
| **warm (prefix unchanged)** | **0.019 s** |
| warm, but the system message altered | 0.179 s |

A cache hit is **9–10× faster** than a miss. The conversation cache is
already working hard — 495 of 500 requests reused, 44.9 M of 46.0 M prompt
tokens reused (97.6 %). So the engine is not the bottleneck. **The prefix is.**

## The cut: the chat rebuilds the front of its own prompt every turn

`cmd/jarvis-chat/main.go:558-570` assembles the system prompt fresh on every
turn:

- `getStatusLine()` (`main.go:1063-1088`) appends the current job name and
  the **last 3 lines of `agent.log`** — which change constantly, and change
  differently on every turn.
- `mem.Search(ctx, content, 4)` appends a RAG block. I measured that call at
  **70–101 ms**, serial, before the engine request is even built.

`buildMessagesWithVoice` (`main.go:1027-1058`) then puts that system message
**first**, followed by history, then the user turn. A byte change in message
[0] invalidates the whole prefix, so every Discord turn re-prefills the
entire conversation from scratch. The 0.3–0.5 s in
`docs/work-board/chat-first-plan.md:52` is that miss, plus queueing behind a
build request.

This is the biggest cut available and it is a reordering, not new machinery:
keep the system message **byte-stable** and move the volatile parts (status
line, RAG block) to the *end* of the message list, just before the user
turn. Expected: 0.18–0.21 s → ~0.02 s on every turn after the first.

## Second-order items, in the order I'd take them

1. **The RAG search (70–101 ms) is serial and on the critical path.** Once
   the volatile context moves to the tail it can be issued concurrently with
   the rest of the assembly, or skipped for short command-shaped messages.
   Worth ~0.1 s on its own.
2. **loopd is down.** `docker ps` shows no `jarvis-loopd` — card A1 in
   `docs/work-board/chat-first-plan.md` already says why (its compose project
   dir is a released job worktree). Until it is back there is **no chat
   priority at all**: chat falls back to the engine directly and a build tick
   can starve it. That is a bigger latency risk than anything in this budget.
3. **`evictSlot` holds the slot mutex across synchronous engine HTTP**
   (`runtime/slot/slot.go:341-345`, `371-391` — `Info`, `SaveSlot`, job-store
   writes). Any chat that needs an eviction blocks every other tick for the
   duration. Matters only once loopd is running.
4. **The 50 ms slot poll** (`runtime/loop/loop.go:297`) adds up to 50 ms of
   pure waiting before the first `AcquireChat` retry. Trivial to fix, trivial
   to ignore.
5. **loopd has no TTFB metric.** `runtime/loop/metrics.go:144-156` records
   `chat_total`, `chat_wait_seconds` and `chat_preempt_total` — nothing that
   says when the first byte left. The engine reports it; loopd should record a
   `chat_ttfb_seconds` histogram so "0.3–0.5 s" becomes a p50/p95 instead of
   six anecdotes.

## One caveat worth stating plainly

The number being budgeted is not the number the owner feels. The Discord path
does not stream: `main.go:583` → `hermes.go:232` (`Agent.Chat`) →
`hermes/slot.go:19` (`chatModel`) → `oc.Chat`, and every request builder in
`internal/models` sets `Stream: false` (`ollama_client.go:139`, `:266`,
`:459`; `slot.go:77`, `120`). For a Discord turn, "first token" is the
*whole reply* — at the
measured ~110 tok/s a 300-token answer is ~2.7 s of staring at nothing, and
the 0.3–0.5 s TTFB figure describes none of that. The 0.3–0.5 s number comes
from `scripts/gate-chat-check.sh` against loopd's streaming `/v1/chat`. If
the goal is perceived latency, streaming the Discord reply is a larger win
than any of the five items above — but it is a product change, so I'm listing
it rather than recommending it.

## Recommendation

Do the prefix-stability fix (item 0) first: it is the single biggest cut
(~0.19 s → ~0.02 s per turn), it touches only `cmd/jarvis-chat/main.go`, and
it needs no engine change and no swap window. Then bring loopd back (A1),
because without it there is no chat priority to budget against. Add the
`chat_ttfb_seconds` histogram in the same pass so the next round of this
conversation measures instead of estimating.