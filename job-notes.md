# chat-catchup-missed-dms

## Decisions

- **Cursor per user, not one file.** The bot hub runs N `discordgo` clients,
  each with its own owner and DM channel; a single cursor would make one
  user's traffic advance (or block) another's. Path
  `~/.local/share/jarvis/chat-catchup-<userID>.json`, directory overridable
  with `JARVIS_CHAT_CATCHUP_DIR`.
- **Live messages advance the cursor too**, not just catch-up passes. Without
  it a bot connected for a week still points at a week-old ID, and the next
  RESUMED pages back over everything handled in between — held off only by
  the in-memory `seen` set, which is bounded (1024) and gone at restart.
- **Corrupt cursor file is an error, not "no state".** Reading it as empty
  would replay the owner's whole DM history. The pass is skipped and logged.
- **Catch-up is off unless `Config.StateFile` is set.** Five other binaries
  call `chat.NewDiscord` (review-sweep, loopd, switchboard, plugind,
  jarvis-discord) and must keep notifying only.
- **Cursor saved after each message**, not once at the end, so a crash
  mid-outage resumes from the last message handled.

## Discoveries for a future round

- Discord pages `after=<id>` by returning the messages *immediately following*
  it, newest first — so forward paging sets `after` to the **oldest** ID of
  the page, not the newest. The loop takes the min by numeric snowflake
  compare rather than by slice position, so it still moves forward if a
  response ever comes back ascending.
- `discordgo` dispatches handlers on the *second* parameter's type, so the
  READY and RESUMED hooks must be `func(*discordgo.Session, *discordgo.Ready)`
  and `...(*discordgo.Resumed)`. The first parameter type is never checked,
  but reflect would fail on a mismatch.
- `Session` has no interface in the library; the catch-up only needs one REST
  call, so `dmFetcher` (a one-method interface) covers it and `*Session`
  satisfies it. No existing test or call site changed.
- `discordgo.SnowflakeTimestamp` is the exported fallback when a message
  carries no `Timestamp`.

## Gotchas

- The bot's own DMs live in the same channel as the owner's. Without the
  author filter the catch-up replays its own confirmations as instructions.
- `docker compose config -q` fails on this box with `RABBITMQ_PASS is missing`
  — pre-existing, unrelated to chat; env_file values are not used for
  interpolation. Validate compose edits with a YAML parse instead.
- `go test ./cmd/jarvis-chat/` takes ~33s; the rest is fast.

## Left

- **NOT VERIFIED LIVE** — the acceptance path needs Nathan to DM the bot while
  `jarvis-chat` is stopped. Steps are in `specs/chat.md` → *Verify live*. The
  PR body carries the `NOT VERIFIED LIVE` line.
- The catch-up does not distinguish "bot was down" from "gateway reconnected
  after a blip" — both just page from the cursor. Fine today; a longer outage
  than 20 pages (2000 messages) reports the remainder as skipped rather than
  replaying it.