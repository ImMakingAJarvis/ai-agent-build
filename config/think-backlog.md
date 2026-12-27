# Think backlog (idle work)

The idle-work system (docs/idle-work.md) tops up a low-priority queue from
this file. One entry per line, format:

    - <slug>: <one-line description of the thinking task>

The slug becomes the job id `think-<slug>` (kebab-case, unique — the job
store is the claim ledger: a job with that id in ANY status means the
entry is taken). Entries are consumed oldest-first. When the backlog runs
out, the top-up enqueues a daily "refill" think job that brainstorms and
appends new entries, so the loop never dies.

Rules for new entries (the refill job enforces the same bar): concrete,
bounded, closable in one round — the output is a 1–2 page note in
`notes/ideas/<slug>.md`, not code. No secrets, no external side effects.

## Entries

- render-deep-dive: verify which render/GPU-sharing networks actually pay for a 4090 that runs a 27B brain 24/7 (Salad, Vast.ai, Golem, BOINC): setup, VRAM coexistence, realistic $/day, crypto-wallet needs — then update docs/render-network.md with a go/no-go recommendation
- power-economics: model this machine's 24/7 power bill (idle vs think-round vs render loads) from docs/gpu-power-measurements.md — $/month per mode, and what a night of idle work costs vs the heat it provides
- docs-drift-audit: compare docs/ (services, ports, paths, runbooks) against the live stack (jarvis-stack-status, /etc/systemd, compose files) and list every stale statement with its fix
- failed-triage: the ~60 failed agent jobs — categorize the failure modes and recommend requeue / skip / fix-first per category (note only, do not move jobs)
- stack-ideas-5: five project ideas that would make this stack more useful to Nathan and the agent, ranked by value/effort, each with a one-paragraph pitch and a first concrete step
- voice-latency-map: trace the voice-call path (wake -> chat daemon -> engine -> reply, docs/voice-call.md) and map the latency stages; where the biggest cuts would be
- reel-gap: what reel (the Plex clone, repo ImMakingAJarvis/Reel) is missing against its plan — the top three gaps that block a real viewing experience
- backup-audit: what on this box is not backed up anywhere (the repo is on GitHub; what about ~/.local/share/jarvis, notes/, models, HA config, Plane data?) and a minimal backup plan
- dashboard-ops-ideas: five dashboard improvements that would make operating this stack easier (queue, engines, jobs, benchmarks, kanban)
- moe-scout: which currently-released open models would fit the 4090's 24.0 GB at Q4 and beat the current brain (see `brain.model` in config/facts.yaml), and which to bench next with the existing suite
- digest-design: design the ideal morning digest for Nathan — what it should contain, what to cut, how long, in what order — as a spec for scripts/think_digest.py
- ha-automation-ideas: five Home Assistant automations this house could use (jarvis-ha sensors, lights, climate, GE/SmartHQ appliances), each with the trigger and the action
- engine-failover-playbook: the exact recovery path when the Strata brain container dies or refuses connections mid-stack — who detects it, the iGPU-helper fallback, the rollback GGUF, and the steps to bring the brain back without killing a live round (note only)
- prompt-cache-economics: measure how much the engine's prompt cache actually saves across rounds (token ledger + engine metrics) — hit rate, tokens re-billed per day, and whether round spacing or a context edit defeats it
- session-compaction-quality: when a job's context auto-compacts mid-round, what state is lost — read compaction summaries in a few transcripts and judge whether the next round can resume cleanly, and what a good checkpoint should carry
- notification-fatigue: count the Discord DMs/notifications over the last week by type and source, rate signal vs noise, and recommend what to suppress, batch into a digest, or route to the board instead
- think-value-audit: are the think/idea notes in notes/ideas/ actually being read or acted on — cross-reference them against queued jobs, merged PRs and Discord, and recommend which think themes to keep, prioritize, or stop
- engine-cold-start-latency: how long the brain takes to go from container-up to serving-ready (model load, KV alloc, health), what a round that lands mid-load pays, and whether a warm-hold or pre-load policy is worth it
- reboot-readiness: what survives a host reboot and in what order — which of the 33 containers and the four systemd units come back automatically, whether the engine reloads its model, and the manual steps that are currently missing
- job-store-growth: the agent-job store holds ~1500 jobs across states — how big is it on disk, does jarvis-jobs list/search slow as it grows, and what retention or archival policy would keep it fast without losing history
