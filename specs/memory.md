---
id: memory
name: Memory service (vector graph)
summary: Local vector search over job specs, transcripts, the queue, repo docs, notes and kanban comments.
group: memory
kind: container
status: active
compose: [memory]
units: [jarvis-memory.service]
binaries: [scripts/memory_service.py, scripts/install_memory.sh, scripts/download_memory_model.sh]
ports: ["8101 (127.0.0.1; compose name memory)"]
health: http://memory:8101/health
docs: [docs/agent-notes.md, docs/agent-claude.md]
assumes: [users]
depends_on: []
---

## Purpose

SQLite + all-MiniLM-L6-v2 (ONNX) embeddings over everything the agent
produces. The agent searches it before grepping ("what did we do about
X"); chat and voice use it for context; `jarvis-notes add` pushes notes in
immediately. Discord conversation entries are indexed separately as
owner-scoped `chat` documents so prior chat is searchable without exposing
one user's turns to another.

Two processes write this one database: this service (a note push, a
`/reindex` call) and the `memory-reindex` container's 15-minute pass.
They share the file on purpose — a note must be searchable in seconds,
not after the next reindex — so the write path is built to wait out the
other writer rather than to avoid it.

## Interfaces

- `POST /search {query, k, source?, owner?}`, `POST /index`, `GET /stats`,
  `GET /health`. `source=chat` selects Discord conversation entries;
  `owner` (mu-5, docs/multi-user.md §6) scopes the results:
  a chunk is returned only when `meta.owner` is that user (a chunk without
  `meta.owner` reads as `nathan`) or it is a `repo-doc`, which everyone
  sees. Absent/empty `owner` searches unscoped. Job chunks carry the
  owner because the indexer stores the whole job spec as `meta`.
- `POST /index`, `/reindex` and `/purge` answer **503** (not 500) when the
  write lock stays with the other writer past every retry; the body names
  the lock, so the caller can push again.
- CLI: `python3 scripts/memory_service.py --search "..." | --stats | --reindex`.

## Configuration

- `MEMORY_HOST`, `MEMORY_PORT`. Code from `/opt/jarvis-memory` (ro).
- `JARVIS_CHAT_NOTES_DIR` — directory containing `discord-*.md` logs; compose
  sets it to the read-only `notes/conversations` mount in both memory
  containers. `JARVIS_REPO_DIR` remains the repo-doc root.
- Write-path constants live at the top of the script, not in the env:
  `BUSY_TIMEOUT_MS` (15 s — how long sqlite waits for the lock),
  `WRITE_RETRIES` / `RETRY_BACKOFF_S` (the retry ladder on top of that).
- `systemd/jarvis-memory.service` is the legacy host unit (disabled).

## Data

- `~/.local/share/jarvis/memory/memory.db` (+ `-wal`, `-shm`, WAL mode)
  and the ONNX model. One bind-mounted copy, written by both containers.
- Discord logs are read from the read-only `notes/conversations` mount and
  stored as `chat` docs with stable `discord-<date>.md#<entry>` paths and
  `meta.owner`/`meta.role`. They are skipped by the unscoped `repo-doc`
  indexer to prevent cross-user disclosure.
- **Write path** (`MemoryStore`): every connection sets
  `busy_timeout`/`journal_mode=WAL`/`synchronous=NORMAL`; every write runs
  under one in-process lock, is retried with backoff on
  `OperationalError: database is locked` (rolling back first, and taking a
  fresh connection after the first miss so a handle left stuck by another
  process's write session heals itself). Chunk embeddings are computed
  **before** the transaction opens — embedding inside it held the write
  lock for seconds per doc.
- The service keeps every chunk embedding in a numpy cache in RAM
  (`_vec_cache`, ~1.2 GB RSS at 412 k chunks) and drops it on every write,
  so the next `/search` re-reads the whole database. That is the process's
  CPU after a burst of writes; it is not a stuck thread.

## Deploy

Copy `scripts/memory_service.py` from main to `/opt/jarvis-memory`, update
`DEPLOYED_FROM`, then recreate both services so the chat notes mount and
environment take effect (a plain restart keeps the old container config):

    docker compose build memory && docker compose up -d memory memory-reindex

**Do not run `scripts/install_memory.sh`** — it enables the legacy host
units, which would fight the containers for :8101.

## Verify live

    curl -s 127.0.0.1:8101/health
    curl -s -X POST 127.0.0.1:8101/search -H 'Content-Type: application/json' -d '{"query":"wake word latency","k":3}' | head -c 300
    # write path (2026-12-13): must be 200, not 500
    curl -s -X POST 127.0.0.1:8101/index -H 'Content-Type: application/json' \
      -d '{"source":"repo-doc","path":"notes/agent/probe.md","title":"probe.md","text":"probe","meta":{}}'
    jarvis-notes add system "probe"        # -> "graph: indexed N chunk(s)"
    python3 scripts/test_memory_service_lock.py   # write-path tests, no model needed
    docker exec jarvis-memory python3 -c 'import urllib.request; print(urllib.request.urlopen("http://memory:8101/stats").read().decode())'

After a reindex, `by_source` must include `chat`; a `POST /search` with
`source="chat"` and an owner returns only that owner's Discord entries.

## Failure modes

- Ran from a script that existed only on a branch; a restart would have
  crash-looped it (2026-10-26).
- Reindex prune compared the DB with itself, so stale docs were never
  dropped (fixed 2026-11-12, PR #247).
- **`POST /index` 500 "database is locked"** (2026-12-13): no busy
  timeout, no retry, and embeddings inside the write transaction, so a
  note push collided with the reindexer and every push 500'd while
  `/search` and `/stats` stayed healthy. Notes survived on disk and only
  reached the graph at the next reindex. Fixed by the write path above;
  `scripts/test_memory_service_lock.py` reproduces the old failures.
- A long-lived connection can keep reporting "database is locked" after
  another process's write session ends badly — a new connection writes
  fine. The retry ladder takes a fresh connection for exactly this.
- A missing `JARVIS_CHAT_NOTES_DIR` mount makes `index_chat` return zero;
  the reindex prune must not treat that as permission to delete existing
  chat docs. Recreate both memory containers with the mount before judging
  the source empty.
- Discord logs over the 16 MB chat cap are skipped and logged; they are not
  silently indexed as unscoped repo docs. Increase the cap or rotate the
  log rather than exposing the whole file to every user.
