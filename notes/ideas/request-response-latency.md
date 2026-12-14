# request-response-latency — first replies are fast (p50 3s); the tail is outages, not queueing

**Question.** From a Discord message from Nathan to the agent's first reply — how long does it
really take, and where does the time go?

**How it was measured.** The conversation log alone cannot answer this: `logConversation`
(cmd/jarvis-chat/main.go:630) stamps *both* the Nathan line and the Jarvis reply with the same
`time.Now()` — the reply-completion time — so the log has zero latency in it. True arrival =
the Discord snowflake (`id>>22` ms since 2015-01-01); true reply = the log stamp on the LLM path
(the line is written when the reply is complete) or the bot message's snowflake on the command
path. Joined: 5,372 DMs from 2026-10-25 → 12-06 (537 from Nathan), 529 logged Nathan lines, the
job store (`~/.local/share/jarvis/jobs/`, jobs.jsonl lifecycle) for round boundaries, and the
`jarvis-chat` source for the timeout contract.

**Reply path** (cmd/jarvis-chat/main.go:453-635): daemon commands (!fix/!build/!fixnow/!photo/
!photonow/!igpu/!pause/!restart/mode) are handled in the OnMessage hook before the LLM — instant,
never logged. Everything else → hermes Classify (keyword fast-classify, ~80% with no LLM call) →
TypeAction enqueues a job (reply = "Queued agent job …"), TypeChat → RAG+Chat → logged.
`busyTimeout` = 20s → "Busy on <job>, my answer is coming"; `maxTimeout` = 4min → "Sorry, the
brain is tied up". Error paths ("Sorry, …") return early and are never logged.

**Findings** (n=537 Nathan messages, time to first visible bot reply):

1. **First visible reply is fast.** p50=3s, p90=20s, p95=21s. The p90/p95 sit exactly on the
   busyTimeout boundary: 47 messages (9%) got a "Busy on" ack at 20-21s, and the real reply
   followed shortly after.
2. **The 27B is busy 76% of the time** (408/537 messages arrive mid-round) — yet the ack p50 is
   3s because ~91% of messages are answered without waiting for the brain at all: keyword
   classify, daemon commands, or the iGPU fallback.
3. **Chat replies (n=145, log-verified):** p50=12s, p90=35s, p95=46s. Idle brain: p50=4s. Busy
   brain (routed to the iGPU Qwen2.5-3B fallback, deployed 11-03): p50=13s, p90=36s. **The
   fallback works** — while the 27B is in a round, a reply takes ~3× longer, not 100×.
4. **The tail is failures, not slow models.** Under maxTimeout no reply can arrive more than
   ~4min after arrival, so everything beyond that in the data is an outage:
   - 11-08 10:44: `!full_auto on` → busy at 20s, "Sorry, the brain is tied up" at 121s — the
     photo swap window was open (brain stopped) and the iGPU fallback was sick (iGPU rounds
     failing 10:23→10:53). The 11:08 retry succeeded in 49s.
   - 11-30 03:36/03:37: replies at 659s/591s — the chat daemon itself was down ~10min and
     processed queued messages on recovery.
   - 11-04 23:03-23:58: the brain engine was crash-looping (rounds running→failed in the same
     second); every request during that hour failed or stalled.
   - 10-26 23:44: a chat reply logged ~20min after its message — queued behind a 94-minute round
     on the 27B, and no "Sorry" ever appeared, so that era's deployed build was not visibly
     enforcing the 4-min give-up. Era artifact; the current code hits the `ctx.Done()` case in
     the select regardless of the client.
   - 11-10 22:05: no reply at all — a job-done notification was misread as the ack.
   - The 20-26-min "worst cases" that a naive log join produces are artifacts (repeated short
     contents like 'Yes' colliding across minutes) — impossible under the 4-min cap.
5. **Errors and silence:** 27 "Sorry, …" replies (5.0%), concentrated in the flaky late-October
   era; 23 messages (4.3%) got no substantive reply within 30min — daemon-down windows.
6. **`!photo` while a round runs** waits ~100-120s for the brain's prompt expansion — the one
   command that cannot be answered without the busy 27B.
7. **The work axis is separate.** Work a chat request *triggers*: enqueue ~12s, first queue wait
   p50≈2.7h (serial agent-run loop — loop-reliability territory), final round duration
   p50≈8min. Different metric; keep it out of this distribution.

**Options to cut the tail:**

1. **Fallback-failure visibility (highest leverage).** "Sorry, the brain is tied up" is the
   same message for "swap window open + iGPU sick", "27B crash-loop", and "iGPU /health says up
   but the engine is in its own round". Probe the iGPU harder while rounds run (a real 1-token
   generate, not just /health), and name the cause in the reply: "the brain is in a photo swap
   window, I'll answer when it's back" vs "the helper engine is down — check the logs".
2. **Answer `!photo` prompt expansion on the fallback** while a round runs — removes the only
   100-120s command wait.
3. **No-reply detector.** A watchdog that compares Nathan's latest DM against the latest bot
   reply; if 5min pass with no bot message, re-notify "your last message didn't get an answer"
   and dump the daemon's state. Covers the 4.3% silent tail (daemon down, messages eaten).
4. **Per-request latency metrics.** Emit classify_ms, chat_ms, route (primary/fallback), busy,
   and outcome per handleMessage to Prometheus → Grafana p50/p95 by route. "Is the fallback
   still working?" becomes a dashboard, not a think job.
5. **Leave the 2.7h work-queue wait to loop-reliability** (parallelize the serial loop, or run
   chat-triggered jobs on the iGPU driver). Different owner, different fix.

**Recommendation.** The request path is healthy: p50 first reply 3s, p50 chat reply 12s, and
the iGPU fallback keeps chat usable during rounds (76% of the time) at ~3× the cost. Don't
optimize the median; spend the effort on the failure tail — options 1 and 3 (make outages name
themselves, detect silence) — plus option 4 so regressions show up as a metric instead of a
six-week think job. Option 2 is a cheap win; option 5 belongs in loop-reliability.
