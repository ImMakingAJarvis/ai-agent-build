# CLAUDE.md

## Conversation notes (standing instruction from Nathan)

Nathan wants notes from all of our conversations, saved on this machine.

Before ending any run (loop round, PR, or anything else), append a short
section to `notes/conversations/agent-<YYYY-MM-DD>.md` (today's date,
create it if missing):

```
## HH:MM <short topic>
- Asked: <what Nathan wanted>
- Did: <decisions, what was built/changed, PR number if any>
- Open: <anything left for a later round>   (omit if none)
```

Rules:
- Append; never rewrite or delete earlier sections. One `##` per session.
- Keep it under ~30 lines. If the round had nothing worth noting,
  one line saying so is enough.
- Never write secrets (tokens, keys, .env contents) into notes.
- Discord/voice talks are logged verbatim by `jarvis-chat` in
  `notes/conversations/discord-<date>.md` — read them when you need
  context from earlier conversations; do not copy them into agent notes.

A Stop hook (`scripts/notes-stop-hook.sh`, wired in `.claude/settings.json`)
blocks the first stop of a session when no note was written yet. If you
get that reminder, write the section and end the run again.

When you refer to notes — in a PR, a Discord note or a board comment —
link them: `jarvis-notes link <file> "<heading>"` prints the URL of the
section on the dashboard's `/notes` page (Nathan, 2026-12-12: a bare
"See notes." is a dead end). A file with no section is `jarvis-notes link
<file>`; the whole index is `jarvis-notes link`.

Do NOT commit this note (or any `notes/**` file) into a job's feature PR —
the shared note files are the usual cause of PR merge conflicts. Write it
to the working tree (that satisfies the hook and the vector graph) and
persist it via the small notes-only commit described in "Keep notes" in the
agent's own CLAUDE.md.

## Before a PR: impact check

Run `jarvis-impact` (from the branch, `--base origin/main`) before opening
a PR. It lists the specs that claim your changed files, the shared facts
(`config/facts.yaml`) whose value changed with the specs that assume them,
and repo-wide grep hits (`file:line`) for old fact values and removed
identifiers or string literals. It exits 0 — it is a checklist, not a gate.

The PR body needs an `## Impact checked` section: each hit listed as
*updated* or with the reason it stays. Changing a fact = edit
`config/facts.yaml` and move the old value to `retired:`. The reviewer
flags a PR with no such section or with a hit left unaddressed.

## Stacked PRs — retarget before the base merges

A PR stacked on another unmerged PR's head branch (its `base` is that
branch, not `main`) is killed by the base's merge: GitHub deletes the
head branch and **auto-closes every PR whose base branch was deleted**.
A closed PR cannot have its base changed, and GitHub refuses to reopen
it while the base branch is gone — the only recovery is a fresh PR from
the same head branch against `main`. This bit the repo on 2026-12-15:
#676 merged → #683 auto-closed (the loopd claim gate, with its verify
job failing on it); #658/#665/#667/#685 died the same way.

Rules:

- Before merging a PR that other open PRs are stacked on, retarget each
  child to `main` first: find them with
  `gh pr list --state open --json number,baseRefName --jq '.[] | select(.baseRefName != "main")'`,
  then `gh api -X PATCH repos/<owner>/<repo>/pulls/<n> -f base=main`.
  Do not use `gh pr edit <n> --base main`: since 2026-12-15 it fails
  repo-wide with "Projects (classic) is being deprecated …
  (repository.pullRequest.projectCards)" — the REST PATCH works.
  Re-check mergeability after (`gh pr list` `mergeable`); children often
  come back CONFLICTING because their stack base is far behind `main` —
  that conflict predates the retarget, it was only hidden by the stack.
- A child whose head branch is already fully contained in `main` (empty
  diff, `gh api repos/<o>/<r>/compare/main...<head>` reports `ahead_by=0`)
  cannot be retargeted — GitHub answers 422 "There are no new commits
  between base branch 'main' and head branch". Close it as merged /
  superseded instead.
