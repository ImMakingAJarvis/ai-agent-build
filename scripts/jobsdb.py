#!/usr/bin/env python3
"""jobsdb — the one read path for Python consumers of the agent job queue.

Card jobsdb-python-reader (plan jobs-db part 1, t51). Every Python
reader of the queue (memory_service, top-ups, digests, ad-hoc scripts)
goes through here instead of walking `<dataDir>/jobs` itself, so the
answer does not change when the store's backend mode changes.

    list_jobs(state=None, pool=None) -> list[dict]
    get_job(job_id) -> dict

Both return rows in the `jarvis-jobs` JSON contract shape — the fixed
key set `jarvis-jobs show -json` / `list -json` print (card
jobs-show-list-json, PR #669):

    id          job id (str)
    spec        the job.json document (dict); list rows strip
                "instructions" (the CLI's lite rule), get_job keeps it
    state       the state.json document (dict)
    status      job status (str): ready, parked, claimed, running,
                waiting, paused, done, failed, skipped
    priority    int, from the spec
    pool        routing pool (str) — "default" in the files backend
    affinity    routing affinity (str): photo, igpu, review or box,
                derived from the job's tags (files backend) or the
                jobs row's column (database backend)
    not_before  RFC3339 str, "" when unset
    created_at  RFC3339 str from the spec, "" when unset
    updated_at  RFC3339 str — files: the newer mtime of job.json and
                state.json (what the CLI's contract reports); database:
                the row's updated_at column

Rows are ordered by id (the files and SQL backends both sort by id; the
CLI backend returns the store's list order).

Backend choice, made once per process (the mode check is cached):

  mode files                read <dataDir>/jobs/<id>/{job.json,state.json}
  mode dual|db|dbonly       `jarvis-jobs` on PATH  -> shell out to
  + binary                      `jarvis-jobs list -json [state]` /
                            `jarvis-jobs show -json <id>`
  mode dual|db|dbonly       psycopg (v3) as the jarvis_reader role,
  + no binary               DSN from $JARVIS_JOBS_DSN, TLS verify-full
                            against <dataDir>/tls/jarvis-ca.crt

The mode is `$JARVIS_JOBS_BACKEND` (when a valid mode), else
`<dataDir>/settings/jobs_backend.json` (a JSON string, e.g. "files";
a missing file means "files"). dataDir is `$JARVIS_DATA_DIR` or
`~/.local/share/jarvis`, matching agentjob.DataDir().

The database path never connects as any role other than jarvis_reader
(a read-only grant member — never a superuser), and every failure
raises JobsDBError with a clear message: an unreachable database never
comes back as an empty list.

Command line:

    python3 scripts/jobsdb.py --selftest        # exercise the files
                                                # path on the fixtures
                                                # under scripts/testdata
    python3 scripts/jobsdb.py list [state]     # print rows as JSON
    python3 scripts/jobsdb.py show <id>        # print one full row
"""

from __future__ import annotations

import json
import os
import shlex
import shutil
import subprocess
import sys
from datetime import datetime, timezone
from pathlib import Path
from urllib.parse import unquote, urlsplit

# The contract's fixed key set, in the order the CLI prints them.
ROW_KEYS = (
    "id", "spec", "state", "status", "priority", "pool", "affinity",
    "not_before", "created_at", "updated_at",
)

VALID_MODES = ("files", "dual", "db", "dbonly")

# Tag -> affinity, in the order agentjob.AffinityForJob checks them
# (first match wins; box is the default).
_TAG_AFFINITY = (
    ("photo", "photo"),
    ("igpu-direct", "igpu"),
    ("review", "review"),
    ("review-fix", "review"),
)


class JobsDBError(RuntimeError):
    """Any jobsdb failure: bad mode, unreachable database, broken CLI.

    Raised instead of returning an empty list, so a consumer never
    mistakes a dead backend for an empty queue.
    """


class JobNotFound(JobsDBError):
    """get_job on an id the store does not know (or cannot read)."""


# ---------------------------------------------------------------------------
# Mode and backend selection (cached per process)
# ---------------------------------------------------------------------------

_mode_cache: str | None = None
_backend_cache: str | None = None


