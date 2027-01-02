---
id: elements
name: Elements episode store and runner
summary: Stores episode state and runs the ordered elements stages.
group: media
kind: cli
status: active
compose: []
units: []
binaries: [cmd/elements]
ports: ["— (library)"]
docs: []
depends_on: []
---

## Purpose

The elements package provides the episode directory, persistent stage state,
and ordered runner used by the element-video pipeline. It is a library rather
than a long-running service.

## Interfaces

- `OpenEpisode` opens or creates an episode.
- `Episode.Run` and `Episode.RunAsync` execute the registered stages.
- `Episode.Redo` resets a stage and its successors.
- Stages register through `registerStage`; `notifyFailure` receives failures.
- `NewCaps` opens a broker connection with bounded retry.
- `Caps.Call` publishes an envelope-v2 request to `cap.<capability>.default`
  and waits on its per-call `flow.elements-...` reply queue.
- A matching `queue.Result` is acked and returned; non-OK statuses are
  returned to the caller for stage-level handling.

## Configuration

- `ELEMENTS_DIR` overrides the episode root; otherwise `$HOME/.local/share/jarvis/elements` is used.
- `RABBIT_URL` and `BROKER_URL` are accepted as broker URL aliases. With
  neither set, the queue package uses `RABBITMQ_URL` or its shared settings.

## Data

Each episode has a `state.json` file and stage output files below its directory.
The atomic save uses `state.json.tmp` followed by a rename.
Each capability call creates a temporary flow queue for its Result; the
queue is deleted after a matching Result is acked.

## Deploy

Build from a checkout of `main` with `go build ./...`. There is no long-running
service to restart.

## Verify live

Run `go test ./cmd/elements/ -run TestRunner`,
`go test ./cmd/elements/ -run TestCaps`, and
`go test ./cmd/elements/ -run TestAnimate`, then `go build ./...`. The
capability client and animate stage tests use fakes and do not require
RabbitMQ or a running video worker.

## Failure modes

- Invalid slugs and path parts are rejected.
- A stage error is saved as `failed` and later stages are not run.
- Concurrent runs are refused while another episode run holds the lock.
- Broker connection attempts back off until the supplied context is done.
- A wait deadline returns an error containing `timed out`; a foreign reply is
  requeued rather than acked.
- A worker Result with a non-OK status is returned without a Go error so the
  caller can treat it as a stage failure.

## Publish stage

- `runPublish` requires `<slug>.mp4` and `poster.jpg`; a missing input returns
  `publish: <file> is missing — run the assemble stage`.
- Duration is read with
  `ffprobe -v error -show_entries format=duration -of csv=p=0 <slug>.mp4`.
- `published.json` contains `slug`, `ready: true`, `url`, `duration_s`, and
  `published_at`. The URL is `<ELEMENTS_PUBLIC_URL>/elements/<slug>`, with
  `ELEMENTS_PUBLIC_URL` defaulting to `http://111.1.2.27:8080`.
- Success sends `Episode ready: <title> — <url> (<duration> s, 8 scenes)`
  through `jarvis-discord notify <message>` (the CLI's actual subcommand;
  `ELEMENTS_DISCORD_BIN` overrides the binary, and the command has a 60 s
  timeout with stdout and stderr passed through).
- A Discord failure is logged as `Discord message could not be sent` and does
  not fail publication. Failure notification sends
  `Element video failed: <title>, stage <stage>: <error>`.
- `hasPublished` recognizes only a `published.json` with `ready: true`;
  redoing the stage removes `published.json`.

## Animate stage

- `runAnimate` loads `storyboard.json` and submits one `video.animate` batch
  containing only scenes whose `clips/<id>.mp4` is missing. Scene ids are
  processed in sorted order; clip `i` (one-based) uses seed `1000 + 100*i`.
  Each request clip contains the scene id, absolute `images/<id>.png` path,
  and the scene's `motion_prompt`.
- The capability wait is **100 minutes**. The stage keeps waiting for the
  single Result; it does not resubmit the batch or stop the brain.
- A missing pending scene image fails with
  `animate: missing image <path> — run the images stage` before submission.
- Produced MP4 artifacts are copied to `clips/<id>.mp4`; when the Result's
  `seconds` data reports a clip, the stage logs
  `animate: <id> finished (%.0fs)`. A non-OK Result fails the stage with its
  Summary and Error. Clips already written remain on disk, so a redo resumes
  by requesting only the still-missing clips.
- `hasClips` is true only when every storyboard scene has a regular
  `clips/<id>.mp4`; cleaning the stage removes `clips/`.
