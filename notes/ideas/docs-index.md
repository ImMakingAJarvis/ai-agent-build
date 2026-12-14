# docs-index — one-page map of docs/ (93 files, no index)

## What I found

- 93 `.md` files (53 top-level + 40 in subdirs), **no README or index**.
  `system-frame.md` ("the whole Jarvis in one document") is a narrative and
  links only 11 of the 93 — it is not a map.
- Three generations are mixed in one flat directory:
  1. **Current** — reference/runbook/live-plan docs, most touched Nov 17–27.
  2. **Legacy chat-era** — Oct 21–29 one-off evaluations, decision records,
     and the `docs/jobs/` chat-era job specs (C/D/E/H/J0/J1/N/Q1/R/S — all
     delivered; history only).
  3. **Dated one-off captures** — test results, log tails, diagnoses,
     incidents, benchmark sweeps. Several filenames already carry their date;
     most do not (the date is in the first line only).
- Subdirs: `benchmarks/` (19, all dated results), `jobs/` (11 legacy specs),
  `reel/`, `work-board/`, `nobrakes/`, `evals/`, `notes/seed/`.
- **HA docs are not in docs/** — `ha/README.md` at repo root is the HA
  reference (headline sensors). A docs index should say so.
- Kafka has exactly one doc (the migration plan).

Legend: **● current** (reference / runbook / live plan) · **◐ legacy**
(chat-era, superseded but true) · **○ capture** (dated one-off artifact).

## The map

### Agent loop (how rounds work)
| doc | | what |
|---|---|---|
| system-frame.md | ● | whole system in one doc (narrative; links 11 docs) |
| agent-run.md | ● | coding-round loop |
| agent-jobs.md | ● | queue as source of build work |
| event-driven.md | ● | queues, flows, mailboxes, reviewer flow (40K) |
| scheduled-work.md | ● | cadence queues |
| idle-work.md | ● | think jobs |
| context-window.md | ● | context guard tiers |
| agent-notes.md · conversation-notes.md · agent-claude.md | ● | note conventions + the agent's own CLAUDE.md |
| plane-to-queue.md | ● | board → queue → merged code |
| superagent.md · remote-capworker.md | ● | Plan §3.8 / §3.9 build docs |
| pr-review-build-plan.md | ● | reviewer flow (EVB-36), 55K |
| github-access.md | ● | gh/token model |
| docs/jobs/* (11) | ◐ | chat-era job specs, all delivered |
| docs/notes/seed/chat-schedules-work.md | ◐ | seed note |

### Brain / engine
| doc | | what |
|---|---|---|
| local-brain.md | ● | brain on llama.cpp (stage 2) |
| brain-swap.md | ● | photo-window runbook |
| igpu-model-handler.md | ● | iGPU helper (adopted 10-28) |
| art-model.md | ● | Z-Image-Turbo photo gen (8120/8121) |
| worker-moe-incident-2026-11-04.md | ○ | incident (referenced by CLAUDE.md — keep) |
| engine-choice.md | ◐ | 10-22 decision: llama.cpp won |
| qwen-always-on-evaluation.md · thinking-comparison.md | ◐ | 10-21 evals, pre-3.8 |
| freetoken-runner.md · cursor-local-model.md | ◐ | one-off experiments |
| art-model-options.md | ◐ | options survey → superseded by art-model.md |
| q1-2-smoke-test.md · moe-benchmark.md | ○ | 10-23 one-offs |

### Voice / chat
| doc | | what |
|---|---|---|
| voice-call.md | ● | call-mode VRAM takeover (11-18) |
| voice-channel-design.md | ● | own-channel build-out (kanban epic, 12 tasks) |
| mobile-chat-app.md | ● | jarvis-chat PWA |
| phase4-voice-ha-log-capture.md · phase4-wake-test-error-light-capture.md | ○ | 10-27 captures |
| openwakeword-test-results.md · openwakeword-vpe-confirmation.md · wakeword-pulse-then-stop-diagnosis.md | ○ | 10-23→29 wake-word work |
| voice-test-results.md · wake-latency-measurements.md · discord-latency.md | ○ | 10-23 measurements |
| glados-branch-check-2026-10-27.md · runner-log-capture-2026-10-26.md · runner-log-tail-2026-10-27.md · runner-spinup-die-diagnosis.md · e2e-event-flow-gate-2026-11-12.md | ○ | captures/diagnoses/transcript |

### Kafka
| doc | | what |
|---|---|---|
| kafka-migration-plan.md | ● | RabbitMQ→Kafka, "plan, not started" (11-21) |

### Reel
| doc | | what |
|---|---|---|
| reel/decisions.md · reel/jellyfin-baseline.md | ● | Gate-1 decisions + P0 baseline (active series) |

### HA / home
| doc | | what |
|---|---|---|
| ha/README.md (repo root, **not in docs/**) | ● | headline sensors, HA notes |
| lg-oled-tv-privacy-audit.md | ● | TV privacy audit plan (11-21) |
| render-network.md | ● | earn-the-power-draw decision doc (11-18) |

### Ops / runbooks
| doc | | what |
|---|---|---|
| services.md | ● | what runs on the box |
| dashboard.md · discord.md | ● | dashboard (:8080) · Discord bot |
| docker-nvidia-setup.md | ◐ | 10-23 install note (still true) |
| gpu-power-measurements.md · model-load-time-measurements.md | ○ | 10-23 one-offs |

### Work board / evals / NoBrakes
| doc | | what |
|---|---|---|
| work-board/NOTES.md · work-board/PLAN.md | ● | Plane board standard (referenced by CLAUDE.md) |
| evals/capability-choice.md | ● | EVB-34 Phase-5 measurement |
| nobrakes/redis.md · nobrakes/safety.md | ● | NoBrakes reference (6/6 built) |

### docs/benchmarks/ (19 files — all ○ dated results)
GLM-5.3-flash + Qwen3.8-27B/Flash-Next VRAM sweeps (plan + 100/150/200/
250/300mb steps), q6-vs-q4 64K, whisper + VLM benchmarks, MoE 128K suite
plan, and `resume-vs-continuation.md` (EVB-18 measurement, 11-09 — the one
file here that a current round might actually consult).

## Options

1. **Static `docs/README.md`** — ship the map above as a one-page index,
   hand-maintained. Drifts when docs are added; mitigate by adding
   "link it in docs/README.md" to the PR checklist (docs-only PR, cheap).
2. **Generated index** — script scans first lines + mtimes, renders the
   README. Uncurated: it cannot tell ● from ○, so it only works with
   option 3's frontmatter; more moving parts for a 93-file set.
3. **Status frontmatter** — add `status: current|legacy|capture` to each
   doc (one PR per subsystem), generate the index from it. Most robust
   long-term; highest one-time cost, and the status is already knowable
   from the date in line 2 of almost every doc.
4. **Move the captures** — relocate the ~20 ○ files (runner logs, phase4
   captures, one-off measurements, GLM sweeps) to `docs/archive/YYYY-MM/`.
   docs/ shrinks to ~70 files, mostly ●; captures stay one `ls` away.

## Recommendation

**Option 1 + light 4.** Ship `docs/README.md` with this exact map (small
docs-only PR), and adopt the convention that new dated one-off artifacts go
to `docs/captures/<YYYY-MM-DD>-<slug>.md` instead of the top level. Skip
options 2/3 for now — at 93 files human curation still wins; revisit the
frontmatter route only if the set passes ~150 or two rounds in a row can't
find a doc.
