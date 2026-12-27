# Progress — chat-1795918219-4739 (think jobs took over while ELR stalled)

## Diagnosis (evidence-backed, COMPLETE)
- Picker ordering is NOT the bug: think = background/-100; `jarvis-jobs next` correctly returns build jobs first (verified live → elr-m4-6c-pin-ha-chat-superagent).
- Actual chain: elr-bm-2-baseline (build, prio 921, driver sonnet, deps elr-bm-1-suite + elr-m0-4-decide-thresholds both done 11-25) was claimed ~11-25 by sonnet, yielded/parked with 45m wake, WAKE FAILED — job summary itself says "the wake after the first park came about two days late (11-25 to 11-27)". Parked again (2/8) at 11-28 00:53:23Z with a 45m wake; wake NEVER fired; still `waiting` ~26h later.
- While in `waiting` (invisible to `next`), everything downstream of it (elr-bm-2b-crush-baseline 908, elr-p-1-pilot 915, M4 split 899-855) was dep-blocked; only ready work = think jobs → loop ran 16 think jobs 11-26 23:19Z→11-27 04:19Z and 8 more 11-28 00:14Z→02:04Z. Smoked gun: agent.log line 33078325 (think-refill-20261126 round) list: 4 ready (kafka-mqtt, elr-bm-2b, elr-p-1-pilot, think-refill), 85 dep-blocked, 3 waiting (elr-bm-2-baseline, kafka-cutover, voice-tts-verify).
- kafka-cutover waiting since 11-22 (second victim of failed wakes; its kafka-mqtt child is dep-blocked).

## Root cause (to confirm in code)
Wake mechanism: internal/agentjob/wait.go — Store.Yield sets j.WaitUntil; Store.Wake wakes only when (all wait_on results recorded) OR WaitDeadline passed (reason WakeTimeout, else ErrWaitOnUnmet). Switchboard (internal/switchboard/switchboard.go, cmd/jarvis-jobs? no — separate container jarvis-switchboard) checkTimeouts(ctx) at line 438: every poll pass, for each waiting job, dl := j.WaitDeadline(); if passed → Wake → on timeout with unmet wait_on it logs "timeout wake %s: %v" (ErrWaitOnUnmet path line 465) — QUESTION: does checkTimeouts still wake on ErrWaitOnUnmet? (Wake() at wait.go:144 wakes on deadline-passed per doc comment; ErrWaitOnUnmet is for results-not-arrived on a result-triggered wake.) Also Run() startup "wakes its job promptly on startup (a restart must not delay a ready wake)".
TO CHECK: (1) WaitDeadline() definition; (2) checkTimeouts ErrWaitOnUnmet branch — does it still write wake record / return job to ready?; (3) whether switchboard container is even running (docker ps), and its log tail for "timeout wake"; (4) whether elr-bm-2-baseline's continuation.json/wait has WaitUntil set at all (maybe the sonnet round's yield didn't pass --wait-until → no deadline → checkTimeouts never fires → waits forever). THIS IS THE LIKELY BUG: yield without --wait-until = no deadline = no timeout wake = permanent stall. Check cmd/jarvis-jobs yield cmd for default deadline (docs say default 2h).

## Fix design (candidate)
(a) Make deadline wakes bulletproof: default --wait-until when unset (check yield cmd); checkTimeouts must wake on deadline even if wait_on unmet (that's the WakeTimeout path — verify); 
(b) Think gate: nextRunnable (cmd/jarvis-jobs/main.go:802) should skip think-tagged jobs when a non-think job is stalled in `waiting` past its deadline (surface on stderr like game-hold);
(c) tests + specs (agent-run.md, jarvis-jobs.md, switchboard spec, docs/idle-work.md).

## Remaining steps (in order)
1. gh pr list --state all (check-first) — NOT DONE YET
2. Read wait.go Wake/checkTimeouts branches (small reads, head/tail)
3. Check elr-bm-2-baseline continuation.json for WaitUntil presence; docker logs jarvis-switchboard | tail
4. Implement fix + tests; go build/vet/test
5. Worktree off origin/main, branch, PR, gh-pr-wait, discord notify, notes, jarvis-notes add done, jarvis-jobs finish chat-1795918219-4739 0