def _reset_caches() -> None:
    """Forget the cached mode/backend (tests and --selftest use it)."""
    global _mode_cache, _backend_cache
    _mode_cache = None
    _backend_cache = None


def data_dir() -> str:
    """The job store's data directory (agentjob.DataDir())."""
    d = os.environ.get("JARVIS_DATA_DIR", "")
    if d:
        return d
    return os.path.expanduser("~/.local/share/jarvis")


def backend_mode() -> str:
    """The effective backend mode, cached per process.

    Resolution order (agentjob.resolveMode): $JARVIS_JOBS_BACKEND when
    it holds a valid mode, else <dataDir>/settings/jobs_backend.json
    (a JSON string), else "files".
    """
    global _mode_cache
    if _mode_cache is None:
        _mode_cache = _resolve_mode()
    return _mode_cache


def _resolve_mode() -> str:
    env = os.environ.get("JARVIS_JOBS_BACKEND", "").strip().lower()
    if env in VALID_MODES:
        return env
    path = Path(data_dir()) / "settings" / "jobs_backend.json"
    try:
        value = json.loads(path.read_text())
    except (OSError, ValueError):
        return "files"
    if isinstance(value, str):
        m = value.strip().lower()
        if m in VALID_MODES:
            return m
    return "files"


def select_backend() -> str:
    """Which read path this process uses: "files", "cli" or "pg".

    Cached per process together with the mode.
    """
    global _backend_cache
    if _backend_cache is None:
        mode = backend_mode()
        if mode == "files":
            _backend_cache = "files"
        elif shutil.which("jarvis-jobs"):
            # dual/db/dbonly with the store's own CLI available: the CLI
            # answers from whichever source the mode makes authoritative.
            _backend_cache = "cli"
        else:
            _backend_cache = "pg"
    return _backend_cache


# ---------------------------------------------------------------------------
# Row shaping shared by the backends
# ---------------------------------------------------------------------------

def _affinity_from_spec(spec: dict) -> str:
    tags = spec.get("tags") or []
    for tag, affinity in _TAG_AFFINITY:
        if tag in tags:
            return affinity
    return "box"


def _rfc3339(epoch: float) -> str:
    return (datetime.fromtimestamp(epoch, timezone.utc)
            .isoformat().replace("+00:00", "Z"))


def _ts_to_str(value) -> str:
    """A DB timestamp (or None) as an RFC3339 str; NULL -> ""."""
    if value is None:
        return ""
    if isinstance(value, datetime):
        return value.astimezone(timezone.utc).isoformat().replace("+00:00", "Z")
    return str(value)


def _row(id_: str, spec: dict, state: dict, *, updated_at: str,
         not_before: str = "", created_at: str = "") -> dict:
    """Assemble one contract row — every row carries every key."""
    return {
        "id": id_,
        "spec": spec,
        "state": state,
        "status": state.get("status") or "",
        "priority": int(spec.get("priority") or 0),
        "pool": "default",
        "affinity": _affinity_from_spec(spec),
        "not_before": not_before,
        "created_at": created_at,
        "updated_at": updated_at,
    }


def _strip_lite(row: dict) -> dict:
    """The CLI's lite rule: a list row's spec never carries instructions."""
    row["spec"] = {k: v for k, v in row["spec"].items() if k != "instructions"}
    return row


# ---------------------------------------------------------------------------
# Files backend
# ---------------------------------------------------------------------------

def _files_dir(jobdir: Path) -> dict | None:
    try:
        spec = json.loads((jobdir / "job.json").read_text())
        state = json.loads((jobdir / "state.json").read_text())
    except FileNotFoundError:
        # The store's Get errors on either half; List skips the job.
        return None
    except ValueError as e:
        raise JobsDBError(f"jobsdb: {jobdir}/: unreadable JSON: {e}") from e
    if not isinstance(spec, dict) or not isinstance(state, dict):
        raise JobsDBError(f"jobsdb: {jobdir}/: job.json/state.json must be objects")
    mtime = max((jobdir / f).stat().st_mtime
                for f in ("job.json", "state.json") if (jobdir / f).exists())
    return _row(
        spec.get("id") or jobdir.name,
        spec, state,
        updated_at=_rfc3339(mtime),
        not_before=state.get("not_before") or "",
        created_at=spec.get("created_at") or "",
    )


