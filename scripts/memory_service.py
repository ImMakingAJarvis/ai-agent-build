"""Jarvis Memory Service — a local vector database for work logs and notes.

Indexes the logs and outputs the agent produces (job transcripts, job specs,
state/summaries, kanban board, pending queue, repo READMEs and docs, and
owner-scoped Discord conversation entries) and answers semantic search
queries over them, so the chatbot can reference
what work happened and what is up for scheduling next.

Fully local:
- embeddings: all-MiniLM-L6-v2 (ONNX via onnxruntime, CPU, ~5ms/chunk)
- storage: SQLite at ~/.local/share/jarvis/memory/memory.db

Endpoints:
  GET  /health   service + model status
  GET  /stats    chunk/doc counts, last reindex
  POST /index    upsert one doc: {source, path, title, text, meta?}
  POST /search   {query, k?, source?} -> top-k chunks with metadata
  POST /reindex  re-scan every source
  POST /purge    {source} -> drop everything indexed from that source

Also runs as a CLI:
  python3 memory_service.py --reindex   re-scan every source, then exit
  python3 memory_service.py --search "what did we do about wake word"
  python3 memory_service.py --stats
"""

from __future__ import annotations

import argparse
import hashlib
import json
import logging
import os
import re
import sqlite3
import struct
import sys
import threading
import time
from datetime import datetime, timezone

import numpy as np
import onnxruntime as ort
import tokenizers
from fastapi import FastAPI, HTTPException
from pydantic import BaseModel
import uvicorn

log = logging.getLogger("jarvis-memory")

DATA_DIR = os.environ.get("JARVIS_DATA_DIR") or os.path.expanduser("~/.local/share/jarvis")
MODEL_DIR = os.environ.get("MEMORY_MODEL_DIR") or os.path.join(DATA_DIR, "memory", "model")
DB_PATH = os.path.join(DATA_DIR, "memory", "memory.db")
REPO_DIR = os.environ.get("JARVIS_REPO_DIR") or "/home/agent/ai-agent-build"
CHAT_NOTES_DIR = os.environ.get("JARVIS_CHAT_NOTES_DIR") or os.path.join(REPO_DIR, "notes", "conversations")
DASHBOARD_URL = os.environ.get("JARVIS_DASHBOARD_URL") or "http://127.0.0.1:8080"

CHUNK_MAX = 450      # chars per chunk (~110 tokens for MiniLM)
CHUNK_OVERLAP = 60   # chars repeated between adjacent chunks
FILE_CAP = 1 << 20   # skip files larger than 1 MB
DOC_CAP = 256 << 10  # repo docs: 256 KB
CHAT_FILE_CAP = 16 << 20  # Discord logs can grow beyond the repo-doc cap

# Two processes write this one database: the API (a `jarvis-notes add` push,
# a /reindex call) and the memory-reindex container's 15-minute pass. SQLite
# allows one writer at a time, so every write waits for the other instead of
# failing outright — 2026-12-13 the API answered 500 "database is locked" on
# every /index because neither a busy timeout nor a retry was set.
BUSY_TIMEOUT_MS = 15_000   # how long sqlite waits for the write lock itself
WRITE_RETRIES = 4          # extra attempts after sqlite's own wait gives up
RETRY_BACKOFF_S = (0.25, 0.5, 1.0, 2.0)
LOCKED_ERRORS = ("database is locked", "database table is locked")


# --- Embeddings -------------------------------------------------------------

class Embedder:
    """all-MiniLM-L6-v2 via ONNX: tokenize -> run -> masked mean pool -> L2."""

    def __init__(self, model_dir: str):
        self.tokenizer = tokenizers.Tokenizer.from_file(os.path.join(model_dir, "tokenizer.json"))
        self.tokenizer.no_truncation()
        self.session = ort.InferenceSession(
            os.path.join(model_dir, "model.onnx"),
            providers=["CPUExecutionProvider"],
        )
        self.dim = self.session.get_outputs()[0].shape[-1]

    def embed(self, texts: list[str]) -> np.ndarray:
        if not texts:
            return np.zeros((0, self.dim), dtype=np.float32)
        encs = self.tokenizer.encode_batch(texts)
        L = max(len(e.ids) for e in encs)
        ids = np.zeros((len(encs), L), dtype=np.int64)
        mask = np.zeros_like(ids)
        for i, e in enumerate(encs):
            ids[i, : len(e.ids)] = e.ids
            mask[i, : len(e.ids)] = e.attention_mask
        tt = np.zeros_like(ids)
        h = self.session.run(None, {
            "input_ids": ids,
            "attention_mask": mask,
            "token_type_ids": tt,
        })[0]
        v = (h * mask[:, :, None]).sum(axis=1) / mask.sum(axis=1)[:, None]
        v /= np.linalg.norm(v, axis=1, keepdims=True) + 1e-12
        return v.astype(np.float32)


