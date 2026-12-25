#!/usr/bin/env python3
"""Tests for the 08:00 digest message format (scripts/think_digest.py).

    python3 scripts/test_think_digest.py

The digest DMs Nathan once a day and nothing else exercises it, so these
pin down its format contract — numbered LAN links to the dashboard's
/notes page, correct pluralisation, a reply prompt, a retired-page-free
failure line, and never more than Discord's 2,000-character limit —
without sending anything. The module reads its paths from the environment
at import time (THINK_DIGEST_STATE exists for tests), so the scratch
repo/state must be set before the import.
"""

import json
import os
import sys
import tempfile

_TMP = tempfile.mkdtemp(prefix="think-digest-test-")
os.environ["JARVIS_REPO_DIR"] = _TMP
os.environ["JARVIS_DATA_DIR"] = os.path.join(_TMP, "data")
os.environ["THINK_DIGEST_STATE"] = os.path.join(_TMP, "state", "think-digest.last")

import think_digest as td  # noqa: E402

IDEAS = os.path.join(_TMP, "notes", "ideas")
AUDITS = os.path.join(_TMP, "notes", "audits")


def _note(name, heading):
    os.makedirs(td.IDEAS, exist_ok=True)
    p = os.path.join(td.IDEAS, name)
    with open(p, "w") as f:
        f.write(f"# {heading}\n\nbody\n")
    return p


def _selection_setup():
    root = tempfile.mkdtemp(prefix="think-digest-selection-")
    saved = (td.IDEAS, td.MARKER)
    td.IDEAS = os.path.join(root, "notes", "ideas")
    td.MARKER = os.path.join(root, "state", "think-digest.last")
    os.makedirs(td.IDEAS)
    return root, saved


def _write_marker(state):
    os.makedirs(os.path.dirname(td.MARKER), exist_ok=True)
    with open(td.MARKER, "w") as f:
        json.dump(state, f)


def test_clip_title_short_unchanged():
    assert td.clip_title("a short takeaway") == "a short takeaway"


def test_clip_title_long_cut_on_word_boundary():
    long = "alpha beta gamma " * 12  # 216 chars
    c = td.clip_title(long)
    assert len(c) <= td.MAX_TITLE + 1  # +1 for the ellipsis
    assert c.endswith("…")
    assert not c[:-1].endswith(" ")


def test_clip_title_no_dangling_punctuation():
    t = "a" * 95 + " — a very long tail indeed"
    c = td.clip_title(t)
    assert c.endswith("…")
    assert not c.rstrip("…").endswith(("—", "-", ",", ":", ";"))


def test_headline_pluralisation():
    m = td.build_message([], 1, 0)
    assert "1 think job done" in m
    assert "job(s)" not in m
    m = td.build_message([], 14, 0)
    assert "14 think jobs done" in m


def test_failed_line_links_queue_dashboard_not_retired_panel():
    m = td.build_message([], 0, 3)
    assert "3 FAILED" in m
    assert "Agent Jobs" not in m  # the panel this used to name was retired
    assert f"(queue dashboard: {td.DASHBOARD}/)" in m


def test_note_lines_are_numbered_lan_links():
    p = _note("my-note.md", "My note title")
    m = td.build_message([p], 2, 0)
    assert f"1. [My note title]({td.DASHBOARD}/notes/ideas/my-note.md)" in m
    assert "localhost" not in m and "127.0.0.1" not in m


def test_ask_invites_a_numbered_reply():
    m = td.build_message([], 0, 0)
    assert "Which should become real work?" in m
    assert "Reply with the number(s)" in m


def test_heading_falls_back_to_filename():
    os.makedirs(IDEAS, exist_ok=True)
    p = os.path.join(IDEAS, "no-heading.md")
    with open(p, "w") as f:
        f.write("just a body\n")
    m = td.build_message([p], 0, 0)
    assert "[no-heading]" in m


def test_overflow_line_counts_hidden_notes():
    notes = [_note(f"n{i}.md", f"Note {i}") for i in range(10)]
    m = td.build_message(notes, 0, 0)
    assert "…and 2 more in the notes:" in m
    assert f"{td.DASHBOARD}/notes" in m
    assert m.count("](http") == td.MAX_NOTES  # overflow line is a bare URL


def test_realistic_eight_notes_stay_under_discord_limit():
    # p90-length titles (144 chars) and the longest filename in use today
    notes = [_note(f"slug-name-of-{'x' * 14}.md", "y" * 144) for _ in range(8)]
    m = td.build_message(notes, 24, 2)
    assert len(m) <= 2000, f"message is {len(m)} chars"


def test_budget_valve_drops_lines_instead_of_overflowing():
    notes = [_note(f"long-{i}.md", "word " * 60) for i in range(8)]
    old = td.MSG_BUDGET
    try:
        td.MSG_BUDGET = 400
        m = td.build_message(notes, 0, 0)
        assert len(m) <= 400, f"message is {len(m)} chars over a 400 budget"
        assert "…and 7 more in the notes:" in m  # 8 notes, 1 line kept
    finally:
        td.MSG_BUDGET = old


