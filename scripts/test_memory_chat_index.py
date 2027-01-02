#!/usr/bin/env python3
"""Tests for owner-scoped Discord conversation indexing (no model needed)."""

from __future__ import annotations

import os
import sys
import tempfile

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import memory_service as ms  # noqa: E402


class RecordingStore:
    def __init__(self):
        self.docs = []
        self.indexed_paths = set()

    def upsert_doc(self, source, path, title, text, meta, embedder):
        self.indexed_paths.add((source, path))
        self.docs.append((source, path, title, text, meta))
        return 1


def test_chat_entries_keep_roles_and_owners() -> None:
    text = """[2026-12-31 00:00:00] Nathan: hello

[2026-12-31 00:00:00] Jarvis:
Hi

[2026-12-31 00:01:00] [user:alice]: question

[2026-12-31 00:01:00] Jarvis:
answer

[2026-12-31 00:02:00] Audit (chat): !status
"""
    entries = ms.chat_entries(text)
    assert len(entries) == 4, entries
    assert [e["role"] for e in entries] == ["user", "assistant", "user", "assistant"]
    assert [e["owner"] for e in entries] == ["nathan", "nathan", "alice", "alice"]
    assert entries[2]["text"] == "question", entries


def test_tagged_member_entries_are_indexed() -> None:
    text = """[2026-12-31 00:00:00] user:alice: question

[2026-12-31 00:00:00] Jarvis[user:alice]:
answer

[2026-12-31 00:01:00] Audit(user:alice): !status
"""
    entries = ms.chat_entries(text)
    assert len(entries) == 2, entries
    assert [e["owner"] for e in entries] == ["alice", "alice"]
    assert [e["role"] for e in entries] == ["user", "assistant"]


def test_interleaved_reply_stays_with_nathan() -> None:
    text = """[2026-12-31 00:00:00] Nathan: private question

[2026-12-31 00:00:02] user:alice: hi

[2026-12-31 00:00:05] Jarvis:
private answer

[2026-12-31 00:00:06] Jarvis[user:alice]:
hello
"""
    assert [e["owner"] for e in ms.chat_entries(text)] == ["nathan", "alice", "nathan", "alice"]


def test_index_chat_writes_stable_owner_scoped_docs() -> None:
    with tempfile.TemporaryDirectory() as d:
        with open(os.path.join(d, "discord-2026-12-31.md"), "w", encoding="utf-8") as f:
            f.write("""[2026-12-31 00:00:00] Nathan: hello

[2026-12-31 00:00:00] Jarvis:
Hi

[2026-12-31 00:01:00] user:alice: question

[2026-12-31 00:01:00] Jarvis:
answer
""")
        with open(os.path.join(d, "agent-2026-12-31.md"), "w", encoding="utf-8") as f:
            f.write("not a Discord log")
        store = RecordingStore()
        assert ms.index_chat(store, object(), directory=d) == 4
        assert [doc[1] for doc in store.docs] == [
            "discord-2026-12-31.md#1", "discord-2026-12-31.md#2",
            "discord-2026-12-31.md#3", "discord-2026-12-31.md#4",
        ]
        assert [doc[4]["owner"] for doc in store.docs] == ["nathan", "nathan", "alice", "alice"]
        assert all(doc[0] == "chat" for doc in store.docs)


def test_repo_docs_do_not_duplicate_discord_logs() -> None:
    with tempfile.TemporaryDirectory() as d:
        os.makedirs(os.path.join(d, "notes", "conversations"))
        os.makedirs(os.path.join(d, "notes", "agent"))
        with open(os.path.join(d, "notes", "conversations", "discord-2026-12-31.md"), "w") as f:
            f.write("[2026-12-31 00:00:00] Nathan: hello\n")
        with open(os.path.join(d, "notes", "agent", "done.md"), "w") as f:
            f.write("shipped something")
        old_repo = ms.REPO_DIR
        ms.REPO_DIR = d
        try:
            store = RecordingStore()
            ms.index_repo_docs(store, object())
        finally:
            ms.REPO_DIR = old_repo
        assert [doc[1] for doc in store.docs] == ["notes/agent/done.md"], store.docs


test_chat_entries_keep_roles_and_owners()
test_tagged_member_entries_are_indexed()
test_interleaved_reply_stays_with_nathan()
test_index_chat_writes_stable_owner_scoped_docs()
test_repo_docs_do_not_duplicate_discord_logs()
print("memory chat index tests passed")
