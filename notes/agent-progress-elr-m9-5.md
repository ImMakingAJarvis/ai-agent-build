# elr-m9-5-mcp (ELR-72) progress — 2026-12-03

Card: M9.5 MCP client and server — DESIGN task; acceptance: "split into cards;
this item itself is not executed."
Decision: sub-cards live only in tasks.json on epics/ELR-1 (M9.4 pattern:
m9-4a..i are NOT Plane items; the milestone card = the Plane item). No new
Plane items. Delivery vehicle = commit on epics/ELR-1, no PR.

Status:
- [x] Board ELR-72 -> In Progress (raw API PATCH; CLI hangs on 429)
- [x] worktree: `git worktree add -B epics/ELR-1 .wt-elr-m9-5 origin/epics/ELR-1`
      (local branch was 1 behind origin; -B is safe, 0 local-only commits)
- [x] splice 10 cards m9-5a..j into docs/runtime/tasks.json replacing m9-5-mcp
      (python script /tmp/splice-m9-5.py; validate: task count, unique ids,
       deps exist, jq parse)
- [x] commit + push origin epics/ELR-1
- [x] board Done + model-prefixed comment (raw API):
      project 3f194116-af0e-4b03-86c1-a7b1ea5bddc2,
      item 18ee8653-ff93-4084-8784-88d5f2e2a935,
      Done state aecb62c7-75f4-4fcb-bfae-c85ba1ca0fab
- [x] jarvis-discord notify --item ELR-72 "<one line>"
- [x] notes/conversations/agent-2026-12-03.md section

The 10 cards (id — what — size/model — deps):
a=jsonrpc codec (S,qwen) — b=config mcp.servers (S,qwen) —
c=stdio client (M,qwen; a,b) — d=MCP tools as ops.Tool adapter (M,qwen; c) —
e=wire client into loopd newDeps (M,qwen; b,d) —
f=MCP HTTP server (M,qwen; a) — g=submit/status/approve ServerTools (M,qwen; f) —
h=mount POST /mcp under bearer Guard (M,qwen; g) —
i=specs+docs (S,qwen; e,h) — j=live gate (S,sonnet; i)
