# Dashboard

Web UI for queue and job history. systemd unit, same shape as `jarvis-chat` and `agent-run`.

- Unit: `/etc/systemd/system/jarvis-dashboard.service` (repo: `systemd/jarvis-dashboard.service`)
- Binary: `/usr/local/bin/jarvis-dashboard` (`cmd/dashboard`)
- User: `agent` (so it reads the agent job store, not Nathan's empty one)
- URL: **http://111.1.2.27:8080/** (or http://localhost:8080 on the box)
- Polls `GET /html/dashboard` as HTML. `/api/state` stays JSON. The old :8081 shim is not needed for this build.
- Each Agent Job and Recent Job row has a **Log** link to `/jobs/<id>`: the worker's thoughts, tool calls, and outcomes, live while the job runs (see Live view below) and from that job's `transcript.txt` (or `output.txt` / `jobs.jsonl` summary if that is all that exists) afterwards. Empty jobs say “No log for this job.” Missing IDs 404. Traces stay in the existing job store; the dashboard does not keep a second copy.
- The `jobs.jsonl` fallback reads the **whole** history file, not a recent window, so a job whose record is the only trace it has still resolves however old it is (the store is looked up first; the history file is the fallback for ids with no job directory). It used to scan only the last 500 records, which 404'd every older history-only job with “No job with this ID is on disk” while its record was on disk. The per-job owner check (`jobVisibleFor`) uses the same lookup, so scope resolution matches what the page renders.
- Unbounded lists (approvals, agent jobs, recent jobs) first-paint **25 rows** and load more on demand. Older denied jobs stay in `jobs.jsonl`; the UI does not delete them.

## Settings sections

`/settings` is drawn from declarations, not from hand-written HTML:
`internal/settingsui.All()` lists the cards, the dashboard renders them
and the sections API saves them. A plugin adds one by declaring `Settings`
in its manifest; a core feature whose value lives in `settings.json` adds
a field plus one `Section` entry; a value behind its own API (the cloud
lane's worker count, the Users page) becomes a widget card instead.
`docs/settings-sections.md` walks all three with a worked example.

## Live view (worker thoughts, real time)

`/jobs/<id>` streams the worker's progress while a job runs, as
server-sent events from `GET /api/jobs/<id>/live`:

- **Transport** — `jarvis-jobs run` executes the agent with
  `--output-format stream-json --verbose --include-partial-messages`, so
  thoughts, tool calls, results and token deltas are JSON lines as they
  happen. Each completed line is XADDed to the job's Redis stream
  (`jarvis:job:<id>`, `MAXLEN ~ 5000`, the same depth the seed reads) by `internal/agentjob/stream.go`.
  The `redis` compose service carries it: host runners use
  `127.0.0.1:6379` (default), the dashboard container
  `redis://redis:6379` via `JARVIS_REDIS` (docker-compose.yml).
- **Events** — `meta` (job state), `seed` (everything published so far,
  from the last 5000 stream entries), `step` (one event or token delta as
  it arrives; deltas merge into the open block on the page), `done`.
  The stream's ID sequence makes seed-then-follow gap-free.
- **Fallback** — with Redis down, or for jobs that predate it, the
  endpoint seeds from the bounded transcript tail and polls the file
  every 2 s (`internal/dashboard/live.go`), so the page always works.
- The batch/formatted log view (`handleJobLogHTML`) parses the same
  stream-json lines, merging partial-message deltas, so live and final
  views match.
- A running job's stream carries a 6 h safety TTL (refreshed every 500
  lines, so a crashed round cannot pin it); a finished job's stream gets a
  1 h TTL when the runner closes it. After that the page falls back to
  `transcript.txt` in the job dir, the durable copy.

Does not require `agent-run`.

## Voice chat link

The subtitle bar's **Voice Chat** link is built from the request's `Host`
header (`voiceChatURLFromHost`), never hardcoded:

- `localhost`/`127.0.0.1`/`::1` → `http://<host>:8100/voice/chat` — localhost
  is a secure context, so the mic works and no cert warning appears.
- any other host → `https://<host>:8443/voice/chat` — browsers only expose
  the microphone in secure contexts, so remote LAN hosts must use the voice
  service's HTTPS listener (self-signed cert; see `scripts/gen_voice_cert.sh`).
  The plain-HTTP `:8100` port stays up for the Home Assistant integration.
- If the page was opened over plain HTTP anyway, it shows a banner pointing
  at the HTTPS URL instead of a bare "access denied" when the mic fails.

## Talking to the worker (interrupt without stopping)

The **Talk to the worker** box — on the dashboard and on each job's log
page (`/jobs/<id>`) — sends the agent a message the way you interrupt
Claude or Cursor: the running process is never stopped or restarted — the
message is injected into the agent's context.

- `POST /api/owner-message` stores the message in the agent inbox
  (`$JARVIS_DATA_DIR/inbox/`, default `~/.local/share/jarvis/inbox/`).
  `jarvis-jobs message [TEXT]` does the same from the shell.
- `jarvis-jobs run` exports `JARVIS_JOB_ID` into the agent session, and
  the hook `scripts/owner-message-hook.sh` (wired in `.claude/settings.json`)
  checks the inbox on every loop step:
  - **PreToolUse** — a waiting message is printed as `additionalContext`,
    so the model sees it before its next tool call;
  - **Stop** — a message that arrived just as the round was ending blocks
    the stop (exit 2) and feeds the message back, so the model gets one
    more turn with it.
- Messages sent while no job is running stay in the inbox; the runner
  folds them into the next round's prompt ("Messages from me sent while
  the agent was idle").
- The Agent Jobs section shows how many messages are waiting, and
  delivered messages are kept under `inbox/delivered/` (last 200).
- Other claude sessions in this repo (no `JARVIS_JOB_ID`) never touch the
  inbox, so the Discord chatbot cannot swallow a message meant for the
  worker.

Discord still has its old interrupt behavior (pause + `jarvis-reply`): a
DM to the bot pauses the job when the chat slot is busy. The dashboard
box is the non-pausing path.

## Stopping a running job

The job log page (`/jobs/<id>`) shows a **Stop work** button while the job
is running. It kills the round and **parks** the job: out of the active
queue, so the agent-run loop skips to the next work (full auto included).
Re-queue it any time with `jarvis-jobs requeue <id>` to run it again.

- `POST /api/jobs/{id}/stop` writes `$JARVIS_CONF/stop-signal`
  (default `~/.config/jarvis/stop-signal`), which the running job's signal
  watcher polls every second; the watcher parks the job and kills the
  round, and the page's live stream flips to "parked" on its own.
  `jarvis-jobs stop <id>` does the same from the shell and waits for the
  park.
- A stop that lands after the round already finished is a no-op:
  `Store.Stop` only acts on a running job. A stale signal file is cleared
  by agent-run before each round (and by the runner before it claims), so
  it can never park the next job.
- Parked is different from paused: a paused job is answered with
  `jarvis-reply` and re-queued by agent-run; a parked job simply waits —
  the loop moves on and stays moved on until it is re-queued.

## Inhibit

1. File: `touch /var/lib/jarvis/dashboard.disabled` then reboot, or `sudo systemctl stop jarvis-dashboard`. Undo: `rm` the file and `sudo systemctl start jarvis-dashboard`.
2. systemd: `sudo systemctl disable --now jarvis-dashboard`.

Install: `sudo bash scripts/install_dashboard.sh` from a checkout of this repo.

D0.3 should reuse this unit and only add `jarvis-worker.service`.
