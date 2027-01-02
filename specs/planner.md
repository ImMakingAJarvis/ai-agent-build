---
id: planner
name: Planner (jarvis-planner)
summary: Runs planning jobs on DeepSeek at night or on the button. Swaps the brain out, writes designs, mock-ups and small task cards, and brings the brain back.
group: agent
kind: container
status: active
compose: [planner]
units: []
binaries: [cmd/planner]
ports: ["— (no listener)"]
docs: [docs/planning-window.md]
assumes: [planner.default, executor.local]
restart_on: [config/models.yaml, config/review.yaml]
depends_on:
  - to: engine-tandem-planner
    why: "the model that plans"
  - to: resourced
    why: "POST/DELETE /window/planning swaps the brain out and back"
  - to: worker
    why: "parks a night model's planning jobs in the job store"
  - to: jarvis-jobs
    why: "the job store is its queue, and it files the task jobs there"
  - to: rabbitmq
    why: "publishes task.submitted for each card"
  - to: engine
    why: "the brain draws its side of a mock-up comparison"
  - to: chat
    why: "the catch-up cursor says when the owner wrote"
  - to: jarvis-discord
    why: "one line per window and per plan"
---

## Purpose

Plans with a model too big to run beside the brain. Once a night (default
01:00-06:00, box time) or when the owner presses **Run planning now**, it
opens a planning window, works through every waiting plan, and always gives
the brain back.

A plan is one conversation (`internal/planner`): read the repository, write
the design, have web pages designed, file task cards. The rules are
`prompts/planner.md`, `prompts/designer.md` and `prompts/mockup.md`.

**What it cannot do.** Its tools only read (`list_dir`, `read_file`,
`search`, `kanban`, `job_failures`) or write its own plan (`write_design`,
`design_page`, `add_card`, `edit_card`, `remove_card`, `finish`). There is no tool to edit
a file, run a command, merge or deploy. The container has no docker socket
and no git, GitHub or Plane credentials, and mounts the repository read-only.

**Cards are checked by code** (`CheckCard`), and a vague one is sent back
with the reasons: 1-5 real file paths, at least two exact steps, no "as
needed" / "etc." / "decide how", and one command as the check that does not
pass without the task (`go build ./...` is refused). No card is accepted
before the design.

**Web pages.** `design_page` asks the designer model
(`settings.default_designer`; empty = the planner) for the layout, colours,
spacing and type plus a starter HTML/CSS mock-up with nothing loaded from the
network. Pages are drawn with thinking off (`reasoning_effort: none`): with it
on, the first real page used its whole token limit thinking. A card that builds the page carries those notes and the path of the
mock-up.

## Interfaces

- **Queue**: the job store. The worker parks a planning job whose model has
  `window: planning` in `config/models.yaml`, with the reason "waiting for
  the planning window…". An interrupted plan stays parked
  and goes on from its saved design, pages and cards (`draft.json`).
- **Files shared with the dashboard**, in `~/.local/share/jarvis/planning`
  (`PLANWIN_DATA`):
  - `schedule.json` (read): `enabled`, `night_start`, `night_end`,
    `max_window_minutes`, `planner_model`. Missing or broken = defaults.
  - `requests/run-now-*.json` (read, deleted when the window opens).
  - `state.json` (written every 20 s): `updated`, `phase` (`idle`,
    `waiting_brain`, `opening`, `starting_engine`, `running`, `closing`),
    `reason`, `serving` (`reviews` or `plans`, empty when not serving),
    `started_at`, `pending_plans`, `running_plans`, `next_night_window`,
    `note`.
  - `history.jsonl` (appended): `reason`, `started_at`, `ended_at`,
    `minutes`, `plans_before`, `plans_after`, `outcome` (`done`, `timeout`,
    `preempted`, `error`), `error`.
  - `mockups/<id>/`: the blind comparison (`internal/mockups`).
- Review backlog: `~/.local/share/jarvis/review/queue.json` (read): JSON
  `updated` (Unix seconds), `ready` (PR count), and `batch_size` (the
  threshold for a reviews-only window). Missing, unreadable, malformed, or
  older than 15 minutes means zero ready reviews; an omitted `batch_size`
  defaults to 10. The post-preemption cooldown comes from
  `REVIEW_CONFIG` (default `/config/review.yaml`), `batch.cooldown_minutes`;
  a config load failure uses 60 minutes.
