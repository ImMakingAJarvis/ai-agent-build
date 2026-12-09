# Runtime measurements

## Save, restore, re-prefill

| prompt tokens | snapshot MB | save s | restore s | re-prefill tokens/s |
|---|---|---|---|---|
| 8001 | 589 | 0.13 | 0.16 | 3061 |
| 31996 | 1012 | 0.34 | 0.21 | 2811 |
| 100203 | 2212 | 3.24 | 0.36 | 2143 |

snapshot_min_tokens: 900

prefill time = tokens / rate; snapshot cost = save s + restore s; above snapshot_min_tokens a snapshot is cheaper than re-reading the prompt (linear interpolation between sizes).
The engine reads only its --slot-save-path, so the RAM tier is made by pointing that path at tmpfs (M7.1: host /dev/shm/jarvis-slots, seen in the containers as /var/lib/jarvis/slots-ram, the durable copy kept in /var/lib/jarvis/slots); the live numbers are in "Snapshot tiers (M7.1)".

Measured 2026-11-25 on the live brain (slot 0, unified 128K KV, q4_0 cache) by `scripts/measure_slots.sh`; no other job was running during the run and none started. The smallest size measured (8000 tokens) already favours a snapshot (prefill 2.6 s vs 0.29 s save+restore), so 900 is extrapolated: save+restore is about 0.3 s at small sizes, which prefill matches at about 900 tokens. Save of the 100K snapshot (3.24 s) is the slow part; restore stays under 0.4 s.

## Engine behaviours

Measured 2026-11-25 on the live brain (llama.cpp `b1-7170cad4d`, `--parallel 2 --ctx-size 131072 --kv-unified --jinja`, q4_0 KV). Scripts were throwaway Python over `localhost:11434`; no other job (no `plane-run_task-*`) was running before, during or after, so nothing was repeated. `jarvis-engine` was restarted once for (c) inside a maintenance window and is healthy.

| | Question | Answer | Command / request |
|---|---|---|---|
| (a) | How is the 131072 context shared between slots with `--kv-unified`? | One pool, no per-slot split. A single slot can use nearly all of it: a 122,223-token prompt ran on slot 0 (61 s prefill, then a repeat was 4 tokens evaluated). A prompt over 131072 is rejected with HTTP 400 `exceed_context_size_error` (236,909 tokens tried). When both slots together exceed the pool the newer request still succeeds but the other slot's cache is dropped: slot 1 took a 59,975-token prompt while slot 0 held 122K, then repeating slot 0's prompt re-evaluated all 122,223 tokens (cache_n 0) and repeating slot 1's re-evaluated all 59,975. No error, just lost reuse. | `POST /completion {"prompt":P,"id_slot":0,"cache_prompt":true,"n_predict":4}` with P of 122K tokens, then P2 (60K) with `id_slot:1`, then each again; read `timings.cache_n` / `prompt_n`. |
| (b) | Request with no `id_slot`: which slot? | Slot 0 cached, slot 1 idle: an unrelated prompt landed on slot 1 (the empty one), cache_n 0. Both cached, unrelated prompt: it landed on slot 0, the least recently used (filled first); the other cache stays. A prompt that shares a prefix goes to the slot holding that prefix (1389 of 1394 tokens cached, either slot). | Erase both (`POST /slots/N?action=erase`), seed slot 0 with `id_slot:0`, then `POST /completion` with no `id_slot`; read `id_slot` in the reply. Repeat with both seeded. |
| (c) | Does a slot-0 snapshot restore after `docker restart jarvis-engine`, and into slot 1? | Yes to both. A 5,830-token snapshot (578 MB) saved from slot 0 (122 ms) restored after the restart into slot 1 (161 ms) and into slot 0 (166 ms); in each case the same prompt then evaluated 4 tokens with 5,823 from cache. The file lives in the `--slot-save-path` bind mount. | `POST /slots/0?action=save {"filename":"elr3-test.bin"}`; `docker restart jarvis-engine`; `POST /slots/1?action=restore` and `/slots/0?action=restore`; resend the prompt with the same `id_slot`. File removed afterwards. |
| (d) | After a client disconnect mid-generation, is the prompt still cached? | Yes. A 5,837-token prompt streamed on slot 0 with `n_predict 2000` and the connection closed after 5 chunks; the slot was idle at once, and the same prompt with `cache_prompt:true` evaluated 4 tokens (cache_n 5,833). | `POST /completion {"stream":true,"id_slot":0,"n_predict":2000,"cache_prompt":true}`, close after 5 `data:` lines, poll `GET /slots` for idle, resend the prompt. |
| (e) | Is earlier reasoning kept in the prompt on turn two, and is the cache reused? | Yes to both, when the client sends it back as `reasoning_content` on the assistant message. The rendered prompt (`POST /apply-template`) contains the `<think>…</think>` block of turn one (626 chars); without the field it is dropped (442 chars). Turn two evaluated 16 prompt tokens with 142 cached (`prompt_tokens_details.cached_tokens` 142 of 158). | `POST /v1/chat/completions` turn 1 (the reply has `message.reasoning_content`), then turn 2 with the assistant message carrying `content` and `reasoning_content`; compare `timings`. |
| (f) | Two tools, a prompt needing both: two `tool_calls` in one message? | Yes. One assistant message with two `tool_calls` (`get_weather {"city":"Paris"}`, `get_time {"city":"Tokyo"}`), `finish_reason` `tool_calls`; `reasoning_content` is a separate field and `content` is empty. The streamed version carries both calls as deltas and ends with `finish_reason:"tool_calls"` and `[DONE]`. Raw replies: `fixtures/toolcalls.json`, `fixtures/toolcalls.sse`. | `POST /v1/chat/completions` with the two tools, `temperature 0`, once with and once with `"stream":true`. |