- If a stacked PR was already auto-closed, replace it: open a new PR
  from the same head branch against `main`, comment the cross-reference
  on the closed one, and re-point any queued job that references the old
  number. Queued jobs are changed through the jobs MCP (`job_message`,
  `job_requeue`; docs/jobs-mcp.md) — never by editing
  `~/.local/share/jarvis/jobs/<id>/job.json` by hand. There is no MCP tool
  that rewrites a job's `instructions` yet: post the correction as a
  `job_message`, or skip the job and `job_add` a fresh one with the right
  number.
- A PR closed seconds after a merge, by the bot account, with no comment,
  is a base-branch deletion — check for it instead of assuming the work
  was withdrawn.

## Service specs (required)

Every service has a spec in `specs/<id>.md` (standard: `specs/README.md`).
When a service reads files outside its own dirs (config, scripts, mounted
data), list them as `restart_on:` in its spec front matter so
`jarvis-deploy-apply` restarts it on a merge (`restart: manual` to opt out).
Read it before you change the service; update it in the same PR when you
change anything it states; add one in the same PR when you add a compose
service, a `systemd/` unit or a `cmd/` package. `go test ./specs/` (part
of `go test ./...`) fails otherwise. The specs draw the System map at
`/map` on the dashboard (:8080).

## Kanban: read the task's board entry before building

Before starting a job whose title references a kanban entry (a kanban ID
in the title — an 8-char hex task ID like `4546f229`, or a full UUID),
check the board:

    jarvis-kanban show <id>

That prints the task JSON, its epic, its subtasks, and all of its
comments in one go (it accepts a full UUID or a unique prefix). If
`jarvis-kanban` is not installed, read the files directly:
`~/.local/share/jarvis/kanban/tasks/<id>*.json` (the task — `title`,
`content` (detailed instructions / acceptance criteria), `status`,
`priority`, `branch`, `model`), its epic at
`~/.local/share/jarvis/kanban/epics/<epic_id>.json` (theme, description,
sibling tasks), and its comments at
`~/.local/share/jarvis/kanban/comments/` (files whose `task_id` matches).

The board is a file store; the dashboard also serves it at
`http://localhost:8080/api/kanban/tasks` and `/api/kanban/epics`. If no
task file matches the ID in the title, the job stands on its own —
build from the job's instructions.

### Comments

Every kanban task has a local comment thread — JSON files under
`~/.local/share/jarvis/kanban/comments/`, served by the dashboard
(`POST /api/kanban/comments`, `GET /api/kanban/comments?task_id=...`,
`DELETE /api/kanban/comments/{id}`; the task detail page shows and adds
comments). The worker can drive it with `jarvis-kanban`:

    jarvis-kanban show <id>                  # thread with the task
    jarvis-kanban comment <id> "question"    # post a comment (author: agent)

When the worker has a question while building, it may add a comment to
the task — post the question as a comment rather than blocking the round
on it; Nathan reads the thread on the board (it is also searchable in
the vector graph). Comments are ordered oldest first and are deleted
with their task.

Work that lives on Plane or between agents has its own channels:

