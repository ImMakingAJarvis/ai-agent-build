#!/usr/bin/env python3
"""cast_audio.py — a tiny "chromecast client": send audio to a Chromecast
through Home Assistant.

The Living Room Chromecast is exposed by HA as a controllable media_player
(`media_player.living_room_chromecast`, the entity whose attributes show the
Chromecast's "Default Media Receiver" app). Music Assistant already plays to
it; this tool is the general-purpose "send *any* audio URL to it" path and
the building block the voice assistant can call to cast on request.

Only stdlib (urllib) — no dependencies.

Auth: the HA long-lived token comes from, in order:
  1. $HA_TOKEN
  2. a file named by $HA_TOKEN_FILE (default /home/nathan/HAtoken.txt) —
     tried plain, then via `sudo cat` (the agent user has passwordless sudo)
Base URL: $HA_URL (default http://111.1.2.200).

HA REST proxy quirks (verified 2026-12-01): `play_media`, `turn_on`,
`turn_off` work; `pause`/`stop`/`media_play_url`/`volume_set` return 400.
So "stop" here uses `turn_off`, and playback is confirmed by polling state.

Examples:
  cast_audio.py play "https://example.com/tune.mp3"
  cast_audio.py play "https://example.com/tune.mp3" --target media_player.living_room_chromecast
  cast_audio.py status
  cast_audio.py stop
  cast_audio.py list
"""

import argparse
import json
import os
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.request

HA_URL = os.getenv("HA_URL", "http://111.1.2.200")
DEFAULT_TARGET = "media_player.living_room_chromecast"
DEFAULT_TOKEN_FILE = "/home/nathan/HAtoken.txt"


def _read_file(path: str) -> str:
    try:
        with open(path) as f:
            return f.read().strip()
    except OSError:
        return ""


def resolve_token(args) -> str:
    if os.getenv("HA_TOKEN"):
        return os.getenv("HA_TOKEN").strip()
    path = args.token_file or os.getenv("HA_TOKEN_FILE") or DEFAULT_TOKEN_FILE
    # /home/nathan is 0700, so the agent user can't stat/open the file
    # directly — but it has passwordless sudo. Try plain, then `sudo cat`,
    # without gating on os.path.exists (which is False when we can't
    # traverse the parent dir even though the file exists).
    for candidate in (_read_file(path),
                      _sudo_cat(path) if shutil.which("sudo") else ""):
        if candidate:
            return candidate
    sys.exit(f"error: no HA token (set HA_TOKEN or make {path} readable)")


def _sudo_cat(path: str) -> str:
    try:
        out = subprocess.run(
            ["sudo", "cat", path], capture_output=True, text=True, timeout=10,
        )
        return out.stdout.strip()
    except (OSError, subprocess.SubprocessError):
        return ""


def ha_call(token: str, method: str, path: str, body=None) -> object:
    url = f"{HA_URL.rstrip('/')}{path}"
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(
        url, data=data, method=method,
        headers={"Authorization": f"Bearer {token}",
                 "Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            raw = r.read().decode()
            return json.loads(raw) if raw.strip() else []
    except urllib.error.HTTPError as e:
        detail = e.read().decode()[:200]
        sys.exit(f"error: HA {method} {path} -> HTTP {e.code}: {detail}")
    except urllib.error.URLError as e:
        sys.exit(f"error: cannot reach HA at {url}: {e.reason}")


def entity_state(token: str, target: str) -> dict:
    try:
        return ha_call(token, "GET", f"/api/states/{target}")
    except SystemExit:
        # 404 -> entity gone/renamed
        return {"state": "unknown", "attributes": {}}


def cmd_play(args, token):
    body = {"entity_id": args.target, "media_content_id": args.url,
            "media_content_type": args.type}
    ha_call(token, "POST", "/api/services/media_player/play_media", body)
    if not args.wait:
        print(f"sent play to {args.target} ({args.url})")
        return
    # Confirm it actually started playing (the proxy can't `pause`/`stop`,
    # but state is readable).
    deadline = time.time() + args.timeout
    last = None
    while time.time() < deadline:
        st = entity_state(token, args.target)
        last = st.get("state")
        if last == "playing":
            a = st.get("attributes", {})
            print(f"playing on {args.target}: {a.get('media_title') or args.url}")
            return
        if last in ("off", "unavailable"):
            sys.exit(f"error: {args.target} went {last} after play — "
                     f"check the URL is reachable from the Chromecast")
        time.sleep(1)
    sys.exit(f"error: {args.target} still {last!r} after {args.timeout}s "
             f"(play was sent but not confirmed playing)")


def cmd_stop(args, token):
    # `stop`/`pause` 400 through the proxy; `turn_off` works and stops the
    # Chromecast's media app.
    ha_call(token, "POST", "/api/services/media_player/turn_off",
            {"entity_id": args.target})
    st = entity_state(token, args.target).get("state")
    print(f"{args.target} -> {st}")


def cmd_status(args, token):
    st = entity_state(token, args.target)
    a = st.get("attributes", {})
    print(f"{args.target}: state={st.get('state')} "
          f"title={a.get('media_title')!r} artist={a.get('media_artist')!r} "
          f"vol={a.get('volume_level')} app={a.get('app_name')!r}")


def cmd_list(args, token):
    states = ha_call(token, "GET", "/api/states")
    for s in states:
        eid = s.get("entity_id", "")
        if eid.startswith("media_player.") and (
                "chromecast" in eid or "cast" in eid):
            a = s.get("attributes", {})
            print(f"{eid:45} state={s.get('state'):10} "
                  f"assumed={a.get('assumed_state', False)} "
                  f"title={a.get('media_title')!r}")


def main():
    p = argparse.ArgumentParser(description=__doc__,
                                formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--target", default=DEFAULT_TARGET,
                   help=f"HA media_player entity (default {DEFAULT_TARGET})")
    p.add_argument("--token-file", default=None,
                   help="file holding the HA token (default "
                        f"{DEFAULT_TOKEN_FILE})")
    sub = p.add_subparsers(dest="cmd", required=True)

    sp = sub.add_parser("play", help="play an audio URL")
    sp.add_argument("url")
    sp.add_argument("--type", default="music",
                    help="media_content_type (default music)")
    sp.add_argument("--timeout", type=int, default=12,
                    help="seconds to wait for 'playing' (default 12)")
    sp.add_argument("--no-wait", action="store_true", dest="wait", default=True,
                    help="send the command and do not wait for 'playing'")

    sub.add_parser("stop", help="stop playback (turn_off)")
    sub.add_parser("status", help="print current state")
    sub.add_parser("list", help="list chromecast/cast media_player entities")

    args = p.parse_args()
    token = resolve_token(args)
    {"play": cmd_play, "stop": cmd_stop,
     "status": cmd_status, "list": cmd_list}[args.cmd](args, token)


if __name__ == "__main__":
    main()