- **Marker** `~/.local/state/jarvis/planning-hold`, refreshed every 20 s while
  a window is wanted or open. Fresh = no new brain rounds
  (`jarvis-jobs next`) and resourced keeps the window.

Window rules (`internal/planner/window.go`):

- One try per night; a button run does not use it up. A reviews-only window
  opens at any hour when `ready >= batch`, and never consumes the night try.
- Reviews are served before plans. A night or button window with reviews also
  serves them first, then starts plans when the review backlog drains.
- It waits up to 30 minutes for a running brain round. At night and for review
  windows it also needs 10 minutes without a message from the owner. Chat or
  another window puts it off for 10 minutes.
- A message from the owner, a call, a game, the kill switch or the time limit
  ends the window at once. Every way out stops the plan, closes the window
  and checks the brain.
- A plan that uses up two whole windows fails. So does one that hits
  three errors without saving anything new; before that it tries again from
  its saved draft.

## Configuration

- Compose env: `RESOURCED_URL`, `PLANNER_ENGINE_URL`, `ENGINE_URL`,
  `ENGINE_AUTH_FILE`; optional `PLANNER_REPO`, `PLANNER_PROMPTS_DIR`,
  `PLANNER_MODELS_FILE`, `REVIEW_CONFIG` (default `/config/review.yaml`).
  `env_file`: `rabbitmq.env`, `discord.env`.
- **Kill switch**: `touch ~/.local/share/jarvis/planning/disabled`, or
  untick *Planning on* on `/planning`. An open window closes within 20 s.
- Another planner or designer: give its registry entry the role `planner` or
  `designer` and pick it on `/settings`. A local one must be served by the
  planner engine (`window: planning`, and `planner_model` in
  `schedule.json`). Models with engine `anthropic` cannot be called from here.

## Data

- `controller.json`, `timeouts.json`, `errors.json` next to the shared files.
- Per plan: `~/.local/share/jarvis/plans/<job>/design.md`,
  `mockup-<page>.html` and, until it is filed, `draft.json`; `plan.md` and `tasks.json` in the job's directory.

## Deploy

    docker compose build planner && docker compose up -d planner

A merge deploys it. The engine's image is separate and built by hand
(specs/engine-tandem-planner.md).

## Verify live

    docker logs --tail 20 jarvis-planner
    curl -s localhost:8080/api/planning     # service.alive is true

End to end: upload a plan on the dashboard, press Run planning now, and watch
`/planning`.

## Failure modes

- The planner dies or hangs: its marker goes stale and resourced closes the
  window within 2.5 minutes. On restart it closes a window it left open.
- resourced dies mid-swap: its journal brings the brain back when it starts.
- Both are down: the engine exits on the stale marker, and the watchdog's
  deadline (the window's length + 30 minutes) starts the brain.
- The engine image is missing: the window is refused with the brain still up,
  and the history says so.
- The review `queue.json` is missing, unreadable, malformed, or stale (older
  than 15 minutes): it reports zero ready reviews, so no reviews-only window
  opens; existing plan windows are unchanged. A review config load failure
  uses the 60-minute cooldown.
- Once the design is saved, a conversation past two fifths of the context
  drops the files it read and its earlier thinking, to leave room for cards.
  After that, 12 reads in a row are enough: the next card has to come first.
- A tool call is cut off at the token limit: it is not sent back to the engine
  (which answers 500 to one, 2026-12-23); the planner is told to send a
  shorter one. A cut-off, malformed or refused write does not change the draft
  or reset the error tally; only a saved design, page or card counts as progress.
  `remove_card` with a missing card ID is refused and leaves the draft unchanged.
- The plan outgrows the context (131072 tokens): it fails and asks to split
  the request. Past two thirds the read tools are refused, so it writes.

## Review windows

- 10 or more ready reviews open a window at any hour with reason `reviews`;
  fewer wait for the night window or the button, which also open for reviews
  alone.
- The usual rules hold: a brain round, 10 quiet minutes, and a message, call or
  game ends the window. Reviews run first, and a `reviews` window runs only
  reviews.
- `serving` (`reviews`, `plans` or empty) is written to `state.json`.
- `cooldown_minutes` applies after a review window is cut short.
- The backlog comes from `~/.local/share/jarvis/review/queue.json`; anything
  older than 15 minutes reads as 0 ready reviews.
