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
- `NewCaps` opens a broker connection with bounded retry.
- `Caps.Call` publishes an envelope-v2 request to `cap.<capability>.default`
  and waits on its per-call `flow.elements-...` reply queue.
- A matching `queue.Result` is acked and returned; non-OK statuses are
  returned to the caller for stage-level handling.
- `NewBrain`, `Brain.Ask`, and `Brain.AskJSON` call the local brain's
  OpenAI-compatible `/v1/chat/completions` endpoint. `Ask` validates the reply
  into the caller's Go value and retries invalid JSON up to three attempts.

## Style checks

- The fixed `artStyle` constant is: `Cute storybook illustration, soft rounded shapes, thick clean outlines, gentle pastel colours, warm light, simple uncluttered background. All people are small rounded figures with smooth lavender skin, a round head, two black dot eyes and a small smile, with no nose and no other facial features. No text, no letters, no watermark.`
- `StylePrefix` returns that constant; `StylePrompt` returns the constant, a newline, and the trimmed scene prompt.
- `CheckPrompt` rejects case-insensitive whole-word or clear-stem mentions of race, ethnicity, nationality, skin colour or tone, and facial features. The banned terms are `race`, `racial`, `ethnic`, `ethnicity`, `asian`, `african`, `caucasian`, `european`, `hispanic`, `latino`, `black`, `white skin`, `brown skin`, `dark skin`, `pale skin`, `fair skin`, `light skin`, `skin tone`, `complexion`, `beard`, `moustache`, `mustache`, `nose`, `eyebrows`, `eyelashes`, `lips`, `cheekbones`, `wrinkles`, `freckles`, and `tattoo`. `white`, `grey`, and `plum` are allowed for hair; only a colour immediately describing skin is rejected.
- `ImageReport` and `CheckImageReport` validate lavender skin, simple dot-eye-and-smile faces, absence of text or letters, and presence of every listed scene object.

## Configuration

- `ELEMENTS_DIR` overrides the episode root; otherwise `$HOME/.local/share/jarvis/elements` is used.
- `RABBIT_URL` and `BROKER_URL` are accepted as broker URL aliases. With
  neither set, the queue package uses `RABBITMQ_URL` or its shared settings.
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
Each capability call creates a temporary flow queue for its Result; the
queue is deleted after a matching Result is acked.

## Deploy

Build from a checkout of `main` with `go build ./...`. There is no long-running
service to restart.

## Verify live

Run `go test ./cmd/elements/ -run TestStyle`,
`go test ./cmd/elements/ -run TestStoryboard`,
`go test ./cmd/elements/ -run TestRunner`,
`go test ./cmd/elements/ -run TestCaps`,
`go test ./cmd/elements/ -run TestBrain`,
`go test ./cmd/elements/ -run TestResearch`,
`go test ./cmd/elements/ -run TestReferences`, and `go build ./...`. The capability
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

## Voice stage

- Claudia is designed once below `<ELEMENTS_DIR>/voices/claudia`. The design
  request uses `audio.speak` with `mode=design`, the fixed Claudia instruction
  and text, and `count=3`; `voice-1.wav` is copied to `claudia.wav` when the
  selected voice is first created. No real person's recording is used as an
  input.
- Narration loads `script.json` and sends one `audio.speak` request for all
  scenes whose `audio/<id>.wav` is missing. After that result, `runVoice`
  calls `submitImages` before any `audio.transcribe` check: missing character
  sheets and scene images are submitted in the same swap window, and
  transcription remains afterward on its CPU placement. Submission failures
  are returned as `voice: images: ...`.
- Each file is then checked with `audio.transcribe`; the worker's
  index/artifact text is used when the Result does not carry text directly.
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

## Storyboard stage

- `runStoryboard` loads `script.json` and `facts.json` from the episode root and
  makes one `AskJSON` request for eight scenes keyed by scene id. The system
  prompt requests one still-picture `image_prompt`, one action-plus-camera-move
  `motion_prompt`, and the named `people` and `objects` for each scene.
- `storyboard.json` is a JSON object keyed by `"01"` through `"08"`; each value
  has `image_prompt`, `motion_prompt`, `people`, and `objects`. Both name lists
  must be present as arrays, although either may be empty. The file is written
  atomically through `storyboard.json.tmp`; `hasStoryboard` requires all eight
  scene ids and `cleanStoryboard` removes the file on redo.
- The fixed art style is the `StylePrefix` from the style checks. An optional
  style prefix is removed before validation, so its allowed words such as
  `no text`, `no letters`, and `no nose` are not mistaken for scene content.
  The scene prompt alone must not contain the standalone words `text`, `letter`,
  `letters`, `label`, `caption`, `title`, or `sign reading`, nor a quoted string.
- `CheckPrompt` is applied to both the image and motion scene prompts, rejecting
  race, ethnicity, skin-tone, and facial-feature descriptions. A motion prompt
  cannot contain the standalone word `then` or more than one semicolon; one
  semicolon may separate the single action from the slow camera move. Validation
  failures are wrapped as `storyboard: scene <id>: <error>`.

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

## Images stage

- `submitImages` loads `storyboard.json` and `credits.json`, creates missing
  character sheets, and submits every missing scene image before writing the
  results to `images/`. `runImages` calls it first, then keeps the
  `image.describe` checks, retries, and flags; a direct images-stage run still
  generates missing outputs.
- The inputs used by submission and checking are `storyboard.json`,
  `credits.json`, and `flags.json`. For each real person named in a scene, an
  acceptable credit first stages
  `refs/<file>` in `ART_REFS_DIR` (default `/var/lib/jarvis/art/refs`) as
  `el-<slug>-sheet-<key>.jpg`. The sheet request uses the fixed style prompt,
  `model=klein`, `size=16x9`, seed 700, and only that staged portrait name;
  its PNG is saved as `images/sheet-<key>.png` and staged as
  `el-<slug>-sheet-<key>.png`. A person without an acceptable credit gets no
  sheet, and the scene runs without a reference.
- Missing scene images are built as a batch of `image.generate` requests with
  `StylePrompt(scene.image_prompt)`, `model=klein`, `size=16x9`, and only the
  staged character-sheet PNG names in `refs`; a portrait photo is never a
  scene reference. Generation waits up to 24 hours for a GPU window. The first
  attempt for one-based scene index `i` uses seed `1000+i`; retries use
  `1000+100*i+attempt` for attempts 1 and 2. A non-OK Result fails the stage
  with its Summary and Error, and each produced PNG is copied to
  `images/<id>.png`.
- Each image is described through `image.describe` using its absolute path and
  a five-minute wait. The caption is read from `images[0].caption` in the
  returned `index.json` artifact, then one `AskJSON` call checks four things:
  whether every figure's skin is lavender, whether every face has only dot
  eyes and a small smile, whether any text/letter/number is present, and which
  listed scene objects are missing. A failed check regenerates only that scene
  with the next seed and re-checks; after two failed retries the image stays
  and `flags.json` records the `CheckImageReport` error without duplicates.
- `hasImages` requires every storyboard scene to have `images/<id>.png`;
  `cleanImages` removes `images/`.