Decision 4 is not affected: (c) restore-after-restart and (d) are both yes.

## Reload time

Seconds from `docker start jarvis-engine` until `GET 127.0.0.1:11434/health` returns 200, after `docker stop jarvis-engine` and a 10 s wait (weights in the OS page cache):

| run | seconds |
|---|---|
| 1 | 3.85 |
| 2 | 3.81 |
| 3 | 3.83 |

mean: 3.83 s

mlock flag: yes

`llama-server --help` lists `--mlock` (force the model to stay in RAM) and `--mmap`/`--no-mmap`; the brain does not pass `--mlock`. Measured 2026-11-25 inside a maintenance window; no `plane-run_task-*` job was running before or after the three runs, so none was repeated.

## Decisions

Decision: snapshot_min_tokens = 900
Decision: slots share context = yes
Decision: unpinned requests are unsafe = yes
Decision: snapshots survive restart = yes
Decision: cancel keeps prompt cache = yes
Decision: keep reasoning in history = yes
Decision: min_residency_seconds = 80
Plan status: continue

Basis: 900 tokens is the measured break-even (save+restore about 0.3 s against 2100-3000 tokens/s prefill). Slots share one KV pool (a) and an unpinned request lands on the least recently used slot and can evict its cache (b), so every caller pins a slot. Restore works after a restart and into either slot (c); a cancelled request keeps its prompt cache (d); sending `reasoning_content` back keeps the cache hit (e). Mean reload is 3.83 s, 20 times that is 76.6 s, rounded up to 80.

## Queue page

- 2026-12-08, card m5-6r (epic branch 003929a; loopd image rebuilt 17:40 local and restarted): gate FAIL at step 3 — `POST /v1/queue/order` → 409 because the live loop consumed probe tasks gate-a/gate-b before the pin; root cause: loopd runs in a private PID namespace (no `pid: host`, unlike the chat service), so `Store.LocalRunning()` — the ELR-118 gate in `Loop.Step` that keeps the loop quiet while a live local round runs — never sees agent-run's host PID and is always false. Page: in-container `GET /ui/queue` → 200 in 167 ms, Backlog section rendered (ready list empty after the probe tasks were cleaned up). LAN `GET http://111.1.2.27:9110/ui/queue` → connection refused (published on 127.0.0.1:9110 only; the page is loopback-only by design per specs/loopd.md until the guard gains a trusted-proxy rule).

## Resource swap with suspend (M6.3)

**NOT VERIFIED LIVE.** The gate run on 2026-12-08 (card m6-3g-gate-live)
failed at the first step: `jarvis-swap out` did not suspend the loop, so
the brain went down with the loop task still `ready`. Nothing below proves
the suspend/restore path on the real engine.

