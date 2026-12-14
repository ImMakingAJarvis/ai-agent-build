# discord-live-readout — 63% of all owner traffic is one resubmitted message; the bot's real interface is plain chat, not its commands

Measured from `notes/conversations/discord-*.md` (27 files, 2026-10-26 launch → 11-25, 31 days) plus `cmd/jarvis-chat` source and the live container log. Companion to `discord-bot-minimum.md` (which scoped the v1 work) — this is the live readout of what that surface actually handles.

## What the Discord path has actually handled

- **495 owner DMs**, all answered 1:1 by the chat path (~16/day). The log records only the chat path; agent notifies are not in it.
- **~366 agent→owner notifies** — one per shipped job (`notes/agent/done.md` has 366 lines; no exact counter exists in `jarvis-discord`). This passive channel is the one Nathan reliably reads.
- **Typed commands: 19 of 495 messages (3.8%)** — !fullauto ×8, !automode ×6, !keepgoing ×1, !photo ×2, !photonow ×1, !fix ×1, plus two attempts at commands that don't exist (!reset, !reschedule). The NoBrakes mode toggles are the only command family he genuinely uses.
- **~470 plain-language messages (95%)** are the real interface: status questions ("What are you working on now?", "What is the waiting task?", "What's holding that up?") and requests ("add a health endpoint", "Can i message the igpu directly now?").
- **~53 short replies** = answers to checkpoint/ask questions — that path works.
- Insurance commands — !restart, !pause, !igpu, !review, !fixnow, !restart-service — **zero uses in 31 days** (untested in anger, still fine as insurance).
- There are no Discord "calls": voice is the separate `jarvis-voice` web app (:8100); the Discord path is DMs + `jarvis-discord notify/ask`.

## The one number that matters

**"add a health endpoint" appears 310 times** — 62.6% of all owner traffic, peak 44 in one day (11-08). The request was received (it became Plane task TST-3, then failed on an infra bug), but he never got a receipt, a dedupe, or a failure notice, so he resubmitted for over a month. Stripping that loop, unique meaningful messages are ~185 (~6/day) — a normal chat load.

## Failure modes (logs + record)

1. **No receipt on accept** → the 310× resubmission loop. The single dominant failure.
2. **Silent death** → "Are you alive?" / "You alive now?" (11-18), "Why are you not working?" (11-25), "?" pings (11-20). Three incidents, zero proactive down-alerts.
3. **Results/failures never come back** → TST-3's failure DM'd no one; "All the work on plane is done?" has to be asked.
4. **Log loss** → the whole 31-day container log is 30 lines (a restart ~4 days ago wiped it; nothing persisted). Only error captured: one AMQP dial-refused (11-22, self-recovered in 30 s). Post-incident audit of the daemon is currently impossible.
5. **Stale-capability chat** → 10 replies (2%) where the front-desk LLM says "no shell, no service access" — it doesn't know the setup (contrast the iGPU helper, which gets a curated brief).
6. **No !help** → "what are the commands I can do to trigger it?" (11-20); parser already tolerates real-world typos ("schedu;e"), keep that.
7. Latent (unobserved): dual-daemon token hazard — host `jarvis-chat.service` fallback + container doubles every DM (system.md 10-29).

## Relied on vs dead weight

- **Relied on:** plain-language chat (status + requests), mode toggles, ask/checkpoint replies, job-done notifies.
- **Dead weight:** (a) the bot's replies still recommend `!build`/`!fix` in 40+ messages though he typed them ~once; (b) 37 stale D/R-series job files still sit in the job store — `r1-1` (gap recovery, the "never lose a message" spec) is missing entirely; (c) the D3 *planned* command set (help/status/queue/jobs/failures/prs/cancel/move/reset/forget/context) is 0% implemented — the built surface (photo suite, build/fix, igpu, review, modes) is a different set, and `docs/jobs/d-discord.md` still describes the plan, not the daemon; (d) the photo suite: 3 uses in 31 days.

## Options / next steps

- **A. Receipts + dedupe (the 310× fix).** Every accepted owner message gets "queued as \<id\>" / "failed: \<why\>" within ~5 s; identical messages inside a short window dedupe to the original job. This is R1.2; it alone removes 63% of the traffic noise.
- **B. Down-alert + log persistence.** Watchdog REST probe → "bot down" / "bot recovered" DM (R1.3, no gateway needed), and persist chat logs to a file so a restart can't wipe the incident record.
- **C. `!help` + `!status`.** `!help` falls out of the existing parser; `!status` reuses the in-container status path PR #256 built (truthful, ~2 s, no brain). Directly answers the 11-20 exchange.
- **D. Front-desk brief.** Give the chat LLM a short setup brief (same trick as `scripts/jarvis-helper-context.md`) to kill the "no shell" denials.
- **E. Queue hygiene.** Mark the 37 stale D/R jobs superseded (one-line note in `docs/jobs/d-discord.md`) and re-queue the missing `r1-1`.

## Recommendation

Ship **A** first — it is the 310× fix and the only item that changes the shape of the traffic. Bundle **C-!help** into it (cheap, same parser). Then **B** (down-alert is the second real incident class; log persistence is a few lines). D and E are housekeeping, fold into whichever PR touches those files. Skip the rest of the D3 planned set until the 7-day bar from `discord-bot-minimum.md` holds: zero "are you alive?", zero repeated requests, status answered in <2 s.