def _files_list(state: str | None) -> list[dict]:
    root = Path(data_dir()) / "jobs"
    try:
        entries = sorted(root.iterdir())
    except OSError as e:
        raise JobsDBError(
            f"jobsdb: cannot read the job store at {root}: {e}") from e
    rows = []
    for jobdir in entries:
        if not jobdir.is_dir():
            continue
        row = _files_dir(jobdir)
        if row is None:
            continue
        if state is not None and row["status"] != state:
            continue
        rows.append(row)
    rows.sort(key=lambda r: r["id"])
    return rows


def _files_get(job_id: str) -> dict:
    jobdir = Path(data_dir()) / "jobs" / job_id
    row = _files_dir(jobdir)
    if row is None:
        raise JobNotFound(f"jobsdb: job {job_id}: not found")
    return row


# ---------------------------------------------------------------------------
# CLI backend (dual/db/dbonly with jarvis-jobs on PATH)
# ---------------------------------------------------------------------------

def _cli(args: list[str]) -> object:
    cmd = ["jarvis-jobs", *args]
    try:
        proc = subprocess.run(cmd, capture_output=True, text=True, timeout=120)
    except subprocess.TimeoutExpired as e:
        raise JobsDBError(f"jobsdb: `{' '.join(cmd)}` timed out") from e
    except OSError as e:
        raise JobsDBError(f"jobsdb: cannot run `{' '.join(cmd)}`: {e}") from e
    if proc.returncode != 0:
        err = proc.stderr.strip() or proc.stdout.strip() or "no output"
        if "not found" in err:
            raise JobNotFound(f"jobsdb: {err}")
        raise JobsDBError(f"jobsdb: `{' '.join(cmd)}` failed "
                          f"({proc.returncode}): {err}")
    try:
        return json.loads(proc.stdout)
    except ValueError as e:
        raise JobsDBError(f"jobsdb: `{' '.join(cmd)}` printed no JSON: {e}") from e


def _cli_list(state: str | None) -> list[dict]:
    args = ["list", "-json"]
    if state:
        args.append(state)
    rows = _cli(args)
    if not isinstance(rows, list):
        raise JobsDBError("jobsdb: jarvis-jobs list -json did not print an array")
    return rows


def _cli_get(job_id: str) -> dict:
    row = _cli(["show", "-json", job_id])
    if not isinstance(row, dict):
        raise JobsDBError(f"jobsdb: jarvis-jobs show -json {job_id} "
                          "did not print an object")
    return row


# ---------------------------------------------------------------------------
# psycopg backend (dual/db/dbonly, no jarvis-jobs binary)
# ---------------------------------------------------------------------------

def _parse_dsn(dsn: str) -> dict:
    """A libpq DSN (URI or keyword form) as a plain dict — enough for
    the role check and the TLS forcing; psycopg re-assembles it."""
    dsn = dsn.strip()
    if "://" in dsn:
        u = urlsplit(dsn)
        d = {
            "host": u.hostname or "",
            "port": str(u.port) if u.port else "5432",
            "dbname": unquote(u.path.lstrip("/")) or "jarvis",
        }
        for kv in u.query.split("&"):
            if "=" in kv:
                k, v = kv.split("=", 1)
                d[k] = unquote(v)
        if u.username:
            d["user"] = unquote(u.username)
        if u.password:
            d["password"] = unquote(u.password)
        return d
    d = {}
    for tok in shlex.split(dsn):
        if "=" in tok:
            k, v = tok.split("=", 1)
            d[k] = v
    return d


