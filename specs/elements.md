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
assumes: [brain.model]
depends_on:
  - to: engine
    why: "local OpenAI-compatible chat completions and swap-window waits"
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
- `NewBrain`, `Brain.Ask`, and `Brain.AskJSON` call the local brain's
  OpenAI-compatible `/v1/chat/completions` endpoint. `Ask` validates the reply
  into the caller's Go value and retries invalid JSON up to three attempts.

## Configuration

- `ELEMENTS_DIR` overrides the episode root; otherwise `$HOME/.local/share/jarvis/elements` is used.
- `ELEMENTS_BRAIN_URL` overrides the local brain base URL (default
  `http://127.0.0.1:11434/v1`); `ELEMENTS_BRAIN_MODEL` overrides the model
  (default is the `brain.model` fact).
- `ELEMENTS_BRAIN_KEY_FILE` names the bearer key file (default
  `~/.config/jarvis/brain.key`). A missing file produces one warning and no
  Authorization header. `ELEMENTS_BRAIN_WAIT_S` sets the swap-window retry
  delay in seconds (default 15).

## Data

Each episode has a `state.json` file and stage output files below its directory.
The atomic save uses `state.json.tmp` followed by a rename.

## Deploy

Build from a checkout of `main` with `go build ./...`. There is no long-running
service to restart.

## Verify live

Run `go test ./cmd/elements/ -run TestScript`,
`go test ./cmd/elements/ -run TestRunner`,
`go test ./cmd/elements/ -run TestBrain`, and `go build ./...`.

## Failure modes

- Invalid slugs and path parts are rejected.
- A stage error is saved as `failed` and later stages are not run.
- Concurrent runs are refused while another episode run holds the lock.
- Brain transport errors and HTTP 502/503 responses wait for the swap window;
  they do not consume a JSON attempt. Invalid JSON consumes an attempt, and
  the third invalid reply returns an error containing `3 attempts`.
- A missing brain key file disables authentication rather than failing the
  request; context cancellation while waiting returns the context error.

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

## Script stage

- `runScript` loads `facts.json` from the episode root, asks the brain once for
  eight scenes, validates the result, and then asks one fact-support check per
  scene. An unsupported scene with a non-empty rewrite is replaced and the
  change is logged; supported scenes are left byte-identical. The final script
  is validated again before `script.json` is written atomically.
- The initial prompt requests exactly eight scenes with one or two sentences
  each and 140–150 words in total. Validation enforces ids `01` through `08`,
  non-empty narrations, known `fact_ids`, and a total of 130–160 words using
  `strings.Fields`. Sentence counting protects `Dr`, `Mr`, `Mrs`, `St`, `ca`,
  and digit-dot-digit decimals.
- `script.json` contains `[]Scene` with `id`, `narration`, and `fact_ids`.
  `hasScript` recognizes a JSON array with eight scenes, and `cleanScript`
  removes the file when the stage is redone.
