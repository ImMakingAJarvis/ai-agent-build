#!/usr/bin/env python3
"""improve_topup — keep the improve queue topped up (docs/improve-loop.md).

The improve loop: when the real job queue drains (nights, quiet days), the
agent inspects the system and the UIs and makes them better — bounded UI
fixes ship as PRs, system improvements become proposals for Nathan's
approval (jarvis-improve), and thinking work (docs/idle-work.md, priority
-100) is the fallback underneath for when improve runs find nothing.

This top-up keeps FLOOR improve jobs (tag `improve`, class background,
priority -50 — above every think job, below every real job) ready, sourced
from config/improve-backlog.md.

Dedupe is the job store itself: a backlog entry becomes job id
`improve-<slug>`, and the store refuses (idempotently) to add a job whose id
already exists in ANY status — a done improve run's id keeps its slot, so a
target is never re-queued by the top-up alone.

When the backlog runs out, one refill job per UTC day inspects the stack
broadly and appends new targets (the self-replenishing part of the loop).

Env: JARVIS_REPO_DIR (repo with config/improve-backlog.md), JARVIS_DATA_DIR
(job store; default ~/.local/share/jarvis), IMPROVE_FLOOR (default 2),
IMPROVE_PRIORITY (default -50).

Runs as a oneshot from the jarvis-improve-topup timer (15 min). A missing
backlog or store is a logged no-op, never a failed unit.
"""

import json
import os
import re
import subprocess
import sys
from datetime import datetime, timezone

REPO = os.environ.get("JARVIS_REPO_DIR", "/home/agent/ai-agent-build")
BACKLOG = os.path.join(REPO, "config", "improve-backlog.md")
DATA_DIR = os.environ.get("JARVIS_DATA_DIR",
                          os.path.expanduser("~/.local/share/jarvis"))
FLOOR = int(os.environ.get("IMPROVE_FLOOR", "2"))
PRIORITY = int(os.environ.get("IMPROVE_PRIORITY", "-50"))
ACTIVE = ("ready", "claimed", "running", "waiting")


def log(msg):
    print(f"improve-topup: {msg}", flush=True)


def job_dir(jid):
    return os.path.join(DATA_DIR, "jobs", jid)


def job_exists(jid):
    return os.path.isdir(job_dir(jid))


def count_active_improve():
    """Improve-tagged jobs in an active state (the queue's improve depth)."""
    n = 0
    jobs = os.path.join(DATA_DIR, "jobs")
    if not os.path.isdir(jobs):
        return n
    for d in os.listdir(jobs):
        sj = os.path.join(jobs, d, "state.json")
        jj = os.path.join(jobs, d, "job.json")
        try:
            with open(sj) as f:
                if json.load(f).get("status") not in ACTIVE:
                    continue
            with open(jj) as f:
                if "improve" in (json.load(f).get("tags") or []):
                    n += 1
        except (OSError, ValueError):
            continue
    return n


def backlog_entries():
    """(slug, description) pairs, file order; only well-formed lines."""
    out = []
    if not os.path.isfile(BACKLOG):
        return out
    with open(BACKLOG) as f:
        for line in f:
            m = re.match(r"^- ([a-z0-9][a-z0-9-]*): (.+)$", line.strip())
            if m:
                out.append((m.group(1), m.group(2).strip()))
    return out


