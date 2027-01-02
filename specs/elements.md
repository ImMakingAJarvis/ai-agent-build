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

## Configuration

- `ELEMENTS_DIR` overrides the episode root; otherwise `$HOME/.local/share/jarvis/elements` is used.

## Data

Each episode has a `state.json` file and stage output files below its directory.
The atomic save uses `state.json.tmp` followed by a rename.

## Deploy

Build from a checkout of `main` with `go build ./...`. There is no long-running
service to restart.

## Verify live

Run `go test ./cmd/elements/ -run 'TestRunner|TestAssemble|TestPublish'` and `go build ./...`.

## Failure modes

- Invalid slugs and path parts are rejected.
- A stage error is saved as `failed` and later stages are not run.
- Concurrent runs are refused while another episode run holds the lock.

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

## Assemble stage

- `runAssemble` loads `script.json`, probes each `clips/<id>.mp4` and
  `audio/<id>.wav`, and gives each scene a target duration of narration plus
  0.3 seconds. Clips are scaled and padded to 1280x720 at 24 fps; longer clips
  are trimmed to the target.
- A short clip is extended from its extracted last frame, never by looping the
  original clip. The pad segment uses `zoompan` for a slow zoom and includes a
  `tpad=stop_mode=clone` final-frame safeguard. The requested `colour=black`
  pad spelling is retained in the command; ffmpeg builds that reject it are
  retried with the equivalent `color=black` spelling only for that error.
- `captions.srt` contains one cue per scene, with cumulative target durations
  and the scene narration as its body. The final concat is burned with the
  DejaVu Sans subtitle style and normalized with `loudnorm=I=-16:TP=-1.5:LRA=11`.
  The output is H.264/AAC, 1280x720, 24 fps, with faststart enabled.
- `poster.jpg` is taken at one second, or at zero when the finished video is
  shorter than one second. ffprobe must report 1280x720 or assembly fails with
  `assemble: output is %dx%d, want 1280x720`.
- `hasVideo` requires `<slug>.mp4`, `captions.srt`, and `poster.jpg`; redoing
  the stage removes those files and `build/`.
