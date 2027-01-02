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

Run `go test ./cmd/elements/ -run TestResearch`,
`go test ./cmd/elements/ -run TestRunner`,
`go test ./cmd/elements/ -run TestBrain`,
`go test ./cmd/elements/ -run TestReferences`, and `go build ./...`.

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

## Research stage

- `runResearch` uses `State.Topics` when it is non-empty, otherwise
  `defaultTopics(e.Slug)`, and saves the chosen topics back into the episode
  state. It searches each topic with Brave (`count=8`), fetches the hits with
  a per-run URL cache, and asks `Brain.AskJSON` for JSON claims.
- `defaultTopics("hydrogen")` returns exactly the topics `Boyle's flammable
  gas from metal and acid`, `Cavendish in 1766`, `Lavoisier naming it
  water-former`, `the hydrogen spectrum and the atom`, and `hydrogen in
  stars`. Other slugs use `history of <slug>`, `discovery of <slug>`, and
  `<slug> in everyday life`.
- A claim is accepted only with at least two sources on different hostnames
  (a leading `www.` is ignored), source URLs among the fetched pages, and
  quotes of at least 25 characters found in the corresponding page after
  whitespace collapsing and case folding. Survivors are numbered `f1`, `f2`,
  and so on in order.
- Fewer than eight surviving claims returns `research: only N claim(s)
  survived, need 8`. A successful run writes `facts.json` as `[]Fact` at the
  episode root; `hasFacts` recognizes at least eight facts and `cleanFacts`
  removes the file.
- Brave and page-fetch requests use `httpClient()` (30 s timeout) and
  `User-Agent: element-video-pipeline/1.0`. Brave sends
  `Accept: application/json` and `X-Subscription-Token` from
  `hermes.BraveAPIKey()`. Page responses are limited to 2 MB, script/style
  blocks and tags are removed, whitespace is collapsed, and text is capped at
  20,000 characters. A fetch failure drops only that source.

## References stage

- `runReferences` reads the scene-keyed `storyboard.json` and searches once per
  distinct non-empty `people` or `objects` name. Commons queries use
  `action=query`, `generator=search`, `gsrnamespace=6`, `gsrlimit=10`,
  `prop=imageinfo`, `iiprop=url|extmetadata`, and `iiurlwidth=1024`, with the
  shared `httpClient()` and `User-Agent: element-video-pipeline/1.0`.
- Only case-folded `public domain`, `cc0`, `cc0 1.0`, or `pd` licences are
  accepted. CC BY, CC BY-SA, GFDL, fair use, and every other licence are
  skipped. The first acceptable candidate is downloaded as a thumbnail when
  available, otherwise its original URL, into `refs/<slug>.jpg`; slugs contain
  only lower-case ASCII letters, digits, and `-`, and are at most 40 characters.
- `credits.json` is an array of `{key, title, file_page, author, licence, date,
  file}` records. The file page comes from `descriptionurl`; artist and date
  have HTML tags removed, entities unescaped, whitespace collapsed, and are
  capped at 120 and 40 characters respectively. The licence is retained as
  returned by Commons.
- A name with no acceptable file is logged and skipped without failing the
  stage, and an empty `credits.json` array is a valid completed output.
  Search transport/HTTP/decode failures remain stage errors. `hasReferences`
  accepts any valid credits array, including empty; `cleanReferences` removes
  `credits.json` and `refs/`.
