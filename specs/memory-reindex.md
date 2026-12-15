---
id: memory-reindex
name: Memory reindexer
summary: Re-scans every memory source every 15 minutes.
group: memory
kind: container
status: active
compose: [memory-reindex]
units: [jarvis-memory-reindex.service, jarvis-memory-reindex.timer]
ports: ["— (loop)"]
docs: [docs/agent-notes.md]
depends_on:
  - to: memory
    why: "writes the same memory.db"
---

## Purpose

A shell loop in the memory image: wait 3 minutes after start, then run
`memory_service.py --reindex` every 15 minutes. Replaced the
`jarvis-memory-reindex.timer` host unit (now legacy, disabled). The
reindex pass reads jobs through `scripts/jobsdb.py` (card pgq-21) — the
same deploy point and image as the memory service, so a jobsdb change
ships with both.

## Interfaces

- None; it only writes the database.

## Configuration

- Same image and mounts as `memory`.

## Data

- `~/.local/share/jarvis/memory/memory.db`, shared with the `memory` API
  container. The two are concurrent writers; each waits for the other
  (`busy_timeout` + retry in `MemoryStore._write`, specs/memory.md), so a
  pass overlapping a `jarvis-notes add` push neither fails nor drops docs.

## Deploy

    docker compose up -d memory-reindex

## Verify live

    curl -s 127.0.0.1:8101/stats      # last reindex time moves every 15 min

## Failure modes

- The repo walk must skip `.worktrees`, and a zero-file pass must never
  prune (fixed 2026-11-12).