# --- Chunking ---------------------------------------------------------------

def chunk_text(text: str, max_chars: int = CHUNK_MAX, overlap: int = CHUNK_OVERLAP) -> list[str]:
    """Split text into overlapping chunks, packing paragraphs where possible."""
    text = text.strip()
    if not text:
        return []
    chunks: list[str] = []
    buf = ""
    for para in text.split("\n"):
        para = para.strip()
        if not para:
            continue
        # Hard-split oversized paragraphs.
        while len(para) > max_chars:
            if buf:
                chunks.append(buf)
                buf = buf[-overlap:]
            buf = buf + para[: max_chars - len(buf)] if len(buf) < max_chars else para[:max_chars]
            para = para[max_chars - overlap:] if overlap else ""
            if len(para) <= overlap:
                break
        if not buf:
            buf = para
        elif len(buf) + len(para) + 1 <= max_chars:
            buf = buf + "\n" + para
        else:
            chunks.append(buf)
            buf = para[-overlap:] + "\n" + para if len(para) > overlap else para
    if buf.strip():
        chunks.append(buf)
    # De-dup: overlapping tails can produce identical short chunks.
    out, seen = [], set()
    for c in chunks:
        c = c.strip()
        if c and c not in seen:
            seen.add(c)
            out.append(c)
    return out


# --- Storage ----------------------------------------------------------------

SCHEMA = """
CREATE TABLE IF NOT EXISTS docs(
  id INTEGER PRIMARY KEY,
  source TEXT NOT NULL,
  path   TEXT NOT NULL,
  title  TEXT NOT NULL DEFAULT '',
  hash   TEXT NOT NULL,
  meta   TEXT NOT NULL DEFAULT '{}',
  updated_at TEXT NOT NULL,
  UNIQUE(source, path)
);
CREATE TABLE IF NOT EXISTS chunks(
  id INTEGER PRIMARY KEY,
  doc_id INTEGER NOT NULL REFERENCES docs(id) ON DELETE CASCADE,
  text TEXT NOT NULL,
  embedding BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_chunks_doc ON chunks(doc_id);
CREATE TABLE IF NOT EXISTS kv(k TEXT PRIMARY KEY, v TEXT);
"""


def doc_hash(source: str, path: str, text: str) -> str:
    return hashlib.sha1(f"{source}|{path}|{text}".encode()).hexdigest()


def is_lock_error(exc: BaseException) -> bool:
    return isinstance(exc, sqlite3.OperationalError) and any(
        s in str(exc).lower() for s in LOCKED_ERRORS
    )


