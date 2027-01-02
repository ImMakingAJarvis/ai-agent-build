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

## Style checks

- The fixed `artStyle` constant is: `Cute storybook illustration, soft rounded shapes, thick clean outlines, gentle pastel colours, warm light, simple uncluttered background. All people are small rounded figures with smooth lavender skin, a round head, two black dot eyes and a small smile, with no nose and no other facial features. No text, no letters, no watermark.`
- `StylePrefix` returns that constant; `StylePrompt` returns the constant, a newline, and the trimmed scene prompt.
- `CheckPrompt` rejects case-insensitive whole-word or clear-stem mentions of race, ethnicity, nationality, skin colour or tone, and facial features. The banned terms are `race`, `racial`, `ethnic`, `ethnicity`, `asian`, `african`, `caucasian`, `european`, `hispanic`, `latino`, `black`, `white skin`, `brown skin`, `dark skin`, `pale skin`, `fair skin`, `light skin`, `skin tone`, `complexion`, `beard`, `moustache`, `mustache`, `nose`, `eyebrows`, `eyelashes`, `lips`, `cheekbones`, `wrinkles`, `freckles`, and `tattoo`. `white`, `grey`, and `plum` are allowed for hair; only a colour immediately describing skin is rejected.
- `ImageReport` and `CheckImageReport` validate lavender skin, simple dot-eye-and-smile faces, absence of text or letters, and presence of every listed scene object.

## Configuration

- `ELEMENTS_DIR` overrides the episode root; otherwise `$HOME/.local/share/jarvis/elements` is used.

## Data

Each episode has a `state.json` file and stage output files below its directory.
The atomic save uses `state.json.tmp` followed by a rename.

## Deploy

Build from a checkout of `main` with `go build ./...`. There is no long-running
service to restart.

## Verify live

Run `go test ./cmd/elements/ -run TestStyle`, `go test ./cmd/elements/ -run TestRunner`, and `go build ./...`.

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
