# watchdog-in-production — 20 days in: core loop stable, logwatch is the noisy part, none of the audit's additions landed

Follow-up to `watchdog-coverage-audit.md` (2026-11-23), evaluated against 20 days of
production: the full `~/.local/state/jarvis/watchdog.log` (6,840 lines, since the
2026-11-05 ship), the escalation state dirs, the script itself, and the snapshot's
container restart times (cross-checked with `docker inspect` exit codes).

## What it actually caught (and fixed)

- **Brain re-arm backstop: 7 restarts, all correct.** Nov 7 (×2, photo-window expiry),
  Nov 10 (×4, GLM sweeps). Every one is "maintenance window expired → brain down →
  restarted". The maintenance-window mechanism is the best-proven part of the stack:
  **130 windows set in 20 days, zero false brain restarts** — not once did it fight a
  window or resurrect a deliberately stopped engine.
- **iGPU helper: 2 restarts** (Nov 8, 3 min apart — flaky, then stable 17 days).
  **Engine container: 2** (Nov 7, Nov 12). **rabbitmq / worker / agent-run: 0** —
  their auto-heal paths have *never* been exercised in production.
- **Since Nov 13: nothing.** No auto-heals, no container crashes anywhere on the box
  (every recently restarted container — chat, engine, dashboard, rabbitmq — shows
  `exit=0, OOMKilled=false`: clean deploy/window stops, not failures the watchdog
  missed). The stack has simply been stable; the snapshot's short "Up" times are
  deploys (e.g. engine recreated 01:52 inside a 54-second "unspecified" window,
  chat re-deployed Nov 24 20:16).

## False positives and noise (the real production problem)

64 Discord notifications in 20 days; ~half were noise:

1. **logwatch text-matching false positives (2 of 23).** The grep for the
   ECONNREFUSED/api_error signature matches *prose in successful result lines*.
   Nov 20 00:17: the `think-reel-gap` round *finished exit 0* but its findings text
   quoted the signature → escalation. Nov 23 06:45: **the coverage audit's own
   summary message** (describing the watchdog) triggered the watcher.
2. **Wrong-diagnosis template (3).** Real `api_error` deaths — "Invalid API key"
   (Nov 20 and Nov 24, same root cause, recurring 4+ days) and "image input not
   supported" (Nov 21) — all got "the engine may already be back", which is the
   ECONNREFUSED hypothesis and is wrong for key/capability errors.
3. **"expected" DMs (6–7).** "rounds are dying on Connection refused while the
   engine is in a maintenance window — **expected**" — it DMs the owner that
   something expected happened.
4. **engine_ct spam (25 in 23 h, Nov 5–6).** A real, escalation-only state
   (container up, no network) re-DM'd hourly because dedup is 1 h — an
   unrecoverable state needs backoff, not hourly re-screaming.

## What went undetected

Honest answer: **none of the audit's silent-stall classes actually fired in this
window** — no unwatched container died, no round hung (queue flowing, 486 done),
no disk event (222 GiB free). What *did* slip through:

- **The watchdog itself, twice.** "watchdog starting" appears 3× in the log:
  initial ship (Nov 5), **Nov 8 05:03** and **Nov 25 01:39** — two in-production
  process deaths, both self-healed by systemd `Restart=always` within ~10 s
  (zero impact; cause unrecorded — the journal rotated). This converts audit
  option 4 from theoretical to observed. A *hung* loop (no timeouts on
  docker/systemctl calls) would not be caught even by systemd — that is exactly
  what the proposed heartbeat line is for.
- **Credential rot.** The cloud API key died twice (Nov 20, Nov 24); the gh token
  401'd (known, worked around with `ghapp-token`). Nothing probes token validity;
  the only detection is a round dying, reported by logwatch with the wrong template.

## Did the audit's minimum probe additions land?

**No.** Script unchanged since `3c69a86` (pre-audit; still 6 checks: brain, iGPU,
engine_ct, rabbitmq, worker, agent-run). No `check_resourced`/`check_switchboard`,
no stuck-round or disk probe, no heartbeat line, no meta timer in `systemd/`, no
`health:` target in `specs/jarvis-watchdog.md`, no open PR. Expected — think jobs
ship notes only, and the 08:00 digest is the channel that turns one into a job;
nothing has been queued yet.

## Options / next steps

1. **Ship audit options 1 + 4** (resourced + switchboard checks; meta-watchdog
   timer with the 15-pass heartbeat) — option 4 is now the only gap with
   production evidence (2 real deaths).
2. **Logwatch cleanup** (new, driven by this data): match deaths on the result
   record (exit/`terminal_reason`), not on quoted prose; split ECONNREFUSED vs
   api_error templates; back off dedup for unrecoverable states (1 h → 6 h); stop
   DM-ing "expected". ~30 lines, removes most of the ~50 % noise.
3. **Stuck-round + disk probes** (audit 2–3): no incident yet, but cheap — fold
   into the same PR as 1.
4. **Credential-freshness probe** (new): cheap validity check on the cloud key /
   gh token, escalate on expiry — catches the recurring api_error class at the
   source. Separate PR (touches credentials).

## Recommendation

One PR = audit options 1–4 **plus** the logwatch fixes (#2 above): same script
shape (one check + one escalate key each), keeps the single Discord alert path, and
the log evidence says the noise fix is as important as the new coverage — half of
what Nathan has been DM'd about in 20 days was noise. Defer the credential probe
(#4) to its own small follow-up.
