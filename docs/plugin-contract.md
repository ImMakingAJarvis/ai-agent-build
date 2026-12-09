# Plugin contract

The contract between the loopd daemon and its plugins. Everything loopd
offers a plugin is on its loopback HTTP listener: the REST API and the
event stream.

## What a plugin is

A plugin is a separate process on the box. Its only interface to loopd is
the HTTP API and the event stream — there are no in-process hooks (loopd
does not load plugin code, and a plugin cannot register a callback inside
the daemon), no direct access to the loop's store (jobs, states,
snapshots), and no access to the work queues. A plugin sees loopd's state
only through the GET endpoints and acts on it only through the API.

A plugin authenticates with the daemon's bearer token (see
[Authentication](#authentication)).

## Connecting

The base URL is `http://127.0.0.1:9110` — the listen address loopd serves
on, from its config (`loopd.listen`, `:9110` by default). The `LOOPD_ADDR`
environment variable overrides the configured address: a daemon started
with `LOOPD_ADDR` set listens there instead, so point the plugin at that
address.

`GET /healthz` is unauthenticated and answers `200` while the daemon is
up. Probe it before connecting — it is the cheap check that loopd is
there before the first authenticated call.

## Authentication

Every request carries the daemon's bearer token:

```
Authorization: Bearer <token>
```

The token is the content of the 0600 file the daemon reads at startup
(`loopd.token_file`, `/run/loopd/token` by default). `api.LoadToken`
refuses a file whose mode has any group or other bit set
(`mode&0o077 != 0`): a group- or world-readable token file is a leak, so
the daemon will not start with one.

Only `/healthz` and `/metrics` pass without a token — the liveness probe
and Prometheus scraping must work unauthenticated. Every other path and
method, GET included, answers `401 {"error":"unauthorized"}` with a
missing or wrong token. The comparison is constant-time.