class MemoryStore:
    def __init__(self, db_path: str):
        os.makedirs(os.path.dirname(db_path), exist_ok=True)
        self.db_path = db_path
        # One writer at a time inside this process; the reindex container is
        # the other writer and is handled by busy_timeout + retry below.
        self._write_lock = threading.RLock()
        self.db = self._connect()
        # Cached vector matrix for fast search; invalidated on writes.
        self._vec_cache: np.ndarray | None = None
        self._id_cache: list[int] = []
        # (source, path) of every doc upserted since the last clear —
        # reindex prunes each source against the paths its indexer saw.
        self.indexed_paths: set[tuple[str, str]] = set()

    def _connect(self) -> sqlite3.Connection:
        db = sqlite3.connect(self.db_path, check_same_thread=False,
                             timeout=BUSY_TIMEOUT_MS / 1000)
        db.execute(f"PRAGMA busy_timeout={BUSY_TIMEOUT_MS}")
        db.execute("PRAGMA journal_mode=WAL")
        db.execute("PRAGMA synchronous=NORMAL")
        db.execute("PRAGMA foreign_keys=ON")
        db.executescript(SCHEMA)
        db.commit()
        return db

    def _invalidate(self):
        self._vec_cache = None

    def _write(self, fn):
        """Run a write transaction, waiting out (and retrying past) the other
        writer. `fn` must be safe to run again from the start: it is."""
        with self._write_lock:
            delay = 0
            for attempt in range(WRITE_RETRIES + 1):
                try:
                    return fn()
                except sqlite3.OperationalError as e:
                    if not is_lock_error(e) or attempt == WRITE_RETRIES:
                        raise
                    # Roll the half-open transaction back and let the retry
                    # start clean; after the first miss, a fresh connection —
                    # a handle left stuck by another process's write session
                    # keeps reporting "locked" forever otherwise.
                    self._rollback()
                    if attempt:
                        self.db = self._connect()
                        self._invalidate()
                    log.warning("write blocked by the other writer (attempt %d/%d): %s",
                                attempt + 1, WRITE_RETRIES + 1, e)
                    time.sleep(RETRY_BACKOFF_S[min(attempt, len(RETRY_BACKOFF_S) - 1)])
                    delay += 1

    def _rollback(self):
        try:
            self.db.rollback()
        except sqlite3.Error:
            pass

    def upsert_doc(self, source: str, path: str, title: str, text: str,
                   meta: dict, embedder: Embedder) -> int:
        self.indexed_paths.add((source, path))
        h = doc_hash(source, path, text)
        row = self.db.execute(
            "SELECT id, hash FROM docs WHERE source=? AND path=?", (source, path)
        ).fetchone()
        if row and row[1] == h:
            return 0  # unchanged
        # Embed first, write second. Embedding is the slow part (~5 ms a
        # chunk, seconds for a long transcript); doing it inside the write
        # transaction held the database lock for the whole loop and is what
        # made a note push collide with the reindexer.
        chunks = chunk_text(text)
        vectors = [embedder.embed([c])[0] for c in chunks] if chunks else []
        now = datetime.now(timezone.utc).isoformat(timespec="seconds")

        def write() -> int:
            if row:
                self.db.execute("DELETE FROM chunks WHERE doc_id=?", (row[0],))
                self.db.execute(
                    "UPDATE docs SET hash=?, title=?, meta=?, updated_at=? WHERE id=?",
                    (h, title, json.dumps(meta), now, row[0]),
                )
                doc_id = row[0]
            else:
                cur = self.db.execute(
                    "INSERT INTO docs(source, path, title, hash, meta, updated_at) VALUES(?,?,?,?,?,?)",
                    (source, path, title, h, json.dumps(meta), now),
                )
                doc_id = cur.lastrowid
            for chunk, v in zip(chunks, vectors):
                self.db.execute(
                    "INSERT INTO chunks(doc_id, text, embedding) VALUES(?,?,?)",
                    (doc_id, chunk, struct.pack(f"{len(v)}f", *v)),
                )
            self.db.commit()
            return len(chunks)

        n = self._write(write)
        self._invalidate()
        return n

    def delete_source(self, source: str) -> int:
        ids = [r[0] for r in self.db.execute("SELECT id FROM docs WHERE source=?", (source,))]

        def write() -> int:
            for i in ids:
                self.db.execute("DELETE FROM chunks WHERE doc_id=?", (i,))
            self.db.execute("DELETE FROM docs WHERE source=?", (source,))
            self.db.commit()
            return len(ids)

        n = self._write(write)
        self._invalidate()
        return n

    def forget_missing(self, source: str, keep_paths: set[str]):
        """Drop docs of this source whose path was not indexed this pass."""
        rows = self.db.execute(
            "SELECT id, path FROM docs WHERE source=?", (source,)
        ).fetchall()
        doomed = [doc_id for doc_id, path in rows if path not in keep_paths]

        def write() -> int:
            for doc_id in doomed:
                self.db.execute("DELETE FROM chunks WHERE doc_id=?", (doc_id,))
                self.db.execute("DELETE FROM docs WHERE id=?", (doc_id,))
            if doomed:
                self.db.commit()
            return len(doomed)

        n = self._write(write)
        if n:
            self._invalidate()
        return n

    def set_kv(self, k: str, v: str):
        def write():
            self.db.execute(
                "INSERT INTO kv(k,v) VALUES(?,?) "
                "ON CONFLICT(k) DO UPDATE SET v=excluded.v", (k, v)
            )
            self.db.commit()
        self._write(write)
        self._invalidate()

    def search(self, query_vec: np.ndarray, k: int = 5,
               source: str | None = None) -> list[dict]:
        if self._vec_cache is None:
            rows = self.db.execute(
                "SELECT c.id, c.embedding FROM chunks c"
                + (" JOIN docs d ON d.id=c.doc_id WHERE d.source=?" if source else "")
                , (source,) if source else ()
            ).fetchall()
            self._vec_cache = np.array(
                [np.frombuffer(r[1], dtype=np.float32) for r in rows], dtype=np.float32
            ) if rows else np.zeros((0, query_vec.shape[0]), dtype=np.float32)
            self._id_cache = [r[0] for r in rows]
        if len(self._vec_cache) == 0:
            return []
        scores = self._vec_cache @ query_vec
        top = np.argsort(scores)[::-1][:k]
        out = []
        for t in top:
            cid = self._id_cache[t]
            row = self.db.execute(
                "SELECT c.text, d.source, d.path, d.title, d.meta "
                "FROM chunks c JOIN docs d ON d.id=c.doc_id WHERE c.id=?",
                (cid,),
            ).fetchone()
            out.append({
                "text": row[0],
                "score": round(float(scores[t]), 4),
                "source": row[1],
                "path": row[2],
                "title": row[3],
                "meta": json.loads(row[4]) if row[4] else {},
            })
        return out

    def stats(self) -> dict:
        docs = self.db.execute("SELECT COUNT(*) FROM docs").fetchone()[0]
        chunks = self.db.execute("SELECT COUNT(*) FROM chunks").fetchone()[0]
        by_source = dict(self.db.execute(
            "SELECT source, COUNT(*) FROM docs GROUP BY source"
        ).fetchall())
        last = self.db.execute("SELECT v FROM kv WHERE k='last_reindex'").fetchone()
        return {
            "docs": docs,
            "chunks": chunks,
            "by_source": by_source,
            "last_reindex": last[0] if last else None,
        }