Deploy: `scripts/install_resourced.sh` and `scripts/install_agent_run.sh`
run from `origin/epics/ELR-1` (a98f85c, already on main's tip). The
installed `jarvis-swap` contains `loopd_call`; the resourced log line
`swap window controller wired` shows `min_residency=3m0s`.

| Measure | Value |
|---|---|
| Suspend seconds | none — `loopd_call` never reached loopd |
| Task parked with a snapshot | no (stayed `ready`, no snapshot) |
| Engine container down during the window | yes |
| `swap out` (brain stop → art+bench healthy) | 22 s |
| Out-to-in seconds (`out` complete → `in` start) | 14 s; brain `/health` 200 about 12 s after `in` started |
| Restore seconds / `loopd_snapshot_restores_total` | not measured (stayed 0) |
| Loop task finished | no |
| `min_residency` hold seen | not run (no photo work queued; the loop gate failed first) |

Why it failed: `scripts/jarvis-swap` defaults `LOOPD_TOKEN_FILE` to
`/run/loopd/token`, a path that exists only inside the loopd container.
The host has no such file, so `loopd_call` logged "loopd not reachable —
no loop tasks to park" and returned 0 — the designed soft-fail for "loopd
optional" — and the brain was stopped anyway. The host copy of the token
is `~/.local/share/jarvis/secrets/loopd-token` (the file compose mounts
into the container). resourced runs `jarvis-swap` without
`SWAP_LOOPD_TOKEN_FILE`, so the owner's path has the same gap. Fix needed
before the gate re-runs: default the token file to the host path (and
update specs/loopd.md, specs/resourced.md), or have the install script set
`SWAP_LOOPD_TOKEN_FILE`. Also note that a missing token file is treated as
"no loopd", which hides this misconfiguration when loopd is up.

Second observation: with the task `ready` and the brain back, loopd did
not tick it (`loopd_idle_while_ready_seconds_total` rose, ticks stayed at
6) while this round's job was running; the gate needs a moment with no
agent round in flight (specs/loopd.md, ELR-118).

The brain was brought back with `jarvis-swap in` (a second `in` was
needed to clear the window marker after the first one's API check ran
while the model was still loading). Stale marker from 2026-12-03 (a voice
window that never closed) was overwritten and cleared by this run.

## Unified memory budget (M7.3)

NOT VERIFIED LIVE: the box is not running the M7.2 tiers, so the unified budget cannot be exercised. Round 2026-12-08 (card m7-3i-gate-live), nothing deployed and `config/runtime.yaml` unchanged.

Evidence (checked 2026-12-08 08:15 PST):
- `docker inspect jarvis-engine`: up 8 h, started with `--slot-save-path /var/lib/jarvis/slots` and mounts only `/var/lib/jarvis/slots`; `docker-compose.yml` (line 183, 197) wants `/dev/shm/jarvis-slots:/var/lib/jarvis/slots-ram` and `--slot-save-path /var/lib/jarvis/slots-ram`. The engine was never recreated with the tmpfs tier, so `/dev/shm/jarvis-slots` is empty and snapshots go straight to disk.
- `docker inspect jarvis-loopd`: image built 2026-12-08 01:52 PST (before m7-3h); its `/etc/jarvis/runtime.yaml` is bind-mounted from the old worktree `.wt-elr-m6-4g` (no `snapshot` or `memory` keys, `engine.slot_dir` default). It has no unified budget.
- `--mlock` is absent from the brain's real startup args, so `engine.mlock` would be `false` (and `memory.lock_weights` must stay off or the start log warns).
- Deploying loopd from the epic config alone would point `engine.slot_dir` at `slots-ram`, a path the running engine does not have, and break loop snapshots. Recreating the engine is forbidden this round (the brain serves the rounds).

Results not obtained: cap (planned 18000 MB), usage bytes before/after, evicted snapshot name, sha256 match, the `unified memory budget cap=18000MB mlock=...` start line, loopd image build time for the new image.

The weight path is unit-tested (`TestLedgerSwapsResident`, card m7-3h); a live weight eviction needs a real model swap and is out of scope for this gate.

Verifying round needs: the brain's swap window (or a deliberate engine recreation by `docker compose up -d engine` between rounds) so the engine mounts the tmpfs tier, then `scripts/install_loopd.sh` from epics/ELR-1 with `memory.cap_mb: 18000` and `engine.mlock: false`, then steps 2 and 3 of the card.

## Snapshot tiers (M7.1)

NOT VERIFIED LIVE: step 5 (miss: delete both copies, resume, task re-prefills and finishes) and a same-size RAM-versus-disk timing. A loop task that keeps ticking could not be had after the first probe: the engine answered `HTTP 400 "All non-assistant messages must contain 'content'"` (see Bugs found). Steps 1–4 ran live on the box; their numbers are below. A verifying round is queued for step 5.

Run 2026-12-08, loopd built from `epics/ELR-1` (worktree `.wt-elr-m7-1m`, ad97d87), against the live brain (never restarted this round).

- **Step 1, install.** `scripts/install_loopd.sh` with `COMPOSE_PROJECT_NAME=ai-agent-build` (without it a worktree directory makes a second compose project and `/jarvis-loopd` collides). loopd image build: 18 s with `--no-cache` (15 s for the first, cached build including install). `/var/lib/jarvis/slots-ram` is tmpfs in both containers. Engine mount line: `/dev/shm/jarvis-slots -> /var/lib/jarvis/slots-ram (bind)`.
- **Task id.** `task-1796757190-29e8340b` (probe 1: reads of `specs/loopd.md` in 200-line steps, about 4,400 prompt tokens by step 4). Probes 2–6 (`task-1796757441-7adb5915`, `-1796757589-4103569f`, `-1796757873-1f02699f`, `-1796758194-5d10a3a8`, `-1796758481-87ab9092`) failed or never ticked; no step number comes from them.
- **Step 2, save and write-behind.** Forced suspend took 1.27 s. A 2,277,247,636-byte `.bin` was in `/dev/shm/jarvis-slots` at 11:13:25.8 and in `/var/lib/jarvis/slots` at 11:13:26.66 (0.9 s later, inside the 5 s limit). sha256 identical on both: `377487a0e0ef83a3895df47593cfcd76c6f49cb29fd0bd64469f8b38bb783a29` (sha256 match: yes). `loopd_snapshot_writebehind_copied_total` 0 → 1, `loopd_snapshot_writebehind_pending` back to 0.
- **Step 3, RAM restore.** `loopd_snapshot_tier_restores_total{tier="ram"}` 0 → 1, seen 3.47 s after the resume call (includes the next tick's start). Engine `llamacpp:prompt_tokens_total` 449412 → 449550, +138 tokens against a 4,374-token context: the prompt was not re-read.
- **Step 4, disk restore.** Second snapshot, 3,545,306,408 bytes: suspend 1.9 s, on disk with matching sha256 (`d3c3359c7537efb5f1b73a05ab08ef53fe22440efbfcac6d1b5a499d370c0370`, sha256 match: yes) within 4.7 s of the suspend. After `rm` of the RAM file only, resume: `tier="disk"` 0 → 1, seen 2.15 s after the resume call; prompt tokens unchanged (449899); the task went on (status ready).
- **Step 5, miss.** Not verified (see above). The counter `loopd_snapshot_tier_misses_total` reads 1 at the end of the round, but no finishing task is attributable to it.
- **Step 6, restore seconds.** RAM 3.47 s (2.28 GB), disk 2.15 s (3.55 GB). Not like-for-like: both are resume-call-to-metric times and include tick start, and the sizes differ, so no RAM-versus-disk conclusion is drawn. For reference, the table in `## Save, restore, re-prefill` has engine restore alone at 0.36 s for 2,212 MB.
- **Metrics used:** `loopd_snapshot_tier_restores_total{tier="ram|disk"}`, `loopd_snapshot_tier_misses_total`, `loopd_snapshot_writebehind_copied_total` (plus `loopd_snapshot_writebehind_pending`).
- **Cleanup.** Test tasks set `failed`, their `.bin` files removed from both tiers; brain `/health` 200; older `.bin` files untouched.

### Bugs found

- `internal/agentjob/loopops.go` `Store.Ops` skips `.tmp`, `.log` and `.exit` but not `.full` (overflow output of a large op, e.g. a 105 KB search). `Resume` then fails with 500 `invalid character '/'` through `openOps`. Worked around by moving the file out of the ops directory.
- `runtime/engine/engine.go` `Content string json:"content,omitempty"` drops `content` from a tool message with empty output (e.g. `sleep 20`), and the engine answers 400 "All non-assistant messages must contain 'content'". Probe 1 ended `failed: model gave 3 unusable replies in a row` this way. Probes 3, 5 and 6 also got 400s on their first ticks with a single saved message; that cause is not found.

Verifying round needs: the two fixes above (or a task whose tool outputs are never empty), then run steps 2–5 on one task with the same snapshot size for the RAM and disk timings.

## Task trees (M8.1)

Run 2026-12-08 11:51–11:53 PST (card m8-1g-gate-live), loopd built from `epics/ELR-1` at 085666d (worktree `.wt-elr-m8-1g`), against the live brain (never restarted). All four steps ran live.

- **Deploy.** `COMPOSE_PROJECT_NAME=ai-agent-build scripts/install_loopd.sh`: whole script 15.5 s; `jarvis/loopd:local` image created 2026-12-08 11:51:40 PST. `origin/main` is an ancestor of `epics/ELR-1` (0 commits behind), so no rebase was needed.
- **Root task.** `task-1796759510-d348968a`, submitted with `POST /v1/tasks`; instructions: spawn_task the brief "count the tasks in docs/runtime/tasks.json and answer with the number", read_archive the child with query "count" when its note arrives, finish with both.
- **Child id.** `task-1796759510-d348968a-c1`. `spawn_task` returned `spawned task-1796759510-d348968a-c1` 6 s after the root was ingested. The child ran as an ordinary loop job (claimed 11:52:28, done 11:52:59, 6,954 tokens).
- **Parent's wait state.** Polled `state.json` every 10 s from 11:52:03 to 11:52:53: `status: waiting`, `wait_reason: child` on all six polls. At 11:53:03 it was `running` (woken), at 11:53:13 `done`.
- **The note** (the parent's message 4, exactly one `[child ` message in its log):
  `[child task-1796759510-d348968a-c1 done] The file exists in the repo's git history but not checked out in this workspace. The count in the latest version of `docs/runtime/tasks.json` is:` then `**316**` and `Transcript: read_archive("task-1796759510-d348968a-c1", "<query>")`. 316 is the number of entries in `tasks` in the epic's `docs/runtime/tasks.json`.
- **read_archive output** (call: `task_id` = the child id, `query` = `count`; the tool message, message 6 of the parent):
  ```
  count the tasks in docs/runtime/tasks.json and answer with the number
  The file exists in the repo's git history but not checked out in this workspace. The count in the latest version of `docs/runtime/tasks.json` is:
  ```
  Two lines: the child's brief (its first message) and its final answer, the lines that contain "count".
- **Archive kept.** `jobs/task-1796759510-d348968a-c1/messages.jsonl` is still present after the child finished (33 lines, 16,904 bytes).
- **Parent's finish.** `done`, 2,250 tokens, summary "the count is **316**" with the read_archive lines.

Observations: the child's workspace is cut from `HEAD` of `LOOPD_REPO` (main), where the file is not checked out; the child found it through git history and still answered 316. The note's transcript hint carries the literal placeholder `<query>`; the parent passed its own query.

## Errors become side-tasks (M8.2)

NOT VERIFIED LIVE: the big-error trigger and the `[child ...]` note. A big shell failure never reaches the trigger (finding 1), and the fix child stopped at an approval wait, so no child reached a terminal status in the round (finding 3). The repeat trigger, the parent's wait state and the status line were verified live. The fixes for findings 1–3 are not part of this card.

Run 2026-12-08 12:20–12:23 PST (card m8-2e-gate-live), loopd built from `epics/ELR-1` at 5380f7f (worktree `.wt-elr-m8-2e`), against the live brain (never restarted). `origin/main` is an ancestor of `epics/ELR-1`, so no rebase was needed.

- **Deploy.** `COMPOSE_PROJECT_NAME=ai-agent-build scripts/install_loopd.sh`; `jarvis/loopd:local` image created 2026-12-08 12:20:14 PST. Defaults in `runtime/config/config.go`: `on_error` side_task, `error_inline_bytes` 2048, `error_repeat` 2.
- **Big trigger: did not fire.** Parent `task-1796761224-5246af38` ran `python3 -c "import sys; sys.stderr.write('BIGERR '*1000); sys.exit(1)"` (7,000 bytes of stderr, exit 1). The op failed, but the parent's tool message was `ERROR: ` (7 bytes) and no child was spawned; the job finished `done` in 7 s.
- **Repeat trigger: fired.** Parent `task-1796761350-4d558216` ran `shell {"cmd":"false"}` twice. Message 3 (first failure, below `error_repeat`): `ERROR: `. Message 5 (second identical failure) was the one status line, not the error:
  `[error /home/agent/.local/share/jarvis/jobs/task-1796761350-4d558216/ops/hVG3bcJPpW03NisfLFudp3DMJoBMtz01.full] shell failed (2 time(s), repeat); fix side-task task-1796761350-4d558216-c1 spawned`
- **Fix child.** `task-1796761350-4d558216-c1`, claimed 20:22:34Z, 1.1 s after the parent's second failure. Its first message is the packed brief: the failing call (shell, failed 2 times), the handle, and both approaches already tried.
- **Parent's wait state.** `state.json` at 20:23 and later: `status: waiting`, `wait_reason: child`, no `[child ` message in its log (0).
- **Child's state.** `status: waiting`, `wait_reason: approval`: the child tried shell commands outside the auto-approved set and parked on the approval gate, so it did not finish. Both jobs were left as they were at the end of the round.

Findings, for follow-up cards:

1. **Shell failures carry no error text for the trigger.** `runtime/tools/shell.go` returns a failed op with the stderr in `Output` and `Error` empty. `errorSideTask` (`runtime/loop/errorsidewire.go`) measures `"ERROR: " + res.Error`, so a shell failure is always 7 bytes and only the repeat trigger can fire. The same gap makes the parent's inline message `ERROR: ` with no stderr. The saved handle holds only `ERROR: `, so the fix child has nothing to diagnose. The error text should be `res.Error`, or `res.Output` when `Error` is empty.
2. **`search_output` rejects the handle.** The status line names a full path ending `.full`. The child's `search_output` call with that path answered `ERROR: search_output: bad handle`, and the child fell back to reading the file with shell.
3. **A fix child can park on approval.** With nobody to approve, the parent stays in `waiting`/`child` until the 2 h deadline.

## Compaction (M8.3)

Run 2026-12-08 14:14–14:17 PST (card m8-3g-gate-live), loopd built from `epics/ELR-1` at 4021e8c (worktree `.wt-elr-m8-3g`), against the live brain (never restarted). Deploy: `COMPOSE_PROJECT_NAME=ai-agent-build scripts/install_loopd.sh`; the compose mount of `config/runtime.yaml` was confirmed from inside the container. The test config was `compact_at` and `compact_keep: 6` appended to `config/runtime.yaml` and loaded with a container restart; it was reverted afterwards (`git checkout`, restart, `compact` no longer present in `/etc/jarvis/runtime.yaml`), so the production `compact_at` (0, off) is back. `POST /v1/tasks` has no tags field, so the tagged task got `"tags": ["long-lived"]` written into its `job.json` right after submission (first tick had not measured yet).

**Run 1 — threshold 2000 (the card's value): compacted every tick, so it is not usable.** Task `task-1796768083-12d49eb1`, tagged. The empty log with the system prompt and tool schemas already measures about 1,950 tokens (tick 1: 1,965), so after every compaction the next measurement is still ≥ 2000 and the trigger fires again: `loopd_compactions_total` went 0 → 8 in 70 s, each round summarising the previous summary. The task then failed ("model gave 3 unusable replies in a row") for a reason unrelated to compaction: a shell op with empty output (`git status --short` on a clean tree) stores a tool message with `content: ""`, which the engine rejects with HTTP 400 "All non-assistant messages must contain 'content'". Findings: (1) `compact_at` must sit well above the fixed prompt floor (~1,950 tokens here) plus the kept tail; (2) empty tool output breaks the conversation (not an M8.3 bug).

**Run 2 — threshold 3000, `compact_keep` 6 (the measured one).**

- **Tagged task** `task-1796768176-14b5399c` (long-lived). Measured context per tick: 2,616 → 2,754 → 3,194 (≥ 3000) at the tick that compacted. One compaction: `loopd_compactions_total` 0 → 1.
- **Message counts:** 13 before (7 dropped, 6 kept) → 7 after (1 summary + 6 kept); the task then ran to 12 messages and finished `done` ("I ran 8 steps in total.").
- **Log shape:** `messages.jsonl` starts with exactly one `[runtime] compacted summary of the first 7 messages: ...` user message (seq 1); seq 2–7 were the kept tail with Seq renumbered 1..n; the tail starts on an assistant message (not a tool message). `grep -c compacted` = 1.
- **Snapshot reference cleared:** `state.json` carries `"snapshot": {"file": "", "fingerprint": "", "tokens": 0, "bytes": 0, "tier": ""}`; the control's `state.json` has no snapshot key at all (no snapshot taken, loopd tier metrics were 0 in both runs).
- **Summary round cost:** the summary reply was 37 completion tokens (the stored message's `tokens`); its prompt was the fixed summary prompt plus the 7 dropped messages' transcript (not separately recorded). Wall time of the round, from the last tool message (22:16:35.0) to the summary written (22:16:39.0): 4.0 s.
- **Re-prefill:** the next assistant reply landed 1.6 s after the summary (22:16:40.6), a cold re-prefill of the compacted conversation plus one generation; ordinary ticks were 4–5 s apart. The measured context after compaction was 2,716 tokens against 3,194–3,316 before.
- **Summary quality:** the brain wrote the summary as a stray tool call (`4. <tool_call><function=shell>git log --oneline -n 5`), not prose; the summary prompt does not stop the model from calling tools (no tools are offered, so it emitted the text form). The task still finished, but the kept summary carried no usable information.
- **Control** `task-1796768180-38a9ac21` (same instructions, no tag): ran to 3,421 tokens (above 3000) in 18 messages, `grep -c compacted` = 0, finished `done`; the counter stayed at 1 (the tagged task's). The untagged control never compacts.

Observations: tagged and control ran concurrently on the two slots. Compaction rewrote the log atomically, and the tick continued into the next ask without a failed tick.

## Heartbeat, cancel cascade and GPU lease (M8.4)

Run 2026-12-08 (card m8-4i-gate-live), loopd built from `epics/ELR-1` at 4f3de42 (worktree `.wt-elr-m8-4i`), container `jarvis-loopd`, against the live job store. The brain engine was not touched. Test 1 ran with `heartbeat_silence: 20s` added to the deployed `runtime.yaml` (reverted afterwards; the container was restarted and `/etc/jarvis/runtime.yaml` has no `heartbeat` line again).

**Test 1 — a hung op dies short: met.** A task whose only op was a silent `sleep 300`.

- The op ended as `Status` timeout after exactly 20.0 s (not 300 s), with `Error` "hung: no output for 20s" and an empty `Output`, so the result in the log is a few tokens.
- The process group was killed: no `sleep` left in the pgid. A zombie entry for it stays, because loopd is PID 1 in the container with no init to reap it (finding 3).

**Test 2 — cancel takes the tree: partly met.** A real two-task tree: the parent called `spawn_task`, the child (`<parent>-c1`) ran a long `sleep` op. The parent was then cancelled through the API.

- The parent was parked within 0.22 s of the cancel. The child's running op was killed and its result is `cancelled`. Met.
- **"Both jobs parked" was NOT met.** The child did not stay parked: it went `ready`, then `running`, then `done` about 3–6 s after the cancel. Reproduced twice. The cancelled op's tool message (`ERROR: `) wakes the child's model, which finishes the task (finding 2).

**Test 3 — a GPU op waits for the lease: met.** `gpu_lease_capacity` 1 (the default). A throwaway Go test (not committed) built the real runner (`buildRunner`) with a fake tool, `NeedsGPU`, that only sleeps. No model load, no brain engine. Op A held the lease for 8 s and op B was started 1.0 s later; a sampler polled the ledger.

- 1.0 s to 7.0 s: `Holders=[op:opA] Waiters=1`; op B's `Start` had not returned.
- 8.00 s: op A done and released; op B's `Start` returned and op B started at once, `Holders=[op:opB] Waiters=0`.

Findings:

1. **A stray `.full` file breaks `Store.Ops`.** `internal/agentjob/loopops.go` skips only `.tmp`, `.log` and `.exit` files. A `.full` handle file left in a job's `ops/` dir by the M8.2 gate (parent `task-1796761350-4d558216`) made every loop step fail with `step: invalid character 'E'`, and the child stayed `ready`. I moved the file to `/tmp` to continue. `Store.Ops` should skip `.full` (not fixed here: docs only).
2. **A cancelled child is revived.** Cancel marks the child parked and kills its op, but the op's `cancelled` result is delivered as a tool message and the loop picks the job up again. Open: the cascade should keep the child parked.
3. **Zombie not reaped.** The killed shell leaves a defunct process, as loopd runs as container PID 1; an init (`init: true` in the compose service) would clear it.
4. **`Runner.Start` blocks on the lease.** A NeedsGPU op waits inside `Start`, so the caller is held for the whole wait; the ledger shows the waiter, but the job shows no state change while it waits.

## Stall rule and the download tool (M8.5)

Run 2026-12-08 (card m8-5f-gate-live), loopd built from `epics/ELR-1` at 4f2a6c5 (worktree `.wt-elr-m8-5f`), container `jarvis-loopd`, against the live job store, with `timeouts.stall_minutes: 1` added to the mounted `runtime.yaml` (reverted afterwards and loopd redeployed; the container's `runtime.yaml` has no `stall` line again). The servers were a throwaway local Python HTTP server on the host (`172.18.0.1:8810`: `/silent`, `/trickle`, `/flaky.bin` 8 MiB, `/slow.bin` 30 MiB at about 128 KB/s, both with Range support). Each task's instruction was to call `download` once; the brain drove them (no real model download, the engine not touched).

**Test 1 — a silent stream is killed at the stall window: met.** `/silent` sends 100 bytes, then nothing.

- Op started 16:44:45.8; it ended `timeout` with `Error` "stalled: no progress for 1m0s" at 16:45:47, about 62 s after the start (the 100 bytes were the last progress). `silent.bin.part` stayed at 100 bytes.
- The 60 s stream stall and the 1 min stall window are equal here, so the two bounds race; the op reported the runner's stall text, not a `download failed after N attempts` error.

**Test 2 — a trickle is not killed by duration: met.** `/trickle` sends 1 byte per second.

- Started 16:44:48.5. At 16:50:04 (5 m 16 s, more than five stall windows) the op was still `running`, `trickle.bin.part` 316 bytes and growing. It was ended by a cancel through the API (`cancelled`, error "context canceled"), not by the rule.

**Test 3 — download, verify, resume: met.** `/flaky.bin`, 8 MiB random file, with its sha256; the server cuts the connection at 4,194,304 bytes on the first request only.

- The op finished `done` in under 2 s: `downloaded flaky.bin: 8388608 bytes, sha256 verified (2 attempts)`. The server saw the second request as `Range: bytes=4194304-`. `sha256sum` of the file matched the given digest.
- The first attempt was a connection reset mid-stream, not a 60 s silence (the retry path is the same: resume from the partial's size). The 60 s stream-stall retry itself was not run here.

**Test 4 — a download survives a restart: met.** `/slow.bin`, 30 MiB at about 128 KB/s (about 4 min), sha256 given.

- Restart 1 (a plain `scripts/install_loopd.sh`, at 16:52:35, partial 18,481,152 bytes): the op was `running` again at once, and the server saw `Range: bytes=18481152-` — it resumed at the partial's size.
- Restart 2 (`scripts/install_loopd.sh --force`, started 16:52:57, container recreated 16:53:59): the partial had grown to 29,360,128 bytes while the image built (the old container kept downloading until the recreate); the op was `running` with a fresh `started_at` and the server saw `Range: bytes=29360128-`.
- The file completed at 16:54:18 (about 4 min after the 16:50:08 start): 31,457,280 bytes, sha256 matched, op `done`, `downloaded slow.bin: 31457280 bytes, sha256 verified` (no attempt note: the restart resume is a fresh start, not a retry).

Findings:

1. **The deploy guard was silently skipped from the host.** `scripts/install_loopd.sh` defaults `LOOPD_TOKEN_FILE` to `/run/loopd/token`, a path that exists only inside the container; on the host the file is missing, so the script prints "no token file ...; loopd cannot be running; proceeding" and restarts over the running op (restart 1 above, no `--force`). With `LOOPD_TOKEN_FILE=$HOME/.local/share/jarvis/secrets/loopd-token` the guard works: it exited 1 naming `task-1796777407-ae2ed928/<op>`, and `--force` went ahead. The script's default should be the host token path (not fixed here: docs only).
2. **`download` writes to the container's cwd, not the task worktree.** The files landed in `~/.local/share/jarvis/` (the op's work dir), not under `workspaces/<job>/`, so a relative `path` is shared by every task and the file tools of the task do not see it.
3. **A cancel leaves the job `ready`.** Cancelling the trickle task returned `status: ready`; the loop woke it on the cancelled op's tool message (the M8.4 finding 2 again) and it finished `done`.
4. **The partial keeps growing until the container is recreated.** `install_loopd.sh` builds first, so the old daemon keeps downloading for the build time; the resume point is the partial's size at the recreate, not at the script's start.

## Repo map (M8.6)

Run 2026-12-08 (card m8-6h-gate-live), code from `epics/ELR-1` at c86f04f (worktree `.wt-elr-m8-6h`). A throwaway `go run` program called the real `repomap.Mapper` and the real `tools.SpawnTask` (with the `Map` hook wired as `cmd/loopd/main.go` wires it) against the real repo checkout, with a scratch job store and cache under `/tmp/rm6h`. The running loopd was not touched, so the spawn check is SpawnTask with the real Mapper, not a spawn through the live daemon.

**Test 1 — the map of the real repo at the 2000 budget: met.**

- Header line: `repo map: 1239 files, 10122 KiB`.
- The five ranked files (by symbol count): `internal/plane/plane.go` (99 syms), `internal/dashboard/dashboard.go` (77), `internal/agentjob/store.go` (75), `internal/bridge/bridge_test.go` (69), `runtime/config/config_test.go` (65).
- Rendered size: 7,993 characters (about 2,000 tokens at 4 chars per token); the text ends `[cut: ... more files, ... more symbols]`.

**Test 2 — the cache: met.** The cache file is `<cache_dir>/<sha256 of root + NUL + commit>.json` (here `/tmp/rm6h/repo-map/ccbb7c97...37c0.json`; in loopd the dir is `repo_map.cache_dir`, else `repo-map/` under the job store root).

- First call (walk and parse, cold): 147.6 ms. Second call at the same commit (cache hit): 9.5 ms, about 6% of the first; the rendered text was byte-identical.

**Test 3 — the languages: met.** With `paths` set to one file, the map carries symbols from the regex path: `scripts/memory_service.py` (23 syms: `class Embedder:`, `def chunk_text(...)`, `class MemoryStore:` ...) and `scripts/jarvis_app/app.js` (26 syms: `function loadState() {`, `function saveHistory() {` ...). Both are whole source lines, the regex fallback's shape, not go/parser signatures.

**Test 4 — the child brief: met.**

- A parent with the real repo as its workspace spawned `p1-c1`: instructions 8,007 characters (about 2,001 tokens, the brief `do the thing` plus the map), and they end with the map's last line `[cut: 1076 more files, 7968 more symbols]`. That is within brief_tokens (2000).
- A parent whose workspace does not exist (`/nonexistent/ws`) still spawned `p2-c1` (`spawned p2-c1`, status done); its instructions are just `do the thing` (12 characters): a failed map never blocks the spawn.

Notes: the map counts every file in the checkout, including the other `.wt-*` worktrees it contains here only if present inside the walked root; the ranking is by symbol count, so large `_test.go` files rank among the top five. Not run: a spawn through the live loopd (its image predates M8.6 until it is redeployed).