def _pg_conninfo() -> str:
    """The reader's conninfo: $JARVIS_JOBS_DSN, forced to the read-only
    jarvis_reader role and TLS verify-full against the data dir's CA."""
    dsn = os.environ.get("JARVIS_JOBS_DSN", "")
    if not dsn:
        raise JobsDBError(
            "jobsdb: backend mode needs the database, but no jarvis-jobs "
            "binary is on PATH and $JARVIS_JOBS_DSN is not set")
    d = _parse_dsn(dsn)
    user = d.get("user") or ""
    if user and user != "jarvis_reader":
        # Never a superuser: a DSN naming another role is a misconfiguration,
        # not something to silently rewrite.
        raise JobsDBError(
            f"jobsdb: refusing to connect as {user!r} — the read path "
            "connects only as jarvis_reader (read-only)")
    d["user"] = "jarvis_reader"
    d.setdefault("sslmode", "verify-full")
    ca = Path(data_dir()) / "tls" / "jarvis-ca.crt"
    if ca.exists():
        d.setdefault("sslrootcert", str(ca))
    d.setdefault("connect_timeout", "10")
    return " ".join(f"{k}={v}" for k, v in sorted(d.items()))


def _pg_query(sql: str, params: tuple = ()) -> list[tuple]:
    conninfo = _pg_conninfo()
    try:
        import psycopg
    except ImportError as e:
        raise JobsDBError(
            "jobsdb: psycopg is not installed — the database read path "
            "needs `pip install psycopg` (v3)") from e
    try:
        conn = psycopg.connect(conninfo, readonly=True)
    except Exception as e:  # psycopg.Error and friends
        host = _parse_dsn(os.environ.get("JARVIS_JOBS_DSN", "")).get("host", "?")
        port = _parse_dsn(os.environ.get("JARVIS_JOBS_DSN", "")).get("port", "?")
        raise JobsDBError(
            f"jobsdb: cannot reach postgres at {host}:{port}: {e}") from e
    try:
        with conn.cursor() as cur:
            cur.execute(sql, params)
            return cur.fetchall()
    finally:
        conn.close()


# jobs-table columns, in contract order (migrations/0001_jobs.sql).
_PG_COLS = ("id, spec, state, status, priority, pool, affinity, "
            "not_before, created_at, updated_at")


def _pg_row(r: tuple) -> dict:
    return {
        "id": r[0],
        "spec": r[1] if isinstance(r[1], dict) else {},
        "state": r[2] if isinstance(r[2], dict) else {},
        "status": r[3] or "",
        "priority": int(r[4] or 0),
        "pool": r[5] or "default",
        "affinity": r[6] or "box",
        "not_before": _ts_to_str(r[7]),
        "created_at": _ts_to_str(r[8]),
        "updated_at": _ts_to_str(r[9]),
    }


def _pg_list(state: str | None) -> list[dict]:
    sql = f"SELECT {_PG_COLS} FROM jobs"
    params: tuple = ()
    if state:
        sql += " WHERE status = %s"
        params = (state,)
    sql += " ORDER BY id"
    return [_pg_row(r) for r in _pg_query(sql, params)]


def _pg_get(job_id: str) -> dict:
    rows = _pg_query(f"SELECT {_PG_COLS} FROM jobs WHERE id = %s", (job_id,))
    if not rows:
        raise JobNotFound(f"jobsdb: job {job_id}: not found")
    return _pg_row(rows[0])


# ---------------------------------------------------------------------------
# Public API
# ---------------------------------------------------------------------------

def list_jobs(state: str | None = None, pool: str | None = None) -> list[dict]:
    """Contract rows for the queue, as `jarvis-jobs list -json` shapes
    them (lite: the spec carries no instructions). `state` filters on
    the job's status; `pool` filters on the routing pool (client-side —
    the files backend reports every job as pool "default")."""
    backend = select_backend()
    if backend == "files":
        rows = _files_list(state)
    elif backend == "cli":
        rows = _cli_list(state)
    else:
        rows = _pg_list(state)
    if pool is not None:
        rows = [r for r in rows if r.get("pool") == pool]
    for r in rows:
        _check_keys(r)
    if backend == "files":
        rows = [_strip_lite(r) for r in rows]
    return rows


def get_job(job_id: str) -> dict:
    """One job's full contract row, as `jarvis-jobs show -json <id>`
    shapes it (the spec keeps instructions). Raises JobNotFound when the
    store does not know the id."""
    backend = select_backend()
    if backend == "files":
        row = _files_get(job_id)
    elif backend == "cli":
        row = _cli_get(job_id)
    else:
        row = _pg_get(job_id)
    _check_keys(row)
    return row


