# mailbox-staleness-audit — no mail is stuck, but nothing cleans an inbox — and two parked jobs can't wake

Audited 2026-12-05 (live broker + job store + notes; no code changed).

## What I found

**Two different "inboxes" — the task text conflates them.**

- Per-identity mailboxes (ask/tell/answer, EVB-36 review requests and wakes) are
  **RabbitMQ queues** `agent.<identity>.inbox` (`internal/queue/mailbox.go`), not
  files. Identities: `brain`, `igpu-helper`, `sonnet`, `planner`.
- `~/.local/share/jarvis/inbox/` is the **owner→agent message inbox**
  (`jarvis-jobs message`, queue site, Discord replies; `internal/inbox`): a flat
  pending dir plus `delivered/`. Different system, different owner — it is
  healthy (below).

**Per-identity mailbox state:**

| identity   | unread | delivered (recorded) | oldest unread |
|------------|--------|----------------------|---------------|
| brain      | 0 — queue does not exist | 0 | — |
| igpu-helper| 0 — queue does not exist | 0 | — |
| sonnet     | 0 — queue does not exist | 0 | — |
| planner    | 0 — queue does not exist | 0 | — |

No `agent.*` queue exists on the broker (172 queues listed; zero match; the
Kafka mirror has no `agent.*` topics either). **Delivered counts are not
recorded anywhere**: `take` acks to the broker and leaves no history, so the
only record of mailbox traffic is notes/transcripts.

**Why the queues don't exist — the broker epoch.** The current mnesia node
(`rabbit@302243ad6a22`) holds data only from ~Nov 22 23:00 UTC (oldest
dead-letter message Nov 23 00:58; node dir mtime Nov 22 23:37). The broker was
recreated with a fresh nodename then; the old node's durable queues —
mailboxes included — were not loaded (old node dirs still sit in the volume).
All mailbox history predates the reset, per the records:

- **Nov 14** — review_request `rev-253-456168` → `agent.sonnet.inbox` (EVB-36
  demo). **The only never-answered ask in system history**: the sonnet
  reviewer job failed on the invalid ANTHROPIC_API_KEY (Nov 15 key incident).
  The sender's round cleaned it up manually Nov 16 ("cleaned the stale sonnet
  request + expired listener").
- **Nov 16** — review_request `rev-254-771620` → `agent.brain.inbox`
  (local-reviewer fallback). Answered, woke, sender finished — the flow's
  only full successful cycle.
- **Nov 18** — `tell` → `agent.igpu-helper.inbox` (GPU-ladder handoff, CTX-1).
  Consumed by the igpu driver.
- **Since the reset: zero mailbox traffic for 13 days** — despite system.md
  (Nov 18) documenting "round-to-round handoffs go via the mailbox" as the
  convention. The convention is not practiced.

**Owner file inbox (the dir the task named):** healthy. 0 pending; 6 delivered
(Nov 6 → Nov 30; oldest 29 days); `keepDelivered = 200` cap
(`internal/inbox/inbox.go:31`); pending drained by the owner-message hook.
At ~1 message/month the cap is ~16 years out. No action.

**Cleanup rule that keeps an identity's inbox small — the current state is
"there is none":**

1. File inbox: 200-delivered cap + hook drain. Bounded. ✓
2. Broker mailbox: the **only** removal path is manual `jarvis-mq take`; the
   round-prompt drain is peek-only (`internal/agentjob/run.go:388`,
   `jarvis-mq inbox <id> -n 10`, non-destructive). Durable queue ⇒ unbounded
   accumulation. Message #11+ in an inbox is never shown in any round prompt
   (`-n 10`) yet still occupies the queue. No TTL, no max depth, no reaper.
3. Empty mailbox queues: removed only by manual `jarvis-mq delete` — which
   doesn't even refuse mailbox names (`runDelete`'s refusal list covers
   worker-owned and cap queues; `agent.*.inbox` is unprotected both ways:
   deletable by accident, never cleaned on its own).
4. Wake listener files: no auto-reaper (listener-cleanup-audit, Dec 2 — three
   stale ones removed by hand; that audit covers listener files, not
   mailbox messages).

**Related live finding (same "never consumed" family):** two of the three
waiting jobs are **past deadline with no wake listener** — `kafka-cutover`
(wait_until Nov 29, 6 days over; wait_on `gate-phase2`; its transcript never
calls `jarvis-mq listen`) and `elr-bm-2-baseline` (wait_until Dec 5 03:59,
~18 h over; wait_on `bench-S2-2`). `checkTimeouts`
(`internal/switchboard/switchboard.go:438`) iterates **listeners**, not
waiting jobs, so a parked job without a listener has neither a wake path nor a
timeout path — it waits forever. `voice-tts-verify` is also listener-less but
its deadline (Dec 9 18:00) is still ahead; same latent problem.

## Options / next steps

1. **Make the deadline sweeper store-driven** (correctness, small):
   `checkTimeouts` iterates the agentjob store's waiting jobs, not just
   listeners — a listener-less parked job still times out. Unblocks
   `kafka-cutover` + `elr-bm-2-baseline` (manual timeout-wake now, fix after).
2. **A mailbox reaper in the switchboard** (the real cleanup rule): age-based
   expiry — question/review_request unanswered >7 d → dead queue with reason
   (auditable) + one Discord notify; fyi/handoff >30 d → drop; empty mailbox
   queues >30 d → delete. Lands beside the listener reaper that
   listener-cleanup-audit already recommends — one reaper, both sides.
3. **Decide peek vs take for the drain step.** Take-on-drain keeps inboxes at
   ~0 (mail is in the model's context once shown; the transcript keeps it) but
   breaks "mail is durable, nothing is lost" for a yielding round. Keep peek
   and let the reaper expire only mail that was shown in ≥1 round prompt
   (sidecar of shown ids). I'd pick keep-peek + reaper — durability is the
   documented invariant.
4. **Add `agent.*.inbox` to `runDelete`'s refusal list** (one-liner) —
   symmetric protection with cap/worker queues.
5. **Make staleness visible**: a `jarvis-stack-status` line or
   `jarvis-mq inbox --stats` — per identity: depth, oldest age, unanswered
   question count. This audit had to hand-derive all of it; the 08:00 digest
   shouldn't need a think job to find out.

## Recommendation

Do **1** first — two jobs are stuck live, and it is a correctness bug, not
hygiene. Then **2** with **3** resolved as keep-peek + shown-sidecar, plus the
**4** one-liner in the same PR. **5** is a cheap follow-up. No mailbox message
is stuck today (there are none), so this is pre-emptive — but the flow's only
real cycle was the Nov 16 local demo, and with the API key re-wired (Nov 30)
the reviewer flow will put real mail on these queues. The reaper should land
before the first real sonnet review.

Doc line owed: `docs/event-driven.md` should state whatever cleanup rule ships
plus that the round-prompt drain is peek-only.
