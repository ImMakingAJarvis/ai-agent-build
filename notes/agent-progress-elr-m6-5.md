# Progress: elr-m6-5-devices-poststeps (split ELR-58 into cards)

Updated: 2026-12-02 (context guard ~76% — this file is the resume point)

## State
- Worktree `.wt-elr-m6-5`, branch `elr-m6-5-split` @ 15cc99c (tip of origin/epics/ELR-1), clean.
- task-runner checked via journalctl: last activity Dec 01 (ODO-1 cards, all done/failed) — NO Plane card In Progress. Gate clear.
- Plane: ELR-58 → In Progress move launched in background (job baqw2guoy, /tmp/plane.py; 429 storm possible — check its output; if it died, re-run `cd /tmp && python3 plane.py state ELR 58 "In Progress" "..."`).

## Decisions (design of the split; rules not in the plan text are mine)
- 9 cards m6-5a..i replace the `m6-5-devices-poststeps` stub in docs/runtime/tasks.json (same pattern as m6-4a..h).
- m6-5a registry Device type + Model.Device + File.Devices + DeviceByID + validate (deps m6-1a/m6-1b)
- m6-5b loop DeviceSet + Deps.Devices + backendFor(model) + tick uses per-job backend (deps m6-5a, m6-1c)
- m6-5c modelSuspended(model): suspend parks only that model's tasks when devices registered (deps m6-5b, m6-2b, m6-2c)
- m6-5d cmd/loopd/devices.go devicesFromRegistry + main.go wiring (deps m6-5a/b, m6-2k, m6-4d)
- m6-5e config/models.yaml: gpu(11434,2 slots)/igpu(11435,1 slot) + device: on brain + helper (deps m6-5a, m6-1f, m6-1g)
- m6-5f envelope PostStep string `json:"post_step,omitempty"` in internal/queue/message.go (v1 byte-compat)
- m6-5g capworker runPostStep: shell cmd after main step in OutDir, 5min bound, Data["post_step"], non-zero → ResultError (deps m6-5f)
- m6-5h docs+specs card (specs/loopd.md, specs/worker.md, docs/runtime/agent-loop.md, docs/runtime/suspend.md, docs/event-driven.md)
- m6-5i gate live (sonnet): brain task requests image w/ post_step "ls -l", iGPU task runs inside the window, task resumes with path+context → measurements.md "## Devices, continuations and post-steps (M6.5)"
- "Continuations" read as: task's resume-with-context across the window + other devices keep ticking (m6-5c + gate).

## Next steps (exact)
1. Write /tmp/m65-cards.json (the 9 task objects) — cards drafted in conversation.
2. Splice: python — load .wt-elr-m6-5/docs/runtime/tasks.json, replace the m6-5-devices-poststeps stub (in place, keep order) with the 9 cards, dump indent=2 + trailing newline.
3. Validate: ids unique, deps exist, no cycle, count 170. If a tasks.json validator test exists (grep -l 'tasks.json' --include='*_test.go'), run it.
4. git add docs/runtime/tasks.json && commit "docs: split ELR-58 (M6.5 devices, continuations, post-steps) into cards m6-5a..i" + Co-Authored-By: Claude Code <noreply@anthropic.com>
5. git fetch origin main; attempt `git rebase origin/main` — if conflicts beyond tasks.json are mechanical (agentjob/store.go, jarvis-jobs next_test, voice_service.py — union/keep-both), resolve; else `git rebase --abort` and push without rebase, note "rebase left for the epic owner" in board comment.
6. git push origin elr-m6-5-split:epics/ELR-1 (plain push works; gh CLI needs GH_TOKEN=$(ghapp-token)).
7. Check baqw2guoy output (In Progress move). Then background: `cd /tmp && python3 plane.py done ELR 58 "done: split M6.5 into cards m6-5a..i (commit <sha>)"`.
8. jarvis-discord notify --item ELR-58 "M6.5 split into cards m6-5a..i on epics/ELR-1 (<short sha>)" — verify delivery via API if silent is suspicious; never blindly re-run.
9. Append section to /home/agent/ai-agent-build/notes/conversations/agent-2026-12-02.md (MAIN tree; never commit notes).
10. jarvis-notes add done "split ELR-58 M6.5 into cards m6-5a..i on epics/ELR-1" --job elr-m6-5-devices-poststeps
11. jarvis-jobs finish elr-m6-5-devices-poststeps 0
