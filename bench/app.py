"""bench/app.py — jarvis-bench service (skeleton).

T2I model benchmark harness: candidate local t2i models (bench/models.yaml)
run over a fixed prompt set (bench/prompts.yaml), blind swipe voting,
per-model metrics. This revision is the skeleton only — compose wiring,
health/status API, SQLite schema, config loader. No generation yet
(later jobs of plan plan-jarvis-model-downloader-1793259146).

Endpoints:
  GET /           -> self-contained HTML status page (model/prompt counts,
                     status breakdown, last run, recent bench images;
                     no external assets, timestamps in the viewer's local
                     zone — same pattern as the art gallery page)
  GET /health     -> 200 {status, service, gpu free VRAM, config} when active;
                     503 {status: disabled} while the kill switch file exists
  GET /api/status -> model/prompt counts, last run state, config load errors
  GET /api/images -> recent generated PNGs in IMG_DIR (name, size, mtime)
  GET /img/{name} -> one generated PNG (basename only, no traversal)

Kill switch (the box's standard boot inhibit, like dashboard.disabled /
agent-run.disabled): touch /var/lib/jarvis/bench.disabled -> the service
idles at boot (no GPU, API 503) until the file is removed; it re-enables
itself within ~30 s of removal without a container restart.

DB:  ~/.local/share/jarvis/bench/bench.db (SQLite, schema created at startup)
Data: /var/lib/jarvis/bench/{imgs,models}  (images / candidate weights)
"""

import asyncio
import os
import re
import sqlite3
import subprocess
import threading
from contextlib import asynccontextmanager
from datetime import datetime, timezone
from pathlib import Path

import uvicorn
from fastapi import FastAPI, HTTPException
from fastapi.responses import FileResponse, HTMLResponse

import config

HOST = os.environ.get("BENCH_HOST", "0.0.0.0")
PORT = int(os.environ.get("BENCH_PORT", "8121"))
DATA_DIR = Path(os.environ.get("BENCH_DATA_DIR",
                               str(Path.home() / ".local" / "share" / "jarvis" / "bench")))
IMG_DIR = Path(os.environ.get("BENCH_IMG_DIR", "/var/lib/jarvis/bench/imgs"))
MODEL_DIR = Path(os.environ.get("BENCH_MODEL_DIR", "/var/lib/jarvis/bench/models"))
KILL_SWITCH = Path(os.environ.get("BENCH_KILL_SWITCH_FILE",
                                  "/var/lib/jarvis/bench.disabled"))
DB_PATH = DATA_DIR / "bench.db"
SCHEMA_PATH = Path(__file__).resolve().parent / "schema.sql"
WATCH_INTERVAL_S = 30  # how soon a removed kill switch re-enables the service

# Shared service state (single process, few requests: one connection + lock).
conn: sqlite3.Connection | None = None
_lock = threading.Lock()
state = {"disabled": False, "config": None}


def is_disabled() -> bool:
    return KILL_SWITCH.is_file()


def init_db() -> None:
    global conn
    DATA_DIR.mkdir(parents=True, exist_ok=True)
    IMG_DIR.mkdir(parents=True, exist_ok=True)
    MODEL_DIR.mkdir(parents=True, exist_ok=True)
    conn = sqlite3.connect(str(DB_PATH), check_same_thread=False)
    with _lock:
        conn.executescript(SCHEMA_PATH.read_text())
        conn.commit()
    print(f"bench: db ready at {DB_PATH}", flush=True)


def gpu_free_vram():
    """Free/total VRAM in MiB. nvidia-smi first (no CUDA context cost),
    torch.cuda.mem_get_info as fallback (same as the art service)."""
    try:
        out = subprocess.run(
            ["nvidia-smi", "--query-gpu=memory.free,memory.total",
             "--format=csv,noheader,nounits"],
            capture_output=True, text=True, timeout=10)
        if out.returncode == 0:
            free, total = out.stdout.strip().splitlines()[0].split(", ")
            return {"free_mib": int(free), "total_mib": int(total)}
    except Exception:
        pass
    try:
        import torch
        if torch.cuda.is_available():
            free, total = torch.cuda.mem_get_info()
            return {"free_mib": round(free / 2**20), "total_mib": round(total / 2**20)}
    except Exception:
        pass
    return None


def load_now() -> None:
    """(Re)load the YAML config into the DB. Errors are collected, not raised."""
    with _lock:
        state["config"] = config.load_config(conn)
    for err in state["config"]["errors"]:
        print(f"bench: CONFIG ERROR: {err}", flush=True)
    print(f"bench: config loaded: {state['config']['models']} models, "
          f"{state['config']['prompts']} prompts "
          f"({len(state['config']['errors'])} error(s))", flush=True)


