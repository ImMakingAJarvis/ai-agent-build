# Casting audio to the Chromecast

**Job:** chat-1796012657-a180 — "figure out how to make music assistant a
chromecast client so I can send audio to it, basically like a chromecast
audio. Or make it a home assistant thing if it can't be built into music
assistant. However it would work."

**Short answer:** it is *already* a Home Assistant thing, and it works. The
Living Room Chromecast is a live, controllable HA `media_player`, Music
Assistant already plays to it, and any audio URL can be sent to it through
HA. This doc records the verified mechanics, the gotchas, the reusable
client (`scripts/cast_audio.py`), and the recommended next step (a voice
tool).

## 1. What is actually in the house

Verified against HA (2026-12-01) and the voice test logs:

- **Music Assistant** is a real, separate add-on in HA (not the voice
  assistant). It owns the Spotify/music queue — the log capture
  `docs/phase4-wake-test-error-light-capture.md` shows "Spotify 'Yayu' (Mage)
  via the Music Assistant queue". It plays through HA `media_player`
  entities.
- **The Living Room Chromecast is exposed by HA** as a media_player. Sending
  a play command to it works (verified: state went `off → playing`, real
  audio came out).
- **The voice assistant** (`jarvis-voice`, the thing Nathan talks to) has **no
  cast capability today** — its brain only has the `schedule_job` and
  `search_jobs` tools. The "Playing smooth jazz on the living room speaker"
  in `docs/voice-test-results.md` (fu-05) was the model *roleplaying*, not a
  real action. That is the gap this work addresses.

## 2. The working entity (and the gotcha)

HA has several `media_player.living_room_chromecast*` entities for the same
physical device. Only one is clean and fully controllable:

| entity | what it is | usable? |
|---|---|---|
| `media_player.living_room_chromecast` | **the real one** — attributes show the Chromecast's `Default Media Receiver` app, real `media_title`/`volume_level`/`media_position` | ✅ use this |
| `media_player.living_room_chromecast_3` | stale/duplicate `cast`-integration entity (`assumed_state`, `device_class: tv`) — rejects `media_content_type: music`, no `volume_set` | ❌ ignore / clean up |
| `media_player.living_room_chromecast_2`, `_4` | restored ghosts | ❌ unavailable |

**Use `media_player.living_room_chromecast`.** The `_3` duplicate is a config
cleanup opportunity (remove the redundant cast config entry) but does not
block anything.

## 3. The verified send-audio path

Through the HA REST API (base `http://111.1.2.200`, long-lived token):

```bash
# Play any audio URL on the Chromecast (this actually produced audio):
curl -s -X POST -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' \
  http://111.1.2.200/api/services/media_player/play_media \
  -d '{"entity_id":"media_player.living_room_chromecast",
       "media_content_id":"https://…/tune.mp3",
       "media_content_type":"music"}'

# Stop it:
curl -s -X POST -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' \
  http://111.1.2.200/api/services/media_player/turn_off \
  -d '{"entity_id":"media_player.living_room_chromecast"}'
```

`play_media` returns `200` and the state transitions `off → playing` within a
few seconds; `turn_off` returns `200` and state → `off`.

**HA REST proxy quirks (verified):** `play_media`, `turn_on`, `turn_off` work.
`pause`, `stop`, `media_play_url`, and `volume_set` return `400` through this
box's reverse proxy. So **stop with `turn_off`**, and confirm playback by
polling `/api/states/<entity>` for `state == "playing"`. (The HA **MCP**
endpoint does not have these restrictions — `mcp__homeassistant__media_player__play_media`
worked — but a standalone client should not depend on it.)

## 4. The reusable client: `scripts/cast_audio.py`

A stdlib-only CLI that wraps the path above. This is the concrete
"chromecast client" — the building block the voice assistant (or any script)
calls to cast on request.

```bash
scripts/cast_audio.py list                          # list cast/chromecast players
scripts/cast_audio.py status                        # current state of the target
scripts/cast_audio.py play "https://…/tune.mp3"     # play a URL, waits for 'playing'
scripts/cast_audio.py play "https://…/tune.mp3" --target media_player.living_room_chromecast
scripts/cast_audio.py stop                          # stop (turn_off)
```

- Default target `media_player.living_room_chromecast`; override with `--target`.
- Token from `$HA_TOKEN`, else a file (`$HA_TOKEN_FILE`, default
  `/home/nathan/HAtoken.txt`) tried plain then via `sudo cat` (the agent user
  has passwordless sudo; `/home/nathan` is 0700 so the plain read fails).
- `play` polls state and only reports success once it sees `playing` (a
  URL the Chromecast can't reach is caught, not silently "sent").

**Verified live:** `play` with a real MP3 URL produced audible playback
(state `playing`), `stop` returned it to `off`.

### Local files

The Chromecast fetches the URL itself, so the file must be reachable over
HTTP from the Chromecast. A file on this box can be served (e.g. from the
dashboard on `:8080`) and passed as its URL. The helper is URL-centric by
design; a `--file` that auto-serves is a small extension if needed.

## 5. How this maps to Nathan's asks

- **"make it a home assistant thing"** — done and verified. HA drives the
  Chromecast; `cast_audio.py` is the thin client on top.
- **"make music assistant a chromecast client"** — Music Assistant already
  plays to this Chromecast (it was mid-track on it when probed). To make sure
  it *reliably* targets it: in Music Assistant's config, confirm the Living
  Room Chromecast is enabled as a **player** (MA auto-discovers HA
  media_players; pick the `media_player.living_room_chromecast` one, not the
  `_3` duplicate). That is a config change in the MA add-on, not code.
- **"send audio to it"** — any audio URL → `cast_audio.py play <url>`.

## 6. Recommended next step (not done this round)

Make the **voice assistant** able to cast, so Nathan can *say* "play X on the
Chromecast" and it actually happens (instead of roleplaying). Concretely:

1. Add a `cast_audio` tool to `jarvis-voice` (`scripts/voice_service.py`,
   alongside `schedule_job`/`search_jobs`) that shells out to
   `scripts/cast_audio.py play <url>` (or calls the HA API directly).
2. Give the voice container HA access it does not have today: `HA_URL` + the
   token as an env secret (the container currently only has MQTT + engine
   URL).
3. Add the tool to the brain's system prompt and the `VOICE_TOOLS`/
   `TOOL_RUNNERS` tables.
4. Verify live by a real voice turn that casts and is audible on the speaker.

That is a medium build touching a running compose service; it is the natural
follow-up once this path is confirmed. This round delivers the confirmed
path + the client + this doc.

## 7. Failure modes

- **URL not reachable from the Chromecast:** `play` times out waiting for
  `playing` and exits non-zero (the client catches it). Use a URL the
  Chromecast's network can reach.
- **Wrong entity:** targeting `..._3` (the stale cast entity) makes
  `play_media` reject `music`. Always use `media_player.living_room_chromecast`.
- **Proxy 400s on pause/stop:** use `turn_off`, never `stop`/`pause`, from a
  REST client on this box.
- **Token missing/unreadable:** set `HA_TOKEN` or make the token file
  sudo-readable; the client exits with a clear error.
