---
id: web-terminal
name: Web terminal
summary: A terminal for the box in a browser, made for a phone.
group: plumbing
kind: container
status: active
compose: [web-terminal]
units: []
binaries: [cmd/web-terminal]
ports: ["7444 (LAN, HTTPS)"]
health: ""
docs: [docs/services.md]
depends_on:
  - to: dashboard
    why: "/terminal in the navigation sends the browser here"
---

## Purpose

The owner is often on a phone when something needs a command or a sudo
password. This serves xterm.js and connects it to a login shell.

**It grants nothing by itself.** Every shell is an SSH login to the box's own
sshd with the user name and password typed on the page, so it lets in exactly
who SSH lets in. The container has no key, no docker socket and no
capabilities. The dashboard cannot host this: its login is off by default and
it is plain HTTP, which would show the password to the network.

## Interfaces

- `GET /` on :7444: the page. The key bar has Esc, Tab, Ctrl (for the next
  key), ^C and arrows; Paste and Copy open a text box, because selecting text
  in a terminal does not work well by touch.
- `POST /api/login` `{user, password, cols, rows}` answers `{token}`.
- `GET /api/stream`: the shell's output, starting with the last 256 KiB;
  `X-Replay-Bytes` says how much of it is old. One viewer at a time: a new
  stream ends the older one. A NUL goes out every 20 s when the shell is quiet.
- `POST /api/input` (raw bytes), `POST /api/resize`, `POST /api/close`.
- All but login need `Authorization: Bearer <token>`. Every POST must come
  from the page's own origin.

Plain HTTPS requests and not a WebSocket, because iOS has refused `wss://` to
a self-signed certificate even after the page itself was accepted.

A shell nobody watches for 15 minutes ends, so a phone may sleep or change
network and come back. At most 5 shells. Five failed logins from one address
within 10 minutes block that address until those 10 minutes are over.

## Configuration

- `LISTEN_ADDR` (`:7444`), `SSH_ADDR` (`host.docker.internal:22`),
  `SSH_HOST_KEY_FILE` (`/hostkey.pub`, the box's public ed25519 host key: any
  other sshd is refused), `TLS_CERT` / `TLS_KEY` (the voice certificate).

## Data

- Nothing on disk. Passwords are not kept or logged. The log has each login,
  failed login and session end, with user and address, never what was typed.
- The page keeps the session token in the tab (`sessionStorage`) and the user
  name and text size in `localStorage`.
- xterm.js 6.0.0 and addon-fit 0.11.0 (MIT) are copied from npm into
  `cmd/web-terminal/static`.

## Deploy

    docker compose build web-terminal && docker compose up -d web-terminal

A merge does it. A redeploy ends open shells.

## Verify live

    curl -sk https://127.0.0.1:7444/ | grep -c xterm.js     # 1
    curl -sk -o /dev/null -w '%{http_code}\n' https://127.0.0.1:7444/api/stream   # 401

Then open `/terminal` on the dashboard and log in.

## Failure modes

- The browser warns about the certificate the first time: it is self-signed.
  Accept it once per device.
- The page is on the LAN only. Away from home it needs the VPN.
- The box's SSH host key changed: logins fail with "host key mismatch";
  `docker compose restart web-terminal` reads the new one.