async def watch_kill_switch() -> None:
    """Re-enable within WATCH_INTERVAL_S of the kill switch file being
    removed. A switch appearing mid-run takes effect at the next restart
    (we never kill a running bench)."""
    while True:
        await asyncio.sleep(WATCH_INTERVAL_S)
        try:
            if is_disabled() and not state["disabled"]:
                print("bench: kill switch appeared; takes effect on next "
                      "start/restart", flush=True)
            elif not is_disabled() and state["disabled"]:
                await asyncio.to_thread(load_now)
                state["disabled"] = False
                print("bench: kill switch removed -> enabled", flush=True)
        except Exception as e:
            print(f"bench: kill-switch watch error: {e}", flush=True)


@asynccontextmanager
async def lifespan(app: FastAPI):
    init_db()
    if is_disabled():
        state["disabled"] = True
        print(f"bench: kill switch {KILL_SWITCH} present -> idling "
              f"(no GPU load, API disabled)", flush=True)
    else:
        load_now()
    watch = asyncio.create_task(watch_kill_switch())
    yield
    watch.cancel()
    with _lock:
        conn.close()


app = FastAPI(title="jarvis-bench", lifespan=lifespan)


# The status page: self-contained (no external assets), same look as the
# art gallery. Fetches /api/status + /api/images; all dynamic text goes
# through textContent / encodeURIComponent (no innerHTML injection).
# Timestamps render via toLocaleString() — the viewer's local zone, never
# raw UTC (owner rule; the art page uses moment, this page stays offline).
BENCH_PAGE = """<!doctype html>
<html>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>jarvis-bench — T2I bench status</title>
<style>
  :root { color-scheme: dark; }
  body { margin: 0; background: #0f1115; color: #e6e8ee;
         font: 15px/1.5 system-ui, -apple-system, sans-serif; }
  header { padding: 16px 22px; border-bottom: 1px solid #262a33;
           display: flex; align-items: baseline; gap: 12px; }
  h1 { font-size: 18px; margin: 0; }
  h2 { font-size: 15px; margin: 22px 22px 8px; color: #c6cbd6; }
  #sub { color: #8b93a7; font-size: 13px; }
  #disabled { margin: 14px 22px 0; padding: 10px 14px; border-radius: 8px;
              background: #3a2a12; border: 1px solid #7a5a1e; color: #f0c36d;
              font-size: 13px; }
  #stats { display: flex; flex-wrap: wrap; gap: 14px; padding: 16px 22px 0; }
  .card { background: #171a21; border: 1px solid #262a33; border-radius: 10px;
          padding: 12px 16px; min-width: 180px; }
  .card .k { color: #8b93a7; font-size: 12px; text-transform: uppercase;
             letter-spacing: .04em; }
  .card .v { font-size: 22px; font-weight: 600; margin-top: 2px; }
  .card .s { color: #8b93a7; font-size: 12px; margin-top: 4px; }
  .chip { display: inline-block; background: #232834; border: 1px solid #2e3442;
          border-radius: 999px; padding: 1px 9px; font-size: 12px;
          color: #c6cbd6; margin: 2px 4px 2px 0; }
  #errors { margin: 14px 22px 0; padding: 10px 14px; border-radius: 8px;
            background: #33161a; border: 1px solid #7a2e35; color: #f0a3a8;
            font-size: 13px; white-space: pre-wrap; }
  #grid { display: grid; gap: 14px; padding: 4px 22px 22px;
          grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); }
  .shot { background: #171a21; border: 1px solid #262a33; border-radius: 10px;
          overflow: hidden; }
  .shot img { width: 100%; display: block; }
  .shot .cap { padding: 6px 10px; font-size: 12px; color: #8b93a7;
               overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  #empty { padding: 36px 22px; text-align: center; color: #8b93a7; }
  footer { padding: 10px 22px 26px; color: #5b6272; font-size: 12px; }
  code { background: #171a21; border: 1px solid #262a33; border-radius: 4px;
         padding: 0 5px; }
</style>
</head>
<body>
<header><h1>jarvis-bench</h1><span id="sub">T2I model benchmark</span></header>
<div id="disabled" hidden></div>
<section id="stats">
  <div class="card"><div class="k">Models</div><div class="v" id="n-models">–</div>
    <div class="s" id="by-status"></div></div>
  <div class="card"><div class="k">Prompts</div><div class="v" id="n-prompts">–</div>
    <div class="s">fixed prompt set (T2I-3)</div></div>
  <div class="card"><div class="k">Last run</div><div class="v" id="run-status">–</div>
    <div class="s" id="run-detail"></div></div>
</section>
<div id="errors" hidden></div>
<h2>Recent bench images</h2>
<div id="grid"></div>
<div id="empty" hidden>No generated images yet — the bench is skeleton +
config; a run fills <code>/var/lib/jarvis/bench/imgs</code>.</div>
<footer>loopback-only review page · <code>/api/status</code> ·
<code>/api/images</code> · <code>/health</code></footer>
<script>
const $ = (id) => document.getElementById(id);
function fmt(ts) {
  if (!ts) return '';
  const d = new Date(ts);
  // Viewer's local timezone; fall back to the raw string if unparseable.
  return isNaN(d.getTime()) ? String(ts) : d.toLocaleString();
}
function text(el, s) { el.textContent = s; }
async function loadStatus() {
  let s;
  try {
    s = await (await fetch('/api/status')).json();
  } catch (e) {
    text($('sub'), 'status unavailable: ' + e);
    return;
  }
  text($('n-models'), String(s.models));
  text($('n-prompts'), String(s.prompts));
  const bs = $('by-status');
  bs.textContent = '';
  for (const [status, n] of Object.entries(s.models_by_status || {})) {
    const chip = document.createElement('span');
    chip.className = 'chip';
    chip.textContent = status + ': ' + n;
    bs.append(chip);
  }
  const run = s.last_run;
  text($('run-status'), run ? run.status : 'never');
  text($('run-detail'), run
    ? '#' + run.id + ' · started ' + fmt(run.started_at)
      + (run.finished_at ? ' · finished ' + fmt(run.finished_at) : '')
      + (run.note ? ' · ' + run.note : '')
    : '');
  const errs = (s.config && s.config.errors) || [];
  if (errs.length) {
    text($('errors'), 'config errors:\\n' + errs.join('\\n'));
    $('errors').hidden = false;
  }
  if (s.disabled) {
    text($('disabled'), 'Service disabled — kill switch file present '
      + '(API answers 503 until it is removed; no restart needed).');
    $('disabled').hidden = false;
  }
}
async function loadImages() {
  let imgs;
  try {
    imgs = await (await fetch('/api/images')).json();
  } catch (e) { return; }
  if (!imgs.length) { $('empty').hidden = false; return; }
  const grid = $('grid');
  for (const it of imgs) {
    const url = '/img/' + encodeURIComponent(it.name);
    const card = document.createElement('a');
    card.className = 'shot';
    card.href = url;
    card.target = '_blank';
    card.rel = 'noopener';
    const im = document.createElement('img');
    im.loading = 'lazy';
    im.src = url;
    im.alt = it.name;
    const cap = document.createElement('div');
    cap.className = 'cap';
    cap.textContent = it.name + ' · ' + fmt(it.modified);
    card.append(im, cap);
    grid.append(card);
  }
}
loadStatus();
loadImages();
</script>
</body>
</html>
"""


