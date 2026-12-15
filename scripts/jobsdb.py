"""jobsdb — the one read seam over the agent job store (card pgq-21).

Every script and service that used to walk ~/.local/share/jarvis/jobs and
read state.json / job.json itself now goes through here, so the store can
move from files to PostgreSQL (plan-jobs-db) without touching its callers.

API:
    list_jobs(status=None)  -> [dict, ...]   one Job document per job,
                                              shaped like `jarvis-jobs
                                              show -json` (the job spec and
                                              its state merged, state fields
                                              winning on a collision).
                                              status=None lists everything;
                                              a status string filters.
    get_job(job_id)         -> dict | None   None when the job is gone.
    list_job_docs()         -> [(job_id, spec_text|None, state_text|None)]
                                              the raw per-file documents for
                                              indexers (the memory service).
                                              Only the files backend can give
                                              the two parts apart; the cli and
                                              psycopg backends report the
                                              merged document as the spec part
                                              and None as the state part.
    job_mtime(job_id)       -> float         last-modification epoch of the
                                              job (0.0 when unknown). The
                                              digest uses it to count jobs
                                              that changed since a marker.

Backend selection (same rules as `jarvis-jobs db mode`, card pgq-9):
    JARVIS_JOBS_BACKEND env, else the "mode" in
    <dataDir>/settings/jobs_backend.json, else "files".
  - "files" (or an unknown mode): read <dataDir>/jobs/<id>/{job,state}.json,
    exactly as the scripts did before this module existed.
  - "dual" / "db" / "dbonly": when the jarvis-jobs CLI is on PATH (host
    scripts) shell out to `jarvis-jobs list -json` / `show -json <id>`;
    otherwise (containers) connect with psycopg as jarvis_reader — password
    from the mounted secrets store (<dataDir>/secrets/postgres-reader),
    CA from <dataDir>/tls/jarvis-ca.crt.

psycopg is imported lazily: only a container that actually runs in db mode
needs it (the memory and voice images carry psycopg[binary]).
"""

from __future__ import annotations

import json
import os
import shutil
import subprocess

DATA_DIR = os.environ.get(
    "JARVIS_DATA_DIR",
    os.path.expanduser("~/.local/share/jarvis"),
)

_DB_MODES = ("dual", "db", "dbonly")


def _mode() -> str:
    m = os.environ.get("JARVIS_JOBS_BACKEND", "")
    if m:
        return m
    try:
        with open(os.path.join(DATA_DIR, "settings", "jobs_backend.json")) as f:
            doc = json.load(f)
    except (OSError, ValueError):
        return "files"
    mode = doc.get("mode") if isinstance(doc, dict) else None
    return mode if isinstance(mode, str) and mode else "files"


def _backend() -> str:
    """The backend this process actually uses: "files", "cli" or "pg"."""
    mode = _mode()
    if mode not in _DB_MODES:
        return "files"
    if shutil.which("jarvis-jobs"):
        return "cli"
    return "pg"


def _merge(spec, state) -> dict:
    doc = dict(spec) if isinstance(spec, dict) else {}
    if isinstance(state, dict):
        doc.update(state)
    return doc


# ---------------------------------------------------------------------------
# files backend
# ---------------------------------------------------------------------------

def _read_json(path: str):
    try:
        with open(path, encoding="utf-8") as f:
            return json.load(f)
    except (OSError, ValueError):
        return None


def _read_text(path: str) -> str | None:
    try:
        with open(path, encoding="utf-8", errors="replace") as f:
            return f.read()
    except OSError:
        return None


def _job_ids():
    jobs_dir = os.path.join(DATA_DIR, "jobs")
    try:
        return sorted(os.listdir(jobs_dir))
    except OSError:
        return []


def _files_list():
    out = []
    for jid in _job_ids():
        jdir = os.path.join(DATA_DIR, "jobs", jid)
        if not os.path.isdir(jdir):
            continue
        doc = _merge(_read_json(os.path.join(jdir, "job.json")),
                     _read_json(os.path.join(jdir, "state.json")))
        if doc:
            out.append(doc)
    return out


def _files_get(jid: str):
    jdir = os.path.join(DATA_DIR, "jobs", jid)
    spec = _read_json(os.path.join(jdir, "job.json"))
    if not isinstance(spec, dict):
        return None
    return _merge(spec, _read_json(os.path.join(jdir, "state.json")))


def _files_docs():
    out = []
    for jid in _job_ids():
        jdir = os.path.join(DATA_DIR, "jobs", jid)
        if not os.path.isdir(jdir):
            continue
        spec = _read_text(os.path.join(jdir, "job.json"))
        state = _read_text(os.path.join(jdir, "state.json"))
        if spec is None and state is None:
            continue
        out.append((jid, spec, state))
    return out


def _files_mtime(jid: str) -> float:
    try:
        return os.path.getmtime(os.path.join(DATA_DIR, "jobs", jid, "state.json"))
    except OSError:
        try:
            return os.path.getmtime(os.path.join(DATA_DIR, "jobs", jid))
        except OSError:
            return 0.0


# ---------------------------------------------------------------------------
# cli backend — the jarvis-jobs binary on PATH (host scripts in db mode)
# ---------------------------------------------------------------------------