# --- Indexer ----------------------------------------------------------------

def read_capped(path: str, cap: int = FILE_CAP) -> str | None:
    try:
        if os.path.getsize(path) > cap:
            return None
        with open(path, encoding="utf-8", errors="replace") as f:
            return f.read()
    except OSError:
        return None


def index_jobs(store: MemoryStore, embedder: Embedder) -> int:
    """Job specs, state/summaries and transcripts from the job store."""
    jobs_dir = os.path.join(DATA_DIR, "jobs")
    n = 0
    if not os.path.isdir(jobs_dir):
        return 0
    for job_id in os.listdir(jobs_dir):
        jdir = os.path.join(jobs_dir, job_id)
        if not os.path.isdir(jdir):
            continue
        spec = read_capped(os.path.join(jdir, "job.json"))
        if spec:
            try:
                meta = json.loads(spec)
            except json.JSONDecodeError:
                meta = {}
            n += store.upsert_doc("jobs", f"{job_id}/job.json", job_id, spec, meta, embedder) or 1
        state = read_capped(os.path.join(jdir, "state.json"))
        if state:
            try:
                meta = json.loads(state)
            except json.JSONDecodeError:
                meta = {}
            n += store.upsert_doc("jobs", f"{job_id}/state.json", job_id, state, meta, embedder) or 1
        for name in ("transcript.txt", "output.txt"):
            text = read_capped(os.path.join(jdir, name))
            if text:
                n += store.upsert_doc(
                    "job", f"{job_id}/{name}", f"{job_id} — {name[:-5]}",
                    text, {"job_id": job_id}, embedder,
                ) or 1
    return n


def index_queue(store: MemoryStore, embedder: Embedder) -> int:
    """What is pending right now + current job, so 'what's next' is answerable."""
    n = 0
    try:
        import urllib.request
        with urllib.request.urlopen(DASHBOARD_URL + "/api/pending", timeout=5) as r:
            pending = json.loads(r.read())
        if not isinstance(pending, list):
            return 0  # RabbitMQ down or no queues — nothing to snapshot
        lines = [f"pending queue snapshot {datetime.now(timezone.utc).isoformat(timespec='seconds')}"]
        for pq in pending:
            lines.append(f"queue {pq.get('name')}: {pq.get('depth')} pending")
            for job in (pq.get("jobs") or [])[:10]:
                prompt = (job.get("prompt") or "").replace("\n", " ")[:300]
                lines.append(f"  - {job.get('id')} ({job.get('type')}, prio {job.get('priority')}): {prompt}")
        store.upsert_doc("queue", "pending.json", "pending queue", "\n".join(lines), {}, embedder)
        n += 1
    except Exception as e:
        log.warning("queue index: %s", e)
    cj = os.path.expanduser("~/.config/jarvis/current-job")
    text = read_capped(cj, cap=4096)
    if text:
        store.upsert_doc("queue", "current-job", "current job",
                         f"current job: {text.strip()}", {}, embedder)
        n += 1
    return n


