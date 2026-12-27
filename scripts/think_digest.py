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

Weekly audit reports (notes/audits/audit-*.md) written in the same window are
appended after the note links, unnumbered — the report is a deliverable, not a
vote option, and before this the only channel it had was the audit round's own
end-of-round notify, which gets lost.

The marker is ~/.local/state/jarvis/think-digest.last. It is JSON with an
``epoch`` and ``seen_hashes`` entries (content hash, path, and seen time);
legacy epoch-only markers are still accepted. A missing marker means "since
24 h ago". Idea notes are selected in the epoch window only when their
SHA-256 has not already been digested, so touching a note does not re-send
it. Seen entries are kept for 30 days. Env: JARVIS_REPO_DIR (where
notes/ideas/ and notes/audits/ live), JARVIS_DATA_DIR (job store),
THINK_DIGEST_STATE (marker path, for tests).
"""

import glob
import hashlib
import json
import os
import subprocess
import sys
import time

REPO = os.environ.get("JARVIS_REPO_DIR", "/home/agent/ai-agent-build")
IDEAS = os.path.join(REPO, "notes", "ideas")
# The weekly audit's report. It is a deliverable like a think note but it
# lives under its own directory, so nothing picked it up: /notes lists it and
# the audit's own end-of-round Discord notify is the only channel it ever had.
# The digest is the one message Nathan reliably reads, so a new report is
# announced here too.
AUDITS = os.path.join(REPO, "notes", "audits")
DATA_DIR = os.environ.get("JARVIS_DATA_DIR",
                          os.path.expanduser("~/.local/share/jarvis"))
MARKER = os.environ.get("THINK_DIGEST_STATE",
                        os.path.expanduser("~/.local/state/jarvis/think-digest.last"))
# User-visible links use the box's LAN address, never localhost (standing rule).
DASHBOARD = "http://111.1.2.27:8080"
MAX_NOTES = 8
MAX_TITLE = 100    # clip each note title so the links fit Discord's limit
MSG_BUDGET = 1900  # Discord hard-rejects > 2,000 chars; keep a margin
SEEN_RETENTION = 30 * 86400  # keep deduplication state for about a month


def file_hash(path):
    """Return the SHA-256 of a note's contents."""
    digest = hashlib.sha256()
    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _prune_seen(entries, now):
    """Keep valid seen entries from the retention window."""
    cutoff = now - SEEN_RETENTION
    kept = []
    for entry in entries:
        if not isinstance(entry, dict):
            continue
        digest = entry.get("hash")
        if not isinstance(digest, str):
            continue
        try:
            seen_at = float(entry["seen_at"])
        except (KeyError, TypeError, ValueError):
            continue
        if seen_at < cutoff:
            continue
        kept.append({"hash": digest, "path": entry.get("path", ""),
                     "seen_at": seen_at})
    return kept


def read_marker(now):
    """Read JSON marker state, accepting the old epoch-only format."""
    try:
        with open(MARKER) as f:
            raw = f.read().strip()
        try:
            state = json.loads(raw)
        except json.JSONDecodeError:
            state = None
        if isinstance(state, dict):
            epoch = float(state.get("epoch", now - 86400))
            entries = state.get("seen_hashes", [])
            if not isinstance(entries, list):
                entries = []
            return {"epoch": epoch,
                    "seen_hashes": _prune_seen(entries, now)}
        # A legacy marker contains only the epoch as a plain number.
        return {"epoch": float(raw), "seen_hashes": []}
    except (OSError, ValueError, TypeError):
        return {"epoch": now - 86400, "seen_hashes": []}


def notes_since(marker):
    """Select notes in the epoch window whose content was not seen before."""
    if isinstance(marker, dict):
        epoch = marker.get("epoch", 0)
        seen = {entry["hash"] for entry in marker.get("seen_hashes", [])
                if isinstance(entry, dict) and isinstance(entry.get("hash"), str)}
    else:
        # Keep the old helper usable by callers with a plain epoch.
        epoch = marker
        seen = set()
    out = []
    if not os.path.isdir(IDEAS):
        return out
    for f in sorted(glob.glob(os.path.join(IDEAS, "*.md"))):
        try:
            if os.path.getmtime(f) <= epoch:
                continue
            digest = file_hash(f)
        except OSError:
            continue
        if digest not in seen:
            out.append(f)
    return out


