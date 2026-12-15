#!/usr/bin/env python3
"""think_digest — the morning report on overnight think work.

Runs daily at 08:00 (jarvis-think-digest.timer, Persistent=). Collects the
think notes written since the last digest (notes/ideas/*.md newer than the
marker) plus the count of think jobs that finished or failed in the window,
and DMs Nathan one short message. With nothing new it says nothing — an
idle night is not an event.

The message lists up to MAX_NOTES notes as numbered links to the dashboard's
/notes page (LAN address only — never localhost), ends with a reply prompt
("Reply with the number(s) …") and stays under Discord's 2,000-character
limit: titles are clipped to MAX_TITLE and, if the message still exceeds
MSG_BUDGET, note lines are dropped from the end. `--dry-run` prints the
message instead of DMing it (the marker is not moved).

The marker is ~/.local/state/jarvis/think-digest.last (epoch seconds); a
missing marker means "since 24 h ago". Env: JARVIS_REPO_DIR (where
notes/ideas/ lives), JARVIS_DATA_DIR (job store), THINK_DIGEST_STATE
(marker path, for tests).
"""

import glob
import os
import subprocess
import sys
import time

# jobsdb — the one read path for the agent job queue (scripts/jobsdb.py,
# card jobsdb-python-reader). The digest used to walk <dataDir>/jobs
# itself; now it reads through jobsdb so a backend mode switch needs no
# edit here.
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import jobsdb  # noqa: E402

REPO = os.environ.get("JARVIS_REPO_DIR", "/home/agent/ai-agent-build")
IDEAS = os.path.join(REPO, "notes", "ideas")
DATA_DIR = os.environ.get("JARVIS_DATA_DIR",
                          os.path.expanduser("~/.local/share/jarvis"))
MARKER = os.environ.get("THINK_DIGEST_STATE",
                        os.path.expanduser("~/.local/state/jarvis/think-digest.last"))
# User-visible links use the box's LAN address, never localhost (standing rule).
DASHBOARD = "http://111.1.2.27:8080"
MAX_NOTES = 8
MAX_TITLE = 100    # clip each note title so the links fit Discord's limit
MSG_BUDGET = 1900  # Discord hard-rejects > 2,000 chars; keep a margin


def read_marker(now):
    try:
        with open(MARKER) as f:
            return float(f.read().strip())
    except (OSError, ValueError):
        return now - 86400


def notes_since(marker):
    out = []
    if not os.path.isdir(IDEAS):
        return out
    for f in sorted(glob.glob(os.path.join(IDEAS, "*.md"))):
        try:
            if os.path.getmtime(f) > marker:
                out.append(f)
        except OSError:
            continue
    return out


def first_heading(path):
    try:
        with open(path) as f:
            for line in f:
                if line.startswith("# "):
                    return line[2:].strip()
    except OSError:
        pass
    return ""


def _rfc3339_to_epoch(s):
    """An RFC3339 timestamp (jobsdb's updated_at) as an epoch float;
    None when it is empty or unparseable."""
    if not s:
        return None
    try:
        from datetime import datetime
        return datetime.fromisoformat(s.replace("Z", "+00:00")).timestamp()
    except ValueError:
        return None


def think_results_since(marker):
    """(done, failed) counts for think- jobs whose state changed after marker."""
    done = failed = 0
    # jobsdb raises on a missing store; the original walk treated "no
    # store yet" as "no results", so guard on the store's existence.
    if not os.path.isdir(os.path.join(DATA_DIR, "jobs")):
        return done, failed
    try:
        rows = jobsdb.list_jobs()
    except jobsdb.JobsDBError:
        return done, failed
    for row in rows:
        if not row["id"].startswith("think-"):
            continue
        ts = _rfc3339_to_epoch(row["updated_at"])
        if ts is None or ts <= marker:
            continue
        st = row["status"]
        if st == "done":
            done += 1
        elif st == "failed":
            failed += 1
    return done, failed


def clip_title(title, limit=MAX_TITLE):
    """Shorten a note heading to `limit` chars, cutting on a word boundary."""
    if len(title) <= limit:
        return title
    cut = title[:limit]
    sp = cut.rfind(" ")
    if sp > limit // 2:
        cut = cut[:sp]
    return cut.rstrip(" —-,;:") + "…"


def build_message(notes, done, failed):
    """Render the digest DM: head, numbered note links, overflow, ask.

    `notes` are paths (already filtered to the window, sorted). Never
    returns a message over MSG_BUDGET: if the rendered text is still too
    long, note lines are dropped from the end (counted as hidden).
    """
    head = f"Overnight thinking: {done} think job" + ("s" if done != 1 else "") + " done"
    if failed:
        head += f", {failed} FAILED (queue dashboard: {DASHBOARD}/)"
    lines = []
    for i, f in enumerate(notes[:MAX_NOTES], 1):
        title = first_heading(f) or os.path.basename(f)[:-3]
        url = f"{DASHBOARD}/notes/ideas/{os.path.basename(f)}"
        lines.append(f"{i}. [{clip_title(title)}]({url})")
    ask = ('Which should become real work? Reply with the number(s), '
           'e.g. "1, 4" — or "none".')
    while True:
        hidden = len(notes) - len(lines)
        msg = head
        if lines:
            msg += "\n" + "\n".join(lines)
        if hidden > 0:
            msg += f"\n…and {hidden} more in the notes: {DASHBOARD}/notes"
        msg += "\n" + ask
        if len(msg) <= MSG_BUDGET or not lines:
            return msg
        lines.pop()


def main():
    dry = "--dry-run" in sys.argv[1:]
    now = time.time()
    marker = read_marker(now)
    notes = notes_since(marker)
    done, failed = think_results_since(marker)
    if not notes and not done and not failed:
        print("think-digest: nothing new; no message", flush=True)
        return 0

    msg = build_message(notes, done, failed)
    if dry:
        print(msg, flush=True)
        return 0

    r = subprocess.run(["jarvis-discord", "notify", msg],
                       capture_output=True, text=True)
    if r.returncode != 0:
        print(f"think-digest: notify failed: {r.stderr.strip()}", file=sys.stderr,
              flush=True)
        return 1
    os.makedirs(os.path.dirname(MARKER), exist_ok=True)
    with open(MARKER, "w") as f:
        f.write(str(now))
    print(f"think-digest: sent ({len(notes)} notes, {done} done, {failed} failed)",
          flush=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