def _cli_json(argv):
    try:
        p = subprocess.run(["jarvis-jobs", *argv], capture_output=True,
                           text=True, timeout=60)
    except (OSError, subprocess.TimeoutExpired):
        return None
    if p.returncode != 0:
        return None
    return p.stdout


def _cli_list():
    out = _cli_json(["list", "-json"])
    if out is None:
        return []
    docs = []
    for line in out.splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            doc = json.loads(line)
        except ValueError:
            continue
        if isinstance(doc, dict):
            docs.append(doc)
    return docs


def _cli_get(jid: str):
    out = _cli_json(["show", "-json", jid])
    if out is None:
        return None
    try:
        doc = json.loads(out)
    except ValueError:
        return None
    return doc if isinstance(doc, dict) else None


# ---------------------------------------------------------------------------
# pg backend — containers: psycopg as jarvis_reader (db mode, no CLI in the
# image). Password from the mounted secrets store, CA from the data dir.
# ---------------------------------------------------------------------------

def _pg_connect():
    import psycopg  # lazy: only db-mode containers carry it

    host = os.environ.get("JARVIS_PG_HOST", "111.1.2.27")
    port = os.environ.get("JARVIS_PG_PORT", "5432")
    db = os.environ.get("JARVIS_PG_DB", "jarvis")
    pw_path = os.path.join(DATA_DIR, "secrets", "postgres-reader")
    try:
        with open(pw_path, encoding="utf-8") as f:
            password = f.read().strip()
    except OSError as e:
        raise RuntimeError(f"jobsdb: reader password unreadable at {pw_path}: {e}") from e
    ca = os.environ.get("JARVIS_CA_FILE")
    if not ca:
        cand = os.path.join(DATA_DIR, "tls", "jarvis-ca.crt")
        ca = cand if os.path.exists(cand) else "/etc/jarvis/jarvis-ca.crt"
    return psycopg.connect(
        host=host, port=int(port), dbname=db, user="jarvis_reader",
        password=password, sslmode="verify-full", sslrootcert=ca,
        connect_timeout=10,
    )


def _pg_list():
    conn = _pg_connect()
    try:
        with conn.cursor() as cur:
            cur.execute("SELECT id, spec, state FROM jobs ORDER BY id")
            return [_merge(spec, state) for _id, spec, state in cur.fetchall()]
    finally:
        conn.close()


def _pg_get(jid: str):
    conn = _pg_connect()
    try:
        with conn.cursor() as cur:
            cur.execute("SELECT spec, state FROM jobs WHERE id = %s", (jid,))
            row = cur.fetchone()
    finally:
        conn.close()
    if row is None:
        return None
    return _merge(row[0], row[1])


def _pg_mtime(jid: str) -> float:
    from datetime import datetime, timezone

    conn = _pg_connect()
    try:
        with conn.cursor() as cur:
            cur.execute("SELECT updated_at FROM jobs WHERE id = %s", (jid,))
            row = cur.fetchone()
    finally:
        conn.close()
    if row is None or row[0] is None:
        return 0.0
    ts = row[0]
    if isinstance(ts, datetime):
        if ts.tzinfo is None:
            ts = ts.replace(tzinfo=timezone.utc)
        return ts.timestamp()
    return 0.0


# ---------------------------------------------------------------------------
# public API
# ---------------------------------------------------------------------------

def list_jobs(status: str | None = None) -> list:
    """Job documents (show -json shape), optionally filtered by status."""
    backend = _backend()
    if backend == "cli":
        docs = _cli_list()
    elif backend == "pg":
        docs = _pg_list()
    else:
        docs = _files_list()
    if status is not None:
        docs = [d for d in docs if d.get("status") == status]
    return docs


def get_job(job_id: str):
    """One job document, or None when the job does not exist."""
    backend = _backend()
    if backend == "cli":
        return _cli_get(job_id)
    if backend == "pg":
        return _pg_get(job_id)
    return _files_get(job_id)


def list_job_docs():
    """(job_id, spec_text, state_text) triples for indexers. See the module
    docstring: only the files backend separates the two documents."""
    backend = _backend()
    if backend == "files":
        return _files_docs()
    out = []
    for doc in (_cli_list() if backend == "cli" else _pg_list()):
        jid = doc.get("id")
        if not jid:
            continue
        out.append((str(jid), json.dumps(doc), None))
    return out


def job_mtime(job_id: str) -> float:
    backend = _backend()
    if backend == "pg":
        try:
            return _pg_mtime(job_id)
        except Exception:
            return 0.0
    if backend == "cli":
        doc = _cli_get(job_id) or {}
        for key in ("updated_at", "finished_at"):
            v = doc.get(key)
            if isinstance(v, str) and v:
                from datetime import datetime

                try:
                    return datetime.fromisoformat(v.replace("Z", "+00:00")).timestamp()
                except ValueError:
                    continue
        return 0.0
    return _files_mtime(job_id)


if __name__ == "__main__":
    # Debug aid: python3 jobsdb.py [status] — one line per job.
    import sys

    for d in list_jobs(sys.argv[1] if len(sys.argv) > 1 else None):
        print(f"{d.get('status','?'):10} {d.get('id','?')}")