def index_kanban(store: MemoryStore, embedder: Embedder) -> int:
    """Epics, tasks, and task comments — the scheduling board + its discussion."""
    root = os.path.join(DATA_DIR, "kanban")
    n = 0
    for sub, src in (("epics", "kanban"), ("tasks", "kanban")):
        d = os.path.join(root, sub)
        if not os.path.isdir(d):
            continue
        for name in os.listdir(d):
            text = read_capped(os.path.join(d, name), cap=64 << 10)
            if not text:
                continue
            try:
                meta = json.loads(text)
            except json.JSONDecodeError:
                continue
            title = meta.get("title") or name
            status = meta.get("status") or ""
            n += store.upsert_doc(
                src, f"{sub}/{name}", title,
                text + (f"\nstatus: {status}" if status else ""),
                {"kind": sub.rstrip("s"), "status": status,
                 "model": meta.get("model", ""), "priority": meta.get("priority", 0)},
                embedder,
            ) or 1
    # Task comments: index each with its task's title in the text, so
    # questions and answers on a task are findable by the task's topic.
    d = os.path.join(root, "comments")
    if os.path.isdir(d):
        for name in os.listdir(d):
            text = read_capped(os.path.join(d, name), cap=64 << 10)
            if not text:
                continue
            try:
                c = json.loads(text)
            except json.JSONDecodeError:
                continue
            task = {}
            tf = os.path.join(root, "tasks", c.get("task_id", "") + ".json")
            raw = read_capped(tf, cap=64 << 10)
            if raw:
                try:
                    task = json.loads(raw)
                except json.JSONDecodeError:
                    task = {}
            task_title = task.get("title") or c.get("task_id", "?")
            n += store.upsert_doc(
                "kanban", f"comments/{name}", f"comment on {task_title}",
                f"task: {task_title}\nauthor: {c.get('author', '?')}\n"
                f"when: {c.get('created_at', '?')}\n{c.get('body', '')}",
                {"kind": "comment", "task_id": c.get("task_id", ""),
                 "author": c.get("author", ""),
                 "status": task.get("status", "")},
                embedder,
            ) or 1
    return n


_CHAT_ENTRY = re.compile(
    r"(?m)^\[(?P<ts>[^\]]+)\]\s+"
    r"(?P<speaker>\[?user:[^\]\s:]+\]?|Nathan|Jarvis(?:\[user:[^\]\s:]+\])?"
    r"|Audit(?:\s*\([^)]*\)|\(user:[^\]\s:]+\))?):"
    r"[ \t]*(?P<first>.*)$"
)


def chat_entries(text: str) -> list[dict]:
    """Parse chat turns, keeping assistant replies with their owner.

    Audit entries are deliberately excluded: commands and worker notices are
    not conversation history. Entry numbers are stable for append-only logs.

    An untagged "Jarvis:" belongs to the default owner, except in the old
    format, which wrote a question and its reply together under one timestamp:
    there it belongs to the user above it. Inheriting across timestamps would
    file Nathan's reply under a member who wrote in between.
    """
    matches = list(_CHAT_ENTRY.finditer(text))
    entries = []
    owner, asked_at = "nathan", None
    for i, match in enumerate(matches):
        end = matches[i + 1].start() if i + 1 < len(matches) else len(text)
        speaker = match.group("speaker")
        content = (match.group("first") + text[match.end():end]).strip()
        if speaker.startswith("Audit"):
            continue
        if speaker.startswith("Jarvis"):
            role = "assistant"
            if "user:" in speaker:
                owner = speaker.split("user:", 1)[1].rstrip("]")
            elif match.group("ts") != asked_at:
                owner = "nathan"
        else:
            role = "user"
            asked_at = match.group("ts")
            if speaker == "Nathan":
                owner = "nathan"
            else:
                owner = speaker.strip("[]").split(":", 1)[1]
        if not content:
            continue
        entries.append({
            "index": len(entries) + 1,
            "speaker": speaker,
            "role": role,
            "owner": owner,
            "text": content,
        })
    return entries


