---
id: elements
name: Elements episode service
summary: Runs and inspects element-video episodes through an internal HTTP API.
group: media
kind: cli
status: active
compose: []
units: []
binaries: [cmd/elements]
ports: ["8091 (compose network only; not published)"]
docs: []
depends_on: []
---

## Purpose

The elements service is code, not an agent round. It stores episode state,
runs the ordered stage pipeline, and exposes run, redo, list, and health
operations over HTTP. The container image includes `ffmpeg` for episode
assembly and is intended to be attached to the compose network without a
published host port.

## Interfaces

- `GET /healthz` returns 200 with `{"ok":true}`.
- `GET /episodes` returns 200 with a JSON array sorted by episode slug. An
  empty elements directory returns `[]`, never `null`. Each entry contains
  `slug`, `title`, `duration_s`, `published`, and `stages`.
- `POST /episodes/{slug}/run` starts the episode with `RunAsync` and returns
  202 immediately with a body naming the episode. An invalid slug returns
  400; a concurrent run returns 409 with a JSON `error`; other failures use
  500 and a JSON `error`.
- `POST /episodes/{slug}/stages/{stage}/redo` resets the selected stage and
  all later stages, returns 200 with the episode representation, and returns
  400 for an invalid slug or unknown stage. Other failures use 500 and a
  JSON `error`.
- Every JSON error response has the shape `{"error":"..."}`. The API listens
  on the compose network only; port 8091 is not published to the host.
- The store and runner interfaces are `OpenEpisode`, `Episode.Run`,
  `Episode.RunAsync`, and `Episode.Redo`; stages register through
  `registerStage`, and `notifyFailure` receives failures.

The stage order is `research`, `script`, `storyboard`, `references`, `voice`,
`images`, `animate`, `assemble`, `publish`.

## Configuration

- `ELEMENTS_DIR` selects the episode root; the container sets it to
  `/data/elements`. Without it, `$HOME/.local/share/jarvis/elements` is used.
- `ELEMENTS_ADDR` selects the HTTP listen address and defaults to `:8091`.
- `ELEMENTS_PUBLIC_URL` is the public base URL used by the publish stage.
- `ELEMENTS_DISCORD_BIN` overrides the Discord CLI used for notifications.

## Data

Each episode folder contains `state.json`, `facts.json`, `script.json`,
`storyboard.json`, `credits.json`, `refs/`, `audio/`, `images/`, `clips/`,
`<slug>.mp4`, `captions.srt`, `poster.jpg`, and, after publication,
`published.json` as applicable. `state.json` is saved atomically through
`state.json.tmp` and a rename. `duration_s` is read from the assembled
episode's `published.json` (with compatible state metadata as a fallback), or
is `0` when unknown; `published` reflects the publish record's `ready` value.
Listing ignores files and directories without a `state.json`.

A stage whose state is `done` and whose output exists is not run again. Redo
cleans the selected stage's output and the outputs of all later stages and
marks them `pending`. Only one episode run is allowed in a service process.

## Deploy

Build the binary with `go build ./cmd/elements/`. Build the image with
`docker build -f docker/Dockerfile.elements -t jarvis/elements:local .`.
Run that image on the compose network with the elements directory mounted at
`/data/elements`; do not add a host port mapping for 8091. Confirm the new
binary by checking the container start time and the `/healthz` response from
inside the container.

## Verify live

Run `go test ./cmd/elements/ -run TestHTTP` and `go build ./cmd/elements/`.
For a deployed container, run the health request from inside that container
against `http://elements:8091/healthz`, then list episodes through the same
compose-network address. Do not use a host-published port as the check.

## Failure modes

- Invalid slugs, including names containing `..`, and unknown stages return
  400 rather than touching the filesystem.
- A second run while another episode run holds the process lock returns 409.
- A stage failure is saved as `failed`; later stages are not run. A stage with
  an existing output is resumed rather than repeated.
- Missing episode roots and folders without `state.json` are ignored by the
  list operation; an unreadable or malformed state returns a JSON 500 error.

## Publish stage

- `runPublish` requires `<slug>.mp4` and `poster.jpg`; a missing input returns
  `publish: <file> is missing — run the assemble stage`.
- Duration is read with
  `ffprobe -v error -show_entries format=duration -of csv=p=0 <slug>.mp4`.
- `published.json` contains `slug`, `ready: true`, `url`, `duration_s`, and
  `published_at`. The URL is `<ELEMENTS_PUBLIC_URL>/elements/<slug>`.
- Success sends `Episode ready: <title> — <url> (<duration> s, 8 scenes)`
  through `jarvis-discord notify <message>`; `ELEMENTS_DISCORD_BIN` overrides
  the binary, and the command has a 60 s timeout with stdout and stderr passed
  through.
- A Discord failure is logged as `Discord message could not be sent` and does
  not fail publication. Failure notification sends
  `Element video failed: <title>, stage <stage>: <error>`.
- `hasPublished` recognizes only a `published.json` with `ready: true`;
  redoing the stage removes `published.json`.