def improve_prompt(slug, desc, jid):
    return (
        f"This is an IMPROVE job (idle-time improvement run —\n"
        f"docs/improve-loop.md): the real queue was empty, so instead of\n"
        f"thinking about random stuff you inspect the system and the UIs\n"
        f"and make them better. One target this round.\n\n"
        f"Target: {desc}\n"
        f"(backlog slug: {slug})\n\n"
        f"Rules:\n"
        f"1. Inspect the target LIVE first — fetch the pages from the LAN\n"
        f"   address (http://111.1.2.27:8080/...), read the code that\n"
        f"   renders them, check journalctl/logs for errors. Evidence\n"
        f"   before opinions; no localhost links in anything user-visible.\n"
        f"2. UI improvement (dashboard pages, layout, copy, navigation,\n"
        f"   raw UTC times, broken links; bounded and low-risk): APPLY it.\n"
        f"   Branch, implement, go build/vet/test green (or the service's\n"
        f"   own gate), push, open the PR, gh-pr-wait exit 0, then\n"
        f"   jarvis-discord notify --item none \"<PR link + one line>\".\n"
        f"3. System improvement (services, config, env, deps, deploy,\n"
        f"   queue behaviour, security): do NOT implement it. Post a\n"
        f"   proposal for Nathan's approval:\n"
        f"   jarvis-improve add --title \"...\" --area <area> --why \"...\"\n"
        f"       --proposal \"<what to change and how, concretely>\"\n"
        f"   An approval auto-schedules the planning job — that is the\n"
        f"   designed path, do not queue system work yourself.\n"
        f"4. Nothing concrete found? The target is already good, or the\n"
        f"   findings are speculative: finish with code 0 and a one-line\n"
        f"   note. Do NOT invent work; a fast no-op is a successful round.\n"
        f"5. Hard rules: never stop/restart the brain container, never\n"
        f"   touch secrets, never change live service config from this\n"
        f"   run, max one PR, never commit notes/** into a PR.\n"
        f"6. Write the conversation note, then: jarvis-jobs finish {jid} 0\n"
    )


def refill_prompt(jid, day):
    return (
        "This is an IMPROVE job (idle-time improvement run —\n"
        "docs/improve-loop.md): the improve backlog\n"
        "(config/improve-backlog.md) ran out and the loop must not die.\n\n"
        "Inspect the stack broadly (jarvis-stack-status, the dashboard\n"
        "pages at http://111.1.2.27:8080, the docs, recent failed jobs)\n"
        "and brainstorm 5-10 NEW improvement targets. Append them to\n"
        "config/improve-backlog.md under the existing '## Entries'\n"
        "section, one line each: \"- <slug>: <what to inspect and what\n"
        "better would mean>\". Slugs are kebab-case and unique across the\n"
        "whole file (a slug that already has an improve-<slug> job in the\n"
        "store is taken). Same bar as the existing entries: concrete,\n"
        "bounded, one inspection target, closable in one round whose\n"
        "output is a UI PR, a proposal, or an honest no-op. Skip anything\n"
        "already covered by an existing entry.\n\n"
        "If the inspection itself surfaced an improvement worth Nathan's\n"
        "decision, post it as a proposal (jarvis-improve add) instead of\n"
        "only as a backlog line.\n\n"
        f"Then write notes/ideas/improve-refill-{day}.md (the themes you\n"
        "considered and why you picked what you picked), jarvis-notes add\n"
        f"done \"improve refill {day}: appended N new backlog entries\", the\n"
        "conversation note, and: jarvis-jobs finish " + jid + " 0\n"
    )


def add_job(jid, title, prompt):
    r = subprocess.run(
        ["jarvis-jobs", "add",
         "-id", jid, "-title", title, "-instructions", prompt,
         "-class", "background", "-priority", str(PRIORITY),
         "-tags", "improve", "-driver", "local", "-effort", "medium",
         "-source", "improve"],
        capture_output=True, text=True)
    if r.returncode != 0:
        log(f"add {jid} failed: {r.stderr.strip() or r.stdout.strip()}")
        return False
    log(f"queued {jid}")
    return True


def main():
    if not os.path.isdir(DATA_DIR):
        log(f"no job store at {DATA_DIR}; nothing to do")
        return 0
    active = count_active_improve()
    if active >= FLOOR:
        log(f"{active} improve job(s) active (floor {FLOOR}); nothing to do")
        return 0
    if not os.path.isfile(BACKLOG):
        log(f"no backlog at {BACKLOG} (not merged yet?); nothing to do")
        return 0
    want = FLOOR - active
    entries = [e for e in backlog_entries()
               if not job_exists(f"improve-{e[0]}")]
    added = 0
    for slug, desc in entries[:want]:
        if add_job(f"improve-{slug}", f"improve: {slug}",
                   improve_prompt(slug, desc, f"improve-{slug}")):
            added += 1
    if added < want and not entries:
        # Backlog exhausted: one refill inspection per UTC day.
        day = datetime.now(timezone.utc).strftime("%Y%m%d")
        mid = f"improve-refill-{day}"
        if not job_exists(mid):
            if add_job(mid, f"improve: refill backlog {day}",
                       refill_prompt(mid, day)):
                added += 1
    log(f"done: {active + added} improve job(s) active")
    return 0


if __name__ == "__main__":
    sys.exit(main())