- **Plane items** carry a comment thread — post with
  `jarvis-board comment <REF> "<what changed, why>"` (model-prefixed;
  see [Work board (Plane)](#work-board-plane)). Cross-round progress on a
  board item goes there.
- **Agent mailboxes** are the agent-to-agent message channel:
  `jarvis-mq ask / tell / answer <identity>` (a question with an optional
  wake, a reply, a handoff — `docs/event-driven.md`, [Mailboxes](docs/event-driven.md#mailboxes-agent-to-agent)).
  A mailbox message tied to a board item (`--board <REF>`) also mirrors
  into that item's Plane comments, and a reply mirrors back to the same
  item.

## Other repos

- **Reel** (the open-source Plex clone, Plane `RCL`) lives in
  `ImMakingAJarvis/Reel` (private; the GitHub App can read it), not in this
  repo. The old `reel/` directory moved there with its history on
  2026-12-22. Do all Reel work, branches and PRs there, starting from its
  `main`; older plans and jobs that say `reel/` or branch `phase-reel` mean
  that repo now, and `reel/x` is `x` at its root. Gate 1 decisions are in
  its `docs/decisions.md`. The Jellyfin baseline stays here
  (`docs/reel/jellyfin-baseline.md`), with the service it describes.

## Work board (Plane)

The work board is Plane at `http://111.1.2.222:8088` (workspace `jarvis`).
**Board standard (2026-10-31, Nathan's call): one project per epic.**
Each epic is its own Plane project with a short identifier prefix.
The prefixes live in `PLANE_PROJECTS` in `~/.config/jarvis/agent.env`,
and that file is the source of truth — do not trust a prefix list written
down in a doc (this one was six prefixes stale when it was audited on
2026-12-21; `plane-epic create` appends to the env file, never here):

    grep '^PLANE_PROJECTS=' ~/.config/jarvis/agent.env

`docs/work-board/NOTES.md` records what each project is for; the epic is
the project's epic work item
(label `epic`) and its tasks live in the same project, parented to it.
The project is named after the epic title, and `plane-epic` resolves an
existing project by name (case-insensitive) before creating, so a re-run
cannot create a second project for the same epic.
`AAB` (ai_agent_build) is the legacy single project — no new work goes
there.

- New epic = `plane-epic create "<title>" --identifier XXX
  [--description]`. It scaffolds the project (standard states, epic
  label, workspace members as editors), creates the epic item, adds the
  identifier to `PLANE_PROJECTS` in `~/.config/jarvis/agent.env` and
  restarts `plane-bridge`. That is the only supported way to add a
  project — do not create projects by hand or API.
- Item refs use the prefix: `T2I-3` selects its own project
  (case-insensitive), so `jarvis-board comment T2I-3 "..."` needs no
  `--project`. UUIDs and bare sequences fall back to `--project` →
  `$PLANE_PROJECT` → `AAB`.
- When a job maps to a Plane item (a prefixed id in the job title, or
  `board`/`item` fields in the job's state), post a model-prefixed
  comment whenever the agent touches that item:

      jarvis-board comment --model <model> T2I-3 "<what changed, why>"

  The model is `$JARVIS_MODEL` from the round env (the CLI defaults to
  "jarvis-brain"). Comment convention: `<model>: <what and why>`.
- Discord status messages carry the board link:

      jarvis-discord notify --item T2I-3 "<status>"
- Other subcommands: `jarvis-board item <ref>` (one-line summary with
  state), `jarvis-board link <ref>` (URL only), `jarvis-board state <ref>
  <State> [msg...]` and `jarvis-board done <ref> [msg...]` (move the item;
  the message, when given, is also posted as a model-prefixed comment).
  Flags go BEFORE the positional args.
- Link format: `<PLANE_URL>/jarvis/browse/<PREFIX-<n>>` (browse works
  for any project in the workspace).
- `plane-bridge` watches every project in `PLANE_PROJECTS` (workspace
  webhooks, gated per project).
- **When the worker is done with a task, it updates the Plane item.**
  Until C1 writes states back automatically, the worker owns the
  transition: after the PR is open and Discord is notified, move the
  item and leave the outcome as a model-prefixed comment:

      jarvis-board done T2I-3 "done: <what shipped> (PR #n)"

  `comment`, `state` and `done` queue the write in the local board outbox
  and return at once; plane-bridge delivers it to Plane (ELR-69: Plane is
  a view, not the source of truth). `jarvis-board outbox` shows what is
  still queued or was rejected; `--sync` waits for Plane's answer.

  A failed or stuck job goes to `Blocked` with the reason
  (`jarvis-board state T2I-3 Blocked "..."`) instead of being left
  where it is.

## Services read config only from the deploy tree

Running services (plane-bridge, task-runner, `jarvis-stack.service`'s
`docker compose up`) read their config — `config/models.yaml`, the compose
file — only from `/home/agent/deploy/ai-agent-build`, a detached checkout
of origin/main that `jarvis-repo-refresh` (every 5 min) moves forward after
each fetch. Never point a service at `/home/agent/ai-agent-build` (the
agent's working checkout, on whatever feature branch). A merge reaches the
services within ~5 minutes; no hand deploy of config.

## Benchmarks on the 4090

Queue them with `jarvis-benchrun submit <recipe>` (`jarvis-benchrun
recipes` lists them; docs/benchmark-runner.md adds one), then end the turn.
4090 benchmarks run at 128K and 256K context, nothing smaller (small CPU or
iGPU models are the only exception). Do not stop the engine or call `jarvis-swap` yourself, and do not create a
model-driven job to babysit a benchmark.