def record_seen(marker, notes, now):
    """Record hashes for notes sent, and prune old seen entries."""
    by_hash = {entry["hash"]: entry
               for entry in marker.get("seen_hashes", [])
               if isinstance(entry, dict) and isinstance(entry.get("hash"), str)}
    for f in notes:
        try:
            digest = file_hash(f)
        except OSError:
            continue
        by_hash[digest] = {"hash": digest, "path": f, "seen_at": now}
    marker["seen_hashes"] = _prune_seen(list(by_hash.values()), now)


def write_marker(marker):
    os.makedirs(os.path.dirname(MARKER) or ".", exist_ok=True)
    with open(MARKER, "w") as f:
        json.dump(marker, f, sort_keys=True)


def audits_since(marker):
    """Weekly audit reports written since marker (newest last).

    Separate from notes_since because the reports live in notes/audits/ and
    are linked from a different path on the dashboard.
    """
    out = []
    if not os.path.isdir(AUDITS):
        return out
    for f in sorted(glob.glob(os.path.join(AUDITS, "audit-*.md"))):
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


def think_results_since(marker):
    """(done, failed) counts for think- jobs whose state.json changed after marker."""
    done = failed = 0
    jobs = os.path.join(DATA_DIR, "jobs")
    if not os.path.isdir(jobs):
        return done, failed
    for d in os.listdir(jobs):
        if not d.startswith("think-"):
            continue
        sj = os.path.join(jobs, d, "state.json")
        try:
            if os.path.getmtime(sj) <= marker:
                continue
            with open(sj) as f:
                st = json.load(f).get("status")
            if st == "done":
                done += 1
            elif st == "failed":
                failed += 1
        except (OSError, ValueError):
            continue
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


def build_message(notes, done, failed, audits=()):
    """Render the digest DM: head, numbered note links, audit, overflow, ask.

    `notes` are think-note paths (already filtered to the window, sorted);
    `audits` are weekly audit report paths, rendered after the note links so
    the audit never displaces a numbered vote option. Never returns a message
    over MSG_BUDGET: if the rendered text is still too long, note lines are
    dropped from the end (counted as hidden) — the audit line is kept, since
    it is the only route the weekly report has to the owner.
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
        msg += audit_block(audits)
        msg += "\n" + ask
        if len(msg) <= MSG_BUDGET or not lines:
            return msg
        lines.pop()


def audit_block(audits):
    """The weekly-audit line(s), or "" when there are none this window.

    Kept out of the numbered list on purpose: the ask invites a reply with a
    number, and an audit report is not a vote option.
    """
    if not audits:
        return ""
    out = []
    for f in audits:
        title = first_heading(f) or os.path.basename(f)[:-3]
        out.append(f"\nWeekly audit: [{clip_title(title)}]"
                   f"({DASHBOARD}/notes/audits/{os.path.basename(f)})")
    return "".join(out)


def main():
    dry = "--dry-run" in sys.argv[1:]
    now = time.time()
    marker = read_marker(now)
    epoch = marker["epoch"]
    notes = notes_since(marker)
    audits = audits_since(epoch)
    done, failed = think_results_since(epoch)
    if not notes and not audits and not done and not failed:
        print("think-digest: nothing new; no message", flush=True)
        return 0

    msg = build_message(notes, done, failed, audits)
    if dry:
        print(msg, flush=True)
        return 0

    r = subprocess.run(["jarvis-discord", "notify", msg],
                       capture_output=True, text=True)
    if r.returncode != 0:
        print(f"think-digest: notify failed: {r.stderr.strip()}", file=sys.stderr,
              flush=True)
        return 1
    marker["epoch"] = now
    record_seen(marker, notes, now)
    write_marker(marker)
    print(f"think-digest: sent ({len(notes)} notes, {len(audits)} audits, "
          f"{done} done, {failed} failed)",
          flush=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