def _check_keys(row: dict) -> None:
    missing = [k for k in ROW_KEYS if k not in row]
    if missing:
        raise JobsDBError(
            f"jobsdb: row for {row.get('id', '?')} is missing keys "
            f"{missing} — the contract changed under us")


# ---------------------------------------------------------------------------
# Command line
# ---------------------------------------------------------------------------

def _selftest() -> int:
    """Exercise the files path against scripts/testdata/jobs-fixture."""
    fixture = Path(__file__).resolve().parent / "testdata" / "jobs-fixture"
    if not fixture.is_dir():
        print(f"jobsdb selftest: fixture directory missing: {fixture}",
              file=sys.stderr)
        return 1
    saved = {k: os.environ.get(k) for k in
             ("JARVIS_DATA_DIR", "JARVIS_JOBS_BACKEND")}
    os.environ["JARVIS_DATA_DIR"] = str(fixture)
    os.environ.pop("JARVIS_JOBS_BACKEND", None)
    _reset_caches()
    try:
        if backend_mode() != "files":
            raise AssertionError(
                f"fixture settings must resolve to files, got {backend_mode()}")
        rows = list_jobs()
        ids = [r["id"] for r in rows]
        assert ids == ["selftest-done", "selftest-photo", "selftest-ready"], ids
        assert "selftest-nostate" not in ids, "a job without state.json is skipped"
        for r in rows:
            assert list(r.keys()) == list(ROW_KEYS), (r["id"], list(r.keys()))
            assert "instructions" not in r["spec"], "list rows are lite"
        assert list_jobs(state="ready")[0]["id"] == "selftest-photo"
        assert [r["id"] for r in list_jobs(state="done")] == ["selftest-done"]
        assert len(list_jobs(pool="default")) == 3
        assert list_jobs(pool="brain") == []
        by_id = {r["id"]: r for r in rows}
        assert by_id["selftest-photo"]["affinity"] == "photo"
        assert by_id["selftest-ready"]["affinity"] == "box"
        assert by_id["selftest-photo"]["not_before"] == "2026-12-15T00:00:00Z"
        assert by_id["selftest-ready"]["not_before"] == ""
        assert by_id["selftest-ready"]["created_at"] == \
            "2026-12-14T22:42:56.539864845Z"
        assert by_id["selftest-ready"]["priority"] == 5
        for r in rows:
            datetime.fromisoformat(r["updated_at"].replace("Z", "+00:00"))
        full = get_job("selftest-ready")
        assert "instructions" in full["spec"], "get_job keeps the full spec"
        try:
            get_job("no-such-job")
            raise AssertionError("get_job on an unknown id must raise")
        except JobNotFound:
            pass
    except (AssertionError, JobsDBError) as e:
        print(f"jobsdb selftest: FAIL: {e}", file=sys.stderr)
        return 1
    finally:
        for k, v in saved.items():
            if v is None:
                os.environ.pop(k, None)
            else:
                os.environ[k] = v
        _reset_caches()
    print(f"jobsdb selftest: OK — {len(rows)} rows, keys {','.join(ROW_KEYS)}")
    return 0


def _usage() -> int:
    print(__doc__.strip().splitlines()[0])
    print("usage: jobsdb.py --selftest | list [state] | show <id>")
    return 2


def main(argv: list[str] | None = None) -> int:
    argv = list(sys.argv[1:] if argv is None else argv)
    if argv and argv[0] == "--selftest":
        return _selftest()
    if not argv:
        return _usage()
    try:
        if argv[0] == "list":
            state = argv[1] if len(argv) > 1 else None
            rows = list_jobs(state=state)
        elif argv[0] == "show" and len(argv) == 2:
            rows = [get_job(argv[1])]
        else:
            return _usage()
    except JobsDBError as e:
        print(f"jobsdb: {e}", file=sys.stderr)
        return 1
    for row in rows:
        print(json.dumps(row))
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except BrokenPipeError:
        # `jobsdb list | head` — the consumer closed the pipe; exit quiet.
        devnull = os.open(os.devnull, os.O_WRONLY)
        os.dup2(devnull, sys.stdout.fileno())
        sys.exit(0)