# host-maintenance-window — reboot debt is accumulating; the maintenance window is the swap bracket plus a post-boot closer

## What I found (2026-12-05)

**What is actually stale** (checked live: apt lists fresh today, `apt-cache policy`, `dpkg -l`):

| Component | Running/installed | Available | Action |
|---|---|---|---|
| Ubuntu point release | 26.04.1 (resolute) | appears current as of 12-05 (re-check at window time) | none |
| Kernel | **running 7.0.0-42; 7.0.0-44 already installed** | 7.0.0-44 (also 38/43 installed, stale) | **reboot only** — the package work is done |
| NVIDIA driver | 595.99.02 | 595.112.07 (13 minor releases behind, same 595 series, resolute-updates) | `apt install` + reboot (or module swap, see option 2) |
| docker.io | 29.1.3-0ubuntu4.1 | same — latest | none |
| Userland | ~178 upgradable (GTK/bluez/apps + third-party repos) | — | `apt upgrade` pre-reboot, no reboot needed on its own |

Periodic upgrades ARE running (dpkg.log shows libc6/man-db upgraded today 06:07;
`APT::Periodic::Unattended-Upgrade "1"`), so userland stays fresh on its own.
What accumulates is **reboot debt**: kernel 44 was installed without a reboot,
and the NVIDIA driver does not auto-upgrade. One reboot pays both off.

**Why the photo window doesn't cover this, and why it is close.**
The photo bracket (docs/brain-swap.md) already has 90% of the machinery:
`jarvis-watchdog maintain <dur>` opens a TTL window *before* anything stops
(brain can never be stranded off), `jarvis-jobs next` skips local jobs whose
engine is down (queue just waits — the job store is files), and the watchdog
re-arms the brain at the deadline "no matter what". Two things change when the
window includes a reboot:

1. **The watchdog dies with the host.** The TTL re-arm cannot fire *during*
   downtime — but the maintain state is a plain file (`$MAINT_FILE`: deadline
   + reason, verified in `scripts/jarvis-watchdog` cmd_maintain) that
   **survives the reboot**. The watchdog comes back with the window still
   active, still skipping brain restarts until expiry. The bracket's
   guarantee transfers across the reboot for free.
2. **The brain comes back on its own.** `jarvis-engine` is
   `restart: unless-stopped`, and `jarvis-stack.service` (enabled, oneshot,
   `After=docker.service`) runs `docker compose up -d` at every boot — which
   re-establishes the desired state, so even an explicitly stopped engine
   starts again after a reboot. The model then takes a few minutes to load
   (`jarvis-swap in` waits up to 15 min for `/health`). So the only thing
   missing is not "get the brain back" — it returns — but **verify the
   kernel/driver actually changed and announce the result**. That is the
   post-boot closer, and it must be *code*, not a model round (no brain
   round can run while the brain is loading).

**Design (option 1, recommended) — one reboot, three phases:**

*Pre-reboot* (last brain round, or an igpu/sonnet round — between rounds,
same invariant as `jarvis-swap out`):
1. `jarvis-watchdog maintain 2h "host maintenance: kernel 44 + driver 595.112.07"`
2. `touch /var/lib/jarvis/resourced.disabled` — suppress the window
   controller's 30s tick across the reboot (it is a host process; it would
   otherwise try to open a photo window into a dead or loading stack).
3. Apply the non-rebootable work now: `apt-get upgrade`, install the driver
   package (DKMS builds modules for all installed kernels pre-boot).
4. Write marker `~/.local/state/jarvis/maint.json` — expected kernel,
   expected driver, reason, plan, t0.
5. Discord notify, then `agent-reboot "maintenance: kernel 44 + driver
   595.112.07"` — the owner-approved path; exit 2 = denied → abort cleanly
   (`maintain off`, rm marker + disabled file; the brain never left).

*Downtime:* everything off; all state in files. Queue untouched.

*Post-boot closer (the only new part)*: a watchdog tick special case (the
watchdog already owns brain restart + Discord escalation; no new unit or
installer): if `maint.json` exists and uptime < 30 min — check `uname -r`
and `nvidia-smi` driver against the marker; wait for brain `/health`; then
`maintain off`, `rm resourced.disabled`, Discord "maintenance complete:
booted 7.0.0-44 ✓, driver 595.112.07 ✓, brain healthy, N jobs waiting",
`jarvis-notes add system`, rm marker. On mismatch (grub fell back to 42,
driver module failed to load) → Discord escalate with the details; the TTL
still bounds the brain, and the first post-boot round's handoff says
"First thing on return: check the maintenance result".

**Failure modes (all bounded):** reboot denied → clean abort, brain never
left; new kernel fails to boot → grub retries the previous kernel (42 stays
installed until the new one is proven — purge 38/42 only after a verified
boot); new driver fails on the new kernel → brain container crash-loops,
watchdog escalates after 3 restarts/hour, owner reverts the package +
reboots; closer never runs → TTL re-arms the brain at the deadline, worst
loss is a stale `resourced.disabled` (no photo windows) noticed by the
watchdog/next round.

## Options

1. **Reboot-based window** (above). ~1 small PR: `jarvis-maintain` prep
   script, watchdog closer special case + marker, docs (brain-swap.md
   section, jarvis-watchdog spec). Reuses the bracket; the reboot pays off
   kernel + driver together.
2. **Driver-only, no reboot**: photo-bracket stop, `apt install`, then
   `rmmod nvidia* && modprobe nvidia` with the brain off and no GPU leases
   out, verify `nvidia-smi`, start the brain. Zero host downtime — but
   riskier (a failed unload strands the GPU until a reboot anyway) and
   leaves the kernel-44 debt. Keep as fallback for driver-only updates.
3. **resourced-driven** (a `maint` window type in the 30s tick): rejected
   as primary — resourced is a host process and cannot span its own death;
   the closer has to live in the watchdog either way. Could still *open*
   the window automatically when stack-status reports debt.
4. **Cadence**: owner-triggered from the 08:00 digest (reboots are
   owner-level; `agent-reboot` asks anyway) + a cheap "reboot debt" line in
   `jarvis-stack-status` (installed-but-not-running kernel, driver behind)
   so staleness is visible in every round prompt. No unattended reboots.

## Recommendation

Build option 1 + option 4's status line. It is small (bash + one watchdog
special case), it reuses every existing guarantee (maintain-first, TTL
re-arm, skip-down-engine, handoff notes), and it turns "the 4090 can never
be taken" into "the 4090 is taken for ~10 min once a quarter, unattended,
with a bounded failsafe". Trigger it when the digest says so; this round's
inventory (kernel 44 waiting, driver 595.112.07) is a ready-made first run.