@app.get("/", response_class=HTMLResponse)
def root():
    return BENCH_PAGE


@app.get("/health")
def health():
    if state["disabled"]:
        raise HTTPException(status_code=503, detail={
            "status": "disabled", "service": "jarvis-bench",
            "reason": (f"kill switch file {KILL_SWITCH} present; "
                       f"rm it to re-enable (no restart needed)")})
    cfg = state["config"] or {}
    return {
        "status": "ok",
        "service": "jarvis-bench",
        "gpu": gpu_free_vram(),
        "config": {"models": cfg.get("models", 0),
                   "prompts": cfg.get("prompts", 0),
                   "errors": cfg.get("errors", [])},
    }


@app.get("/api/status")
def api_status():
    with _lock:
        n_models = conn.execute("SELECT COUNT(*) FROM models").fetchone()[0]
        n_prompts = conn.execute("SELECT COUNT(*) FROM prompts").fetchone()[0]
        models_by_status = dict(
            conn.execute("SELECT status, COUNT(*) FROM models "
                         "GROUP BY status").fetchall())
        last_run = conn.execute(
            "SELECT id, started_at, finished_at, status, note FROM runs "
            "ORDER BY id DESC LIMIT 1").fetchone()
        cfg = dict(state["config"] or {})
    return {
        "service": "jarvis-bench",
        "disabled": state["disabled"],
        "models": n_models,
        "prompts": n_prompts,
        "models_by_status": models_by_status,
        "last_run": (dict(zip(("id", "started_at", "finished_at", "status",
                               "note"), last_run)) if last_run else None),
        "config": cfg,
        "db": str(DB_PATH),
    }


@app.get("/api/images")
def api_images(limit: int = 60):
    """The most recent generated PNGs in IMG_DIR (newest first)."""
    limit = max(1, min(limit, 200))
    out = []
    for p in sorted(IMG_DIR.glob("*.png"),
                    key=lambda q: q.stat().st_mtime, reverse=True):
        st = p.stat()
        out.append({"name": p.name, "size_bytes": st.st_size,
                    "modified": datetime.fromtimestamp(
                        st.st_mtime, timezone.utc).isoformat()})
        if len(out) >= limit:
            break
    return out


# Basename-safe PNG names only: no path separators, no dot-dot (the same
# rule the art service uses for its gallery).
_IMG_NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]*\.png")


@app.get("/img/{name}")
def image_file(name: str):
    """Serve one generated bench PNG (basename only, no traversal)."""
    if not _IMG_NAME.fullmatch(name):
        raise HTTPException(404, "not found")
    p = (IMG_DIR / name).resolve()
    # Belt and braces: the regex already blocks separators, but make sure
    # the resolved path still lands inside IMG_DIR.
    if p.parent != IMG_DIR.resolve() or not p.is_file():
        raise HTTPException(404, "not found")
    return FileResponse(p, media_type="image/png")


if __name__ == "__main__":
    uvicorn.run(app, host=HOST, port=PORT, log_level="info")
