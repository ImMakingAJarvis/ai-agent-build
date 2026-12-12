# Hermes camera look / watch (HERMES-2)

The brain (Qwen4, vision on since BOX-13) reads frames from the house
cameras. Code: `internal/hermes/camera.go`, `internal/models/vision.go`,
`cmd/jarvis-chat/camera.go`.

## Commands (owner DM)

| | |
|---|---|
| `!cameras` | list HA cameras |
| `!look <camera> [question]` | one frame, one answer |
| `!watch <camera> [every 30s] <question>` | check on a timer, DM when the answer changes |
| `!watch stop` / `!watch` | stop / status |

Plain language works when a camera is named: "what do you see on camera
front door". Hermes also exposes `look_at_camera`, `watch_camera`,
`stop_camera_watch` (full access only).

## How it works

- Snapshot: HA `GET /api/camera_proxy/camera.<name>` with the `ha-token`
  secret. Cameras are matched by name words ("front door", "moms doorbell").
- Frame: downscaled to 1024 px long side, JPEG q80, sent as an OpenAI
  `image_url` data URL straight to the Strata engine (not the runtime, not
  the iGPU helper) on the chat slot.
- One image request at a time (shared gate). `!look` waits; a watch tick
  skips when busy.
- Watch: one at a time; default 30 s (`CAMERA_WATCH_INTERVAL`), floor 5 s.
  Frames nearly identical to the last asked one are skipped; the first
  answer is a baseline DM; later DMs only when the answer key changes
  (yes/no, else first sentence). 3 failures in a row notify, 20 stop it.
- `image.describe` (bulk photo captions) is unchanged.