def test_read_marker_missing_file_falls_back_to_24h():
    now = 1_000_000.0
    saved = td.MARKER
    td.MARKER = os.path.join(_TMP, "missing-marker")
    try:
        assert td.read_marker(now) == {"epoch": now - 86400, "seen_hashes": []}
    finally:
        td.MARKER = saved


def test_legacy_epoch_marker_is_still_accepted():
    root, saved = _selection_setup()
    try:
        os.makedirs(os.path.dirname(td.MARKER))
        with open(td.MARKER, "w") as f:
            f.write("2000")
        assert td.read_marker(4000) == {"epoch": 2000.0, "seen_hashes": []}
    finally:
        td.IDEAS, td.MARKER = saved


def test_same_note_touched_again_is_not_relisted():
    root, saved = _selection_setup()
    try:
        p = _note("touched.md", "Touched note")
        os.utime(p, (3000, 3000))
        _write_marker({"epoch": 2000, "seen_hashes": [{
            "hash": td.file_hash(p), "path": p, "seen_at": 2500,
        }]})
        assert td.notes_since(td.read_marker(4000)) == []
    finally:
        td.IDEAS, td.MARKER = saved


def test_new_note_with_unseen_content_is_listed():
    root, saved = _selection_setup()
    try:
        p = _note("new.md", "New note")
        os.utime(p, (3000, 3000))
        _write_marker({"epoch": 2000, "seen_hashes": []})
        assert td.notes_since(td.read_marker(4000)) == [p]
    finally:
        td.IDEAS, td.MARKER = saved


def test_seen_entries_older_than_30_days_are_pruned():
    root, saved = _selection_setup()
    try:
        now = 4_000_000.0
        recent = {"hash": "recent", "path": "recent.md", "seen_at": now - 100}
        old = {"hash": "old", "path": "old.md",
               "seen_at": now - 31 * 86400}
        _write_marker({"epoch": now - 100, "seen_hashes": [old, recent]})
        assert td.read_marker(now)["seen_hashes"] == [recent]
    finally:
        td.IDEAS, td.MARKER = saved


def _audit(name, heading):
    os.makedirs(AUDITS, exist_ok=True)
    p = os.path.join(AUDITS, name)
    with open(p, "w") as f:
        f.write(f"# {heading}\n\nbody\n")
    return p


def test_audit_report_is_linked_but_not_numbered():
    # The audit is a deliverable, not a vote option: the ask invites a reply
    # with a number, so the report must not take one.
    p = _audit("audit-2026-12-21.md", "Weekly notes & files audit — 2026-12-21")
    m = td.build_message([], 0, 0, [p])
    url = f"{td.DASHBOARD}/notes/audits/audit-2026-12-21.md"
    assert url in m
    assert "Weekly audit:" in m
    assert "1. [" not in m  # no numbered line claims it
    assert "localhost" not in m and "127.0.0.1" not in m


def test_audit_line_survives_the_budget_valve():
    # Note lines are the droppable part; the audit is the report's only route
    # to the owner, so it stays even when every note line is dropped.
    notes = [_note(f"long-{i}.md", "word " * 60) for i in range(8)]
    p = _audit("audit-2026-12-21.md", "Weekly audit")
    old = td.MSG_BUDGET
    try:
        td.MSG_BUDGET = 400
        m = td.build_message(notes, 0, 0, [p])
        assert len(m) <= 400, f"message is {len(m)} chars over a 400 budget"
        assert "/notes/audits/audit-2026-12-21.md" in m
    finally:
        td.MSG_BUDGET = old


def test_no_audit_line_when_no_report_this_window():
    m = td.build_message([], 1, 0, [])
    assert "Weekly audit" not in m


def test_audits_since_filters_by_window():
    os.makedirs(AUDITS, exist_ok=True)
    old = _audit("audit-2026-12-14.md", "old")
    now = _audit("audit-2026-12-21.md", "new")
    # mtimes are set explicitly: both files are written inside one clock tick,
    # so without this the "old" report would look newer than the marker.
    os.utime(old, (1_000, 1_000))
    os.utime(now, (2_000, 2_000))
    assert td.audits_since(1_500) == [now]
    assert td.audits_since(2_500) == []
    # A non-audit file in the same directory is not picked up.
    other = os.path.join(AUDITS, "notes.md")
    with open(other, "w") as f:
        f.write("# not an audit\n")
    os.utime(other, (3_000, 3_000))
    assert td.audits_since(2_500) == []


def test_audits_since_missing_dir_is_empty():
    saved = td.AUDITS
    td.AUDITS = os.path.join(_TMP, "no-such-dir")
    try:
        assert td.audits_since(0) == []
    finally:
        td.AUDITS = saved


def main():
    fns = [v for k, v in sorted(globals().items()) if k.startswith("test_")]
    failed = 0
    for fn in fns:
        try:
            fn()
            print(f"ok   {fn.__name__}")
        except Exception as e:  # noqa: BLE001 - report and continue
            failed += 1
            print(f"FAIL {fn.__name__}: {e!r}")
    print(f"\n{len(fns) - failed}/{len(fns)} passed")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())