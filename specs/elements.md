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

## Style checks

- The fixed `artStyle` constant is: `Cute storybook illustration, soft rounded shapes, thick clean outlines, gentle pastel colours, warm light, simple uncluttered background. All people are small rounded figures with smooth lavender skin, a round head, two black dot eyes and a small smile, with no nose and no other facial features. No text, no letters, no watermark.`
- `StylePrefix` returns that constant; `StylePrompt` returns the constant, a newline, and the trimmed scene prompt.
- `CheckPrompt` rejects case-insensitive whole-word or clear-stem mentions of race, ethnicity, nationality, skin colour or tone, and facial features. The banned terms are `race`, `racial`, `ethnic`, `ethnicity`, `asian`, `african`, `caucasian`, `european`, `hispanic`, `latino`, `black`, `white skin`, `brown skin`, `dark skin`, `pale skin`, `fair skin`, `light skin`, `skin tone`, `complexion`, `beard`, `moustache`, `mustache`, `nose`, `eyebrows`, `eyelashes`, `lips`, `cheekbones`, `wrinkles`, `freckles`, and `tattoo`. `white`, `grey`, and `plum` are allowed for hair; only a colour immediately describing skin is rejected.
- `ImageReport` and `CheckImageReport` validate lavender skin, simple dot-eye-and-smile faces, absence of text or letters, and presence of every listed scene object.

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

Run `go test ./cmd/elements/ -run TestStyle`, `go test ./cmd/elements/ -run TestRunner`,
and `go test ./cmd/elements/ -run TestCaps`, then `go build ./...`. The capability
client tests use a fake broker and do not require RabbitMQ.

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

## Voice stage

- Claudia is designed once below `<ELEMENTS_DIR>/voices/claudia`. The design
  request uses `audio.speak` with `mode=design`, the fixed Claudia instruction
  and text, and `count=3`; `voice-1.wav` is copied to `claudia.wav` when the
  selected voice is first created. No real person's recording is used as an
  input.
- Narration loads `script.json` and sends one `audio.speak` request for all
  scenes whose `audio/<id>.wav` is missing. Each file is then checked with
  `audio.transcribe`; the worker's index/artifact text is used when the Result
  does not carry text directly.
- WER normalisation lower-cases, strips punctuation, replaces digit runs and
  spoken number runs with `num`, and collapses whitespace. The edit distance
  is divided by the longer normalized word list, matching the stage's
  insertion example (`a b c d` to `a b c d e` is 0.2). Above 0.10, only that
  scene is regenerated and rechecked, at most twice; a still-bad file remains
  in place and is appended to `flags.json` without duplicate entries.
- The total of the speech Result's per-id `seconds` (with ffprobe fallback for
  pre-existing files) must be inclusively between 50 and 75 seconds. `hasVoice`
  requires every script scene to have its audio file; cleaning the voice stage
  removes `audio/`.
