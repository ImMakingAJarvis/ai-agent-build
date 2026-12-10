# M5.5 gate: a chat during a build, on the box (m5-5p)

Live run of `scripts/gate-chat-check.sh` (the m5-5o check) on the real
box, 2026-12-07. The brain engine runs `--parallel 2`; loopd runs with
`slots: [0, 1]` and `chat_slot: 1` (`config/runtime.yaml`).

## Result

The gate passes live, twice. The chat reply arrived while the build was
running, preemption was 0, and the build finished `done`.

| Run | chat ttfb | chat total | preempted | build | ticks |
|-----|-----------|------------|-----------|-------|-------|
| 1 (gate only) | 1.48 s | 1.61 s | 0 | done | 5 |
| 2 (gate + voice `/chat` during the build) | 0.30 s | 0.32 s | 0 | done | 5 |

- Resumed from: the **warm slot**. loopd counted 17 `loopd_warm_hits_total`
  over the runs and `loopd_snapshot_restores_total` stayed 0 (snapshot
  restore was never needed). The counters reset when loopd was restarted
  for the fallback test, so the live value now reads 0.
- Chat class counters after run 2: `jarvis_loop_chat_total{class="chat"} 8`,
  `{class="voice"} 2`, `jarvis_loop_chat_preempt_total 0`.

## Commands

    export LOOPD_CONFIG=$PWD/config/runtime.yaml
    scripts/gate-chat-check.sh                 # run 1 and run 2

Full output of run 1:

    gate-chat-check: submitting the build task
    gate-chat-check: task task-1796663539-ea028602 submitted
    gate-chat-check: waiting for a slot to go busy (120 s cap)
    gate-chat-check: chatting while the build runs
    gate-chat-check: waiting for the build to finish (5 min cap)

    === M5.5 gate: a chat during a build ===
    loopd:              http://127.0.0.1:9110
    chat_wait_ms:       15000 (ttfb limit 20s)

    chat_ttfb_s          1.480879
    chat_total_s         1.607242
    build_final_status   done
    build_ticks          5
    preempted            0

    chat metrics:
      jarvis_loop_chat_preempt_total 0

    reply contains pong                  PASS
    ttfb under 20s                       PASS
    build finished done                  PASS
    no preemption note in messages       PASS

    M5.5 gate: PASS

Full output of run 2 (same layout; task `task-1796663919-eebda47c`):

    chat_ttfb_s          0.295142
    chat_total_s         0.319756
    build_final_status   done
    build_ticks          5
    preempted            0
    reply contains pong                  PASS
    ttfb under 20s                       PASS
    build finished done                  PASS
    no preemption note in messages       PASS
    M5.5 gate: PASS

## Voice, during a build

Run 2 had `POST http://111.1.2.27:8100/chat` (with `"model":"jarvis-brain"`)
sent while the build was running: `{"reply":"pong","scheduled":false,"actions":[]}`,
HTTP 200 in 0.82 s, and `jarvis_loop_chat_total{class="voice"}` moved to 2.

Voice only uses the runtime when an explicit `model` is given;
without one, `resolve_llm` sends the call to the iGPU while the worker
is busy.

## Fallbacks with loopd stopped

No job was running (`/v1/state` `running_ops` empty, the gate build had a
`finished_at`). `docker stop jarvis-loopd`, then:

- Voice `/chat`: `{"reply":"pong",...}`, HTTP 200 in 1.09 s, via the engine.
- `jarvis-reply -job gate-fallback "..."`: printed
  `runtime unavailable (POST /v1/chat: ... connection refused), using the engine`,
  exit 0 in 1.44 s.

loopd was brought back with
`COMPOSE_PROJECT_NAME=ai-agent-build docker compose up -d --no-deps loopd`;
`/v1/overview` answered and `jarvis-stack-status` shows the engine with
`slots=2`.

## What it took to run on the box (deploy findings)

- loopd needs the repo for task branches: compose now mounts
  `/home/agent/ai-agent-build/.git`, sets `LOOPD_REPO` and a
  `safe.directory` (`GIT_CONFIG_*`). Without it `POST /v1/tasks` returned 500
  (git exit 128).
- loopd and the engine are sibling containers: `engine.url` is
  `http://jarvis-engine:11434`, not loopback (chat gave 502 otherwise), and
  loopd must run in the `ai-agent-build` compose project to share the
  network with chat, voice and the engine (the older `epic-elr-1` project
  has its own network and caused a container-name conflict).
- The gate's build instruction uses a workspace-relative file and ends in
  `&& wc -l ...`: a read of `/tmp` parks on an approval, and a tool call
  with empty output is rejected (below).
- Voice code is bind-mounted from `/opt/jarvis-voice` (not the image) and
  had been stale: it was re-deployed from this code (backup in
  `/opt/jarvis-voice/scripts.bak-20261207`) and the voice container
  recreated.

## Bugs found, not fixed here

- **Empty tool output drops `content`**: `runtime/engine/llamacpp/chat.go:41`
  has `omitempty` on a tool message's `content`, so a tool call with no
  output makes the engine answer HTTP 400 "must contain 'content'". The
  gate works around it; the fix belongs in its own change.

## NOT VERIFIED LIVE

- The Discord bot's own message handler was not driven; `jarvis-reply` (the
  path the reply goes through) was used instead. That the DM actually
  arrived in Discord was not checked.

## Slots the box keeps

`slots: [0, 1]`, `chat_slot: 1`: the engine has two slots, slot 0 builds,
slot 1 stays reserved for chat and voice. Chat during a build answered in
0.3-1.5 s with no preemption, so there is no reason to give slot 1 back.
