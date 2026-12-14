#!/usr/bin/env python3
"""Write-path tests for the memory service (2026-12-13, POST /index 500s).

The service shares one SQLite file with the memory-reindex container, and the
write path had no busy timeout, no retry and no in-process serialisation, so
any collision answered 500 "database is locked". These tests run against a
throwaway database and a fake embedder — no model, no real data:

  1. embedding happens outside the write transaction (a second connection can
     take the write lock while the embedder runs)
  2. a write that collides with another writer waits and lands
  3. a collision longer than sqlite's own busy wait is retried, not raised
  4. concurrent writers in this process all land

Run: python3 scripts/test_memory_service_lock.py
"""

from __future__ import annotations

import os
import sqlite3
import sys
import tempfile
import threading
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import memory_service as ms  # noqa: E402


class FakeEmbedder:
    """Deterministic vectors; optionally probes the db while embedding."""

    dim = 8

    def __init__(self, probe: sqlite3.Connection | None = None):
        self.probe = probe
        self.inside_write_txn: list[bool] = []

    def embed(self, texts):
        import numpy as np

        if self.probe is not None:
            # If a write transaction were open here, this would raise
            # "database is locked" — which is exactly the old behaviour.
            try:
                self.probe.execute("BEGIN IMMEDIATE")
                self.probe.execute("ROLLBACK")
                self.inside_write_txn.append(False)
            except sqlite3.OperationalError:
                self.inside_write_txn.append(True)
        return np.tile(np.arange(self.dim, dtype=np.float32), (len(texts), 1))


def make_store(path: str) -> ms.MemoryStore:
    return ms.MemoryStore(path)


def test_embedding_is_outside_the_write_transaction() -> None:
    with tempfile.TemporaryDirectory() as d:
        db = os.path.join(d, "memory.db")
        store = make_store(db)
        blocker = sqlite3.connect(db, timeout=1)
        probe = FakeEmbedder(probe=sqlite3.connect(db, timeout=1, check_same_thread=False))
        n = store.upsert_doc("repo-doc", "a.md", "a", "hello world", {}, probe)
        assert n > 0, f"expected chunks indexed, got {n}"
        assert probe.inside_write_txn == [False], (
            "embedder ran inside a write transaction: "
            f"{probe.inside_write_txn}"
        )
        blocker.close()


def test_write_waits_out_the_other_writer() -> None:
    with tempfile.TemporaryDirectory() as d:
        db = os.path.join(d, "memory.db")
        store = make_store(db)
        holder = sqlite3.connect(db, timeout=1, check_same_thread=False)
        holder.execute("BEGIN IMMEDIATE")

        def release():
            time.sleep(1.0)
            holder.execute("ROLLBACK")
            holder.close()

        t = threading.Thread(target=release)
        t.start()
        n = store.upsert_doc("jobs", "j/job.json", "j", "spec text", {}, FakeEmbedder())
        t.join()
        assert n > 0
        rows = store.db.execute("SELECT count(*) FROM docs").fetchone()[0]
        assert rows == 1, rows


def test_retry_past_sqlite_busy_timeout() -> None:
    """A collision longer than busy_timeout must be retried, not raised."""
    old_timeout, old_backoff = ms.BUSY_TIMEOUT_MS, ms.RETRY_BACKOFF_S
    ms.BUSY_TIMEOUT_MS, ms.RETRY_BACKOFF_S = 200, (0.2, 0.2, 0.2, 0.2)
    try:
        with tempfile.TemporaryDirectory() as d:
            db = os.path.join(d, "memory.db")
            store = make_store(db)
            holder = sqlite3.connect(db, timeout=1, check_same_thread=False)
            holder.execute("BEGIN IMMEDIATE")

            def release():
                time.sleep(1.2)  # > the 200 ms busy timeout, < the retry budget
                holder.execute("ROLLBACK")
                holder.close()

            t = threading.Thread(target=release)
            t.start()
            n = store.upsert_doc("queue", "pending.json", "pending", "queue dump", {},
                                 FakeEmbedder())
            t.join()
            assert n > 0, "write did not survive a lock longer than busy_timeout"
    finally:
        ms.BUSY_TIMEOUT_MS, ms.RETRY_BACKOFF_S = old_timeout, old_backoff


def test_concurrent_writers_all_land() -> None:
    with tempfile.TemporaryDirectory() as d:
        db = os.path.join(d, "memory.db")
        store = make_store(db)
        errors: list[BaseException] = []

        def up(i: int):
            try:
                store.upsert_doc("jobs", f"j{i}/job.json", f"j{i}",
                                 f"spec {i} " * 50, {}, FakeEmbedder())
            except BaseException as e:  # noqa: BLE001
                errors.append(e)

        ts = [threading.Thread(target=up, args=(i,)) for i in range(12)]
        for t in ts:
            t.start()
        for t in ts:
            t.join()
        assert not errors, f"concurrent writes failed: {errors[:3]}"
        rows = store.db.execute("SELECT count(*) FROM docs").fetchone()[0]
        assert rows == 12, rows
        chunks = store.db.execute("SELECT count(*) FROM chunks").fetchone()[0]
        assert chunks == rows


def main() -> int:
    tests = [v for k, v in sorted(globals().items()) if k.startswith("test_")]
    failed = 0
    for t in tests:
        try:
            t()
            print(f"ok   {t.__name__}")
        except AssertionError as e:
            failed += 1
            print(f"FAIL {t.__name__}: {e}")
        except Exception as e:  # noqa: BLE001
            failed += 1
            print(f"ERROR {t.__name__}: {type(e).__name__}: {e}")
    print(f"{len(tests) - failed}/{len(tests)} passed")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())