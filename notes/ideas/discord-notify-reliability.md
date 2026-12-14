# discord-notify-reliability — delivery is fine; the gaps are sender-side (dupes, swallowed errors, ask routing)

Think job, 2026-11-26/27. Evidence: 2000-message sample of the owner DM via the
Discord API (2026-11-19 18:11 → 11-27 02:34 UTC, the API's 2000-message cap),
jarvis-chat container logs, the agent-run/agent-journal records, and the code
(`cmd/jarvis-discord`, `internal/chat/discord.go`, `scripts/agent-run`).

## What the DM sample shows

- 1946 bot messages / 54 owner messages in the window. **~1550 bot messages
  (80%) are exact duplicates** of 7 templates, concentrated in two
  re-dispatch storms: 11-19 "Full auto: running Fix steam's download issue"
  ×260 + "A game just started — I cut the running round" ×259 (a game-hold
  window; every re-dispatched round re-sent the cut notice), and 11-20
  "Full auto: running think: game-gpu-coexistence" ×990 (one think job
  re-dispatched every ~60 s for 16.5 h).
- After the NoBrakes `running`-marker work (11-24/25), the stream is clean:
  396 bot messages 11-21 → 11-27, **zero unexplained dupes**, one genuine
  double-send ("ELR-25 done" ×2, 11-26).
- Owner→bot replies: sampled four questions ("Why are you not working?",
  "Why are you not running the ELR tasks?!"), all answered by the chat daemon
  in **6–36 s**. The chat daemon exits by design every 24 h
  (`cmd/jarvis-chat/main.go:412`) and `restart: always` brings it back — a few
  seconds of chat-reply downtime daily (~04:16 UTC); notify is REST-only and
  unaffected.
- 3 asks sat in the DM with buttons still live, unanswered for hours to days
  (11-21, 11-24 ×2). The 11-21 17:25 ask was open across the owner's 11-22
  02:20 question — a 9 h window in which a typed message could be consumed by
  the stale waiter instead of answered as chat.
- Discord **rate limits are not a loss mode**: discordgo v0.29 sleeps
  `retry_after` and retries 429s (plus proactive X-RateLimit bucket throttling).
  My own audit script hit a 429 only when paginating 100-msg pages with no
  backoff. The real "429" in the notes (11-25) was **Plane**, not Discord.

## Failure modes, with the code that causes each

1. **Re-dispatch storm → dupe spam.** `scripts/agent-run:360` notifies
   "Full auto: running …" gated only by `start_fail_job`, which tracks failed
   *starts*, not rounds that complete-but-leave-the-job-ready. Fixed for the
   storm class by the NoBrakes running marker (exit 3 → idle-poll), but the
   per-dispatch notify remains.
2. **Loop swallows every send failure.** `scripts/agent-run:65`:
   `notify() { jarvis-discord notify "$1" || true; }`. The loop can never
   observe a failed notify.
3. **CLI silent on success** — no receipt line (unlike `image`, which prints
   "sent …"). Callers trust exit 0 (sound for a single chunk: REST 200 = the
   message exists), but agents then re-run "to be sure" and **double-send**
   (the 11-25 note and the standing practice of manual DM read-back + DELETE
   of own dupes are both symptoms of this).
4. **`notify --item` can silently send nothing.** It resolves the Plane link
   with a 2-minute context *before* sending (`cmd/jarvis-discord/main.go:198`);
   a Plane 429 storm burns the timeout and the message never goes out
   ("timed out again", 11-25 note).
5. **Ask hazards.** `scripts/agent-run:388` calls `jarvis-discord ask` with no
   `-timeout` → waits forever; a typed reply is delivered to the **oldest open
   waiter** (`internal/chat/discord.go` `onMessage`), so a chat question typed
   while a stale ask is open becomes its "answer". The `ask-open` marker has
   no TTL (`cmd/jarvis-chat/main.go:208` just stats the file) — a SIGKILLed ask
   child would leave the chat daemon deaf; none exists now, but nothing would
   clean a stale one.
6. **No send log anywhere.** The DM history is the only ground truth; this
   audit had to reconstruct the send side from narrative notes.

**Landed fraction (best estimate):** in the clean period, effectively all
exit-0 notifies landed (REST semantics) and every sampled ask/question
delivered. The weak links are sender-side: dupes on re-run, Plane-gated
`--item` loss, swallowed loop failures, and ask mis-routing — not Discord
itself.

## Options (cheapest first)

- **A. Success receipt** — `cmd/jarvis-discord` prints `sent (msg <id>)` after
  a successful notify. One line; every caller gets positive evidence and the
  notes can carry message IDs.
- **B. Stop swallowing** — `agent-run`'s `notify()` logs to the journal on
  failure (drop `|| true`, or `|| log "discord notify failed: …"`), optionally
  one retry. One line.
- **C. Send log** — the `notify()` wrapper appends ts + job id + exit code to
  `$CONF/discord-sent.log`. Makes the next audit a join instead of an
  archaeology dig.
- **D. Dedupe guard** — `jarvis-discord notify --dedupe`: read back the last
  ~10 bot DM messages; skip (or delete-then-send) when identical content went
  out in the last 30 min. Codifies the manual read-back ritual; one API call.
- **E. Ask hygiene** — pass `-timeout 30m` in agent-run (idle-poll on timeout
  instead of blocking forever); stamp the `ask-open` marker with an RFC3339
  time and have jarvis-chat ignore markers older than 30 min.
- **F. Gate the per-dispatch notify** on the previous iteration's job id, not
  just `start_fail_job` — belt-and-braces over the NoBrakes idle-poll.

## Recommendation

One small PR with **A + B + C**: a receipt line, no more `|| true`, and an
append-only send log. No behaviour change, ~15 lines total, and it makes both
failure and success observable — the exact gap this audit hit. Take **D** only
if double-sends keep showing up in the send log (the ELR-25 ×2 suggests
occasional, not systemic). Take **E** if ask mis-routing bites again — the
11-22 sample shows it is real but unproven as an owner-visible nuisance. Do
**not** rebuild the R1.2 outbox (nonce/retry/24 h): the data says Discord
delivers what it is told to; the money is in sender-side state and feedback.
