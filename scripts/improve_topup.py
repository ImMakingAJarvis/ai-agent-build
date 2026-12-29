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

Entries come from TWO files: the repo backlog (config/improve-backlog.md,
curated seed) and the LIVE backlog (<JARVIS_DATA_DIR>/improve/backlog.md),
which refill rounds append to directly — no PR, no merge wait. Nathan
(2026-12-12): "as long as there is no actual work" the improve loop must
repeat forever, so refills are no longer capped at one per UTC day: a new
refill is queued whenever the backlog is exhausted and no refill job is
still active. Refills also seed targets around COMPLETED projects (recently
merged PRs, done jobs, shipped epics).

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
LIVE_BACKLOG = os.path.join(DATA_DIR, "improve", "backlog.md")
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
    """Active idle improve runs, not real work that merely carries the tag."""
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
                spec = json.load(f)
                tags = spec.get("tags") or []
                if "improve" in tags and spec.get("class") == "background":
                    n += 1
        except (OSError, ValueError):
            continue
    return n


def _entries_in(path):
    out = []
    if not os.path.isfile(path):
        return out
    with open(path) as f:
        for line in f:
            m = re.match(r"^- ([a-z0-9][a-z0-9-]*): (.+)$", line.strip())
            if m:
                out.append((m.group(1), m.group(2).strip()))
    return out


def backlog_entries():
    """(slug, description) pairs: repo backlog first, then the live one;
    only well-formed lines, slugs unique across both files."""
    out, seen = [], set()
    for path in (BACKLOG, LIVE_BACKLOG):
        for slug, desc in _entries_in(path):
            if slug not in seen:
                seen.add(slug)
                out.append((slug, desc))
    return out


def active_refill_exists():
    """True while an improve-refill-* job is in an active state."""
    jobs = os.path.join(DATA_DIR, "jobs")
    if not os.path.isdir(jobs):
        return False
    for d in os.listdir(jobs):
        if not d.startswith("improve-refill-"):
            continue
        try:
            with open(os.path.join(jobs, d, "state.json")) as f:
                if json.load(f).get("status") in ACTIVE:
                    return True
        except (OSError, ValueError):
            continue
    return False


def next_refill_id():
    """improve-refill-<YYYYMMDD>-<n>; n counts existing refills of the day."""
    day = datetime.now(timezone.utc).strftime("%Y%m%d")
    jobs = os.path.join(DATA_DIR, "jobs")
    n = 0
    if os.path.isdir(jobs):
        n = len([d for d in os.listdir(jobs) if d.startswith(f"improve-refill-{day}")])
    return f"improve-refill-{day}-{n + 1}"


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
        "docs/improve-loop.md): the improve backlog ran out and the loop\n"
        "must not die. Nathan (2026-12-12): as long as there is no actual\n"
        "work, improve runs repeat forever — your job is to keep the\n"
        "target supply coming.\n\n"
        "Inspect the stack broadly (jarvis-stack-status, the dashboard\n"
        "pages at http://111.1.2.27:8080, the docs, recent failed jobs,\n"
        "`GH_TOKEN=$(ghapp-token) gh pr list --state merged --limit 30`)\n"
        "and brainstorm 5-10 NEW improvement targets. SOME OF THEM MUST BE\n"
        "ABOUT COMPLETED PROJECTS (Nathan, 2026-12-12): recently merged\n"
        "PRs, finished jobs, shipped epics — look for regressions, missing\n"
        "test coverage, stale docs/specs, deploy gaps, polish in things\n"
        "that just shipped.\n\n"
        "Append them to the LIVE backlog file\n"
        "~/.local/share/jarvis/improve/backlog.md (create it with a '#\n"
        "Improve backlog (live — appended by refill runs)' header if it is\n"
        "missing), one line each: \"- <slug>: <what to inspect and what\n"
        "better would mean>\". This file is operational data — do NOT open a\n"
        "PR for the append. Slugs are kebab-case and unique across the live\n"
        "file, the repo config/improve-backlog.md, and the job store (a\n"
        "slug with an improve-<slug> job in ANY status is taken). Same bar\n"
        "as the existing entries: concrete, bounded, one inspection target,\n"
        "closable in one round whose output is a UI PR, a proposal, or an\n"
        "honest no-op. Skip anything already covered.\n\n"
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
    if not os.path.isfile(BACKLOG) and not os.path.isfile(LIVE_BACKLOG):
        log(f"no backlog at {BACKLOG} or {LIVE_BACKLOG}; nothing to do")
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
        # Backlog exhausted: keep the loop alive — a new refill whenever
        # none is active (Nathan 2026-12-12: improve repeats forever while
        # there is no actual work; not capped at one per day any more).
        if active_refill_exists():
            log("backlog exhausted; a refill job is already active — wait")
        else:
            day = datetime.now(timezone.utc).strftime("%Y%m%d")
            mid = next_refill_id()
            if add_job(mid, f"improve: refill backlog {day}",
                       refill_prompt(mid, day)):
                added += 1
    log(f"done: {active + added} improve job(s) active")
    return 0


if __name__ == "__main__":
    sys.exit(main())