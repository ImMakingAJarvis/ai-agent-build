---
id: think-timers
name: Idle-work timers (think queue)
summary: Keeps the think queue topped up while idle and sends an 08:00 digest of overnight think notes.
group: agent
kind: timer
status: active
units: [jarvis-think-topup.service, jarvis-think-topup.timer, jarvis-think-digest.service, jarvis-think-digest.timer]
binaries: [scripts/think_topup.py, scripts/think_digest.py, scripts/install_think.sh]
ports: ["— (timers)"]
docs: [docs/idle-work.md]
depends_on:
  - to: jarvis-jobs
    why: "enqueues think jobs into the agentjob store"
  - to: discord
    why: "the morning digest"
---

## Purpose

When the queue is empty the agent does "think" work (docs/idle-work.md).
`jarvis-think-topup` (every 15 min) keeps that backlog queued;
`jarvis-think-digest` (08:00) summarises the overnight think notes for
Nathan. Added 2026-11-18. The top-up is PAUSED since 2026-12-12
(Nathan): improve runs carry the idle time; see Configuration for the
switch and how to resume.

## Interfaces

- Two systemd timers and their oneshot services.

## Configuration

- Unit files in `systemd/`; the top-up and digest run with
  `/usr/bin/python3` from the deploy checkout
  (`/home/agent/deploy/ai-agent-build`).
- Env for the top-up: `JARVIS_REPO_DIR`, `JARVIS_DATA_DIR`, `THINK_FLOOR`
  (3), `THINK_PRIORITY` (-100).
- Pause switch (Nathan, 2026-12-12): `touch
  ~/.local/share/jarvis/think-paused` or `THINK_PAUSED=1` makes the top-up
  a no-op; the timer is also disabled on the host while paused. Resume:
  remove the flag and `systemctl enable --now jarvis-think-topup.timer`.
  The 08:00 digest is unaffected.

## Data

- Think notes and backlog as described in docs/idle-work.md. The top-up
  counts active think jobs and the digest decides "since the marker"
  through `scripts/jobsdb.py` (card pgq-21) — files and db modes alike.
- The 08:00 digest DM: a done/failed head (the failed line links the queue
  dashboard), up to 8 notes as numbered markdown links to
  `http://111.1.2.27:8080/notes/ideas/<file>` (LAN address only), an
  overflow line linking `/notes`, and a "reply with the number(s)" ask.
  Titles clip at 100 chars; the message is kept under Discord's 2,000-char
  limit by dropping note lines if needed. `--dry-run` prints it without
  sending (marker untouched).

## Deploy

    scripts/install_think.sh

## Verify live

    systemctl list-timers 'jarvis-think-*' --no-pager

## Failure modes

- New on 2026-11-18; nothing recorded yet.