def index_chat(store: MemoryStore, embedder: Embedder, directory: str | None = None) -> int:
    """Index Discord conversation entries as owner-scoped chat documents."""
    directory = directory or CHAT_NOTES_DIR
    n = 0
    if not os.path.isdir(directory):
        return 0
    for name in sorted(os.listdir(directory)):
        if not name.startswith("discord-") or not name.endswith(".md"):
            continue
        path = os.path.join(directory, name)
        text = read_capped(path, cap=CHAT_FILE_CAP)
        if text is None:
            log.warning("chat index: %s is missing or exceeds the file cap", path)
            continue
        for entry in chat_entries(text):
            entry_path = f"{name}#{entry['index']}"
            meta = {"kind": "discord", "owner": entry["owner"], "role": entry["role"]}
            n += store.upsert_doc(
                "chat", entry_path, f"{name} entry {entry['index']}",
                f"{entry['speaker']}: {entry['text']}", meta, embedder,
            ) or 1
    return n


def index_repo_docs(store: MemoryStore, embedder: Embedder) -> int:
    """READMEs and text docs in the repo (worker outputs, design notes)."""
    n = 0
    for dirpath, dirnames, filenames in os.walk(REPO_DIR):
        # .worktrees holds branch copies of this repo — indexing them would
        # duplicate every doc under a second path.
        dirnames[:] = [d for d in dirnames if d not in (".git", "node_modules", "__pycache__", ".worktrees")]
        for fn in filenames:
            if not fn.lower().endswith((".md", ".txt")):
                continue
            if fn.startswith(("chat-prompt", "stage")):
                continue
            path = os.path.join(dirpath, fn)
            rel = os.path.relpath(path, REPO_DIR)
            # Discord logs have their own owner-scoped chat index; indexing
            # them again as repo-doc would expose every user's turns.
            if rel.startswith("notes/conversations/discord-"):
                continue
            text = read_capped(path, cap=DOC_CAP)
            if not text:
                continue
            n += store.upsert_doc("repo-doc", rel, fn, text, {}, embedder) or 1
    return n


INDEXERS = [
    ("jobs", index_jobs),
    ("queue", index_queue),
    ("kanban", index_kanban),
    ("chat", index_chat),
    ("repo-doc", index_repo_docs),
]


def reindex(store: MemoryStore, embedder: Embedder) -> dict:
    t0 = time.time()
    summary = {}
    for source, fn in INDEXERS:
        # Index everything first, then drop what vanished from disk.
        keep: set[str] | None = None
        count = 0
        try:
            store.indexed_paths.clear()
            count = fn(store, embedder)
            keep = {p for s, p in store.indexed_paths if s == source}
        except Exception:
            log.exception("reindex: source %s failed", source)
        # Prune only when the indexer completed AND found something. A pass
        # that sees zero files must not drop the docs a fuller environment
        # indexed earlier — inside the container the repo dir and dashboard
        # are not visible, so repo-doc/queue legitimately index 0 there.
        if keep is not None and keep:
            stale = store.forget_missing(source, keep)
        else:
            stale = 0
        docs = store.db.execute(
            "SELECT count(*) FROM docs WHERE source=?", (source,)
        ).fetchone()[0]
        summary[source] = {"docs": docs, "new_or_changed": count, "stale_removed": stale}
    store.set_kv("last_reindex", datetime.now(timezone.utc).isoformat(timespec="seconds"))
    summary["elapsed_s"] = round(time.time() - t0, 1)
    return summary


# --- HTTP app ---------------------------------------------------------------

class IndexReq(BaseModel):
    source: str
    path: str
    title: str = ""
    text: str
    meta: dict = {}


class SearchReq(BaseModel):
    query: str
    k: int = 5
    source: str | None = None
    # mu-5 (docs/multi-user.md §6): owner filter. Empty/absent = unscoped.
    # A member only sees chunks whose meta.owner is that user (a chunk
    # without meta.owner reads as "nathan"); repo docs are visible to
    # everyone.
    owner: str | None = None


class PurgeReq(BaseModel):
    source: str


app = FastAPI(title="Jarvis Memory Service", version="0.1.0")
_embedder: Embedder | None = None
_store: MemoryStore | None = None


def get_embedder() -> Embedder | None:
    global _embedder
    if _embedder is None and os.path.exists(os.path.join(MODEL_DIR, "model.onnx")):
        try:
            _embedder = Embedder(MODEL_DIR)
            log.info("embedder loaded from %s", MODEL_DIR)
        except Exception:
            log.exception("failed to load embedder")
    return _embedder


def get_store() -> MemoryStore:
    global _store
    if _store is None:
        _store = MemoryStore(DB_PATH)
        if store_is_empty(_store):
            if _embedder := get_embedder():
                log.info("empty index — running initial reindex")
                reindex(_store, _embedder)
    return _store


def store_is_empty(store: MemoryStore) -> bool:
    return store.db.execute("SELECT COUNT(*) FROM docs").fetchone()[0] == 0


@app.get("/health")
def health():
    return {
        "status": "ok",
        "model": get_embedder() is not None,
        "model_dir": MODEL_DIR,
        "db": DB_PATH,
    }


@app.get("/stats")
def stats():
    return get_store().stats()


@app.post("/index")
def index(req: IndexReq):
    e = get_embedder()
    if e is None:
        raise HTTPException(503, "embedding model not loaded")
    try:
        n = get_store().upsert_doc(req.source, req.path, req.title, req.text, req.meta, e)
    except sqlite3.OperationalError as err:
        # The write lock stayed with the other writer past every retry. Say
        # so instead of an opaque 500 — the caller can push again.
        log.error("index %s/%s: %s", req.source, req.path, err)
        raise HTTPException(503, f"memory db write lock busy: {err}")
    return {"indexed_chunks": n, "status": "ok" if n else "unchanged"}


@app.post("/search")
def search(req: SearchReq):
    e = get_embedder()
    if e is None:
        raise HTTPException(503, "embedding model not loaded")
    q = e.embed([req.query])[0]
    k = max(1, min(req.k, 20))
    owner = (req.owner or "").strip()
    if not owner:
        return {"results": get_store().search(q, k=k, source=req.source)}
    # mu-5 §6 scoped search: over-fetch, then keep the user's own chunks
    # and the repo docs (visible to everyone). A chunk without meta.owner
    # reads as "nathan".
    results = get_store().search(q, k=min(k * 6, 50), source=req.source)
    scoped = [
        r for r in results
        if r.get("source") == "repo-doc"
        or (((r.get("meta") or {}).get("owner")) or "nathan") == owner
    ]
    return {"results": scoped[:k]}


@app.post("/reindex")
def do_reindex():
    e = get_embedder()
    if e is None:
        raise HTTPException(503, "embedding model not loaded")
    try:
        return reindex(get_store(), e)
    except sqlite3.OperationalError as err:
        raise HTTPException(503, f"memory db write lock busy: {err}")


@app.post("/purge")
def purge(req: PurgeReq):
    try:
        return {"removed": get_store().delete_source(req.source)}
    except sqlite3.OperationalError as err:
        raise HTTPException(503, f"memory db write lock busy: {err}")


def main():
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(name)s %(levelname)s %(message)s")
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--reindex", action="store_true", help="re-scan all sources and exit")
    parser.add_argument("--search", metavar="QUERY", help="search and exit")
    parser.add_argument("--stats", action="store_true", help="print stats and exit")
    parser.add_argument("--port", type=int, default=int(os.environ.get("MEMORY_PORT", "8101")))
    parser.add_argument("--host", default=os.environ.get("MEMORY_HOST", "127.0.0.1"))
    args = parser.parse_args()

    if args.reindex or args.search or args.stats:
        store = MemoryStore(DB_PATH)
        embedder = get_embedder()
        if args.reindex:
            if embedder is None:
                print("no embedding model at", MODEL_DIR, file=sys.stderr)
                sys.exit(1)
            print(json.dumps(reindex(store, embedder), indent=2))
        if args.stats:
            print(json.dumps(store.stats(), indent=2))
        if args.search:
            if embedder is None:
                print("no embedding model at", MODEL_DIR, file=sys.stderr)
                sys.exit(1)
            for r in store.search(embedder.embed([args.search])[0], k=5):
                print(f"[{r['score']:.3f}] {r['source']} {r['path']}")
                print("   ", r["text"][:200].replace("\n", " "))
        return

    uvicorn.run(app, host=args.host, port=args.port, log_level="warning")


if __name__ == "__main__":
    main()
