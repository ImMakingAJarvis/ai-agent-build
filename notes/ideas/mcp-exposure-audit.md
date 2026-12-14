# mcp-exposure-audit — one HA MCP server, 31 tools, zero gates on unattended rounds

Think job `think-mcp-exposure-audit`, 2026-12-09. All findings verified live
(this round): `~/.claude.json` scopes, a real `tools/list` against
`http://111.1.2.200/api/mcp`, an unauthenticated probe, `/api/states` entity
census, and `scripts/agent-run`. Distinct from `lan-security-audit.md`
(2026-11-20, the inbound surface) and from the agent's own outbound tooling
(jarvis-* CLIs, Discord, Plane) — this is the MCP door specifically.

## What is registered, and where

Exactly **one** MCP server exists, at **user scope** only:

- `~/.claude.json` → `mcpServers.homeassistant`: type `http`,
  url `http://111.1.2.200/api/mcp`, inline `Authorization: Bearer <HAtoken>`.
- No project-scope servers (both project entries in `~/.claude.json` checked;
  `enabled/disabledMcpjsonServers` empty everywhere).
- No `.mcp.json` in the repo or home dir; no MCP keys in `~/.claude/settings.json`
  or the repo `.claude/settings.json`.

Because it is user scope, **every** Claude session for `agent` gets it —
including unattended think/build rounds dispatched by `agent-run`.

## What it exposes (live tools/list, 31 tools)

Only **4 are read-only**: `homeassistant__GetLiveContext`, `llm__GetDateTime`,
`media_player__search_media`, `todo__get_items`. The other **27 mutate the
world**, 25 of them annotated `destructiveHint=true`. Classes that can change
the house:

- **Lights / climate**: `light__HassLightSet`, `climate__HassClimateSetTemperature`.
- **Generic intent tools** (the dangerous ones): `intent__HassTurnOn/TurnOff/
  SetPosition/StopMoving` — not domain-restricted in the annotations. The house
  census shows what they could reach: **3 locks** (incl.
  `lock.foyer_front_door_deadbolt`), **4 covers** (incl. car windows),
  **227 switches**, 47 lights, 7 climate, 1 alarm_control_panel.
- **SmartHQ appliances**: `smarthq_control_appliance` plus
  `smarthq_create_completion_automation` — the latter writes a *new persistent
  automation*, a change that outlives the round.
- **Physical nuisance**: `vacuum__HassVacuumStart/CleanArea`,
  `media_player__play_media`, `assist_satellite__HassBroadcast` (plays audio
  through a satellite — audible to whoever is home).
- **Privacy leakage even in "read-only"**: `GetLiveContext` returns live
  states — with 89 `device_tracker` and 5 `person` entities it is a presence
  feed; `todo__get_items` reads Nathan's lists.

No dedicated lock tool exists, but the generic intent tools plus 3 locks and
an alarm panel mean "cannot touch the house" is **not** currently true.

## Auth path and expiry

- The registered header matches `/home/nathan/HAtoken.txt` exactly (verified by
  comparison, not printed). That file is `nathan:nathan 664` — the job brief
  calls it root-owned; it is not, but the agent still needs `sudo` to read it.
- HA long-lived access tokens **do not expire** by default; this one dates from
  ~Oct 26 (file mtime). Rotation = replace the file, re-register the header
  (`claude mcp remove/add`), restart nothing else.
- The endpoint **does enforce auth**: an unauthenticated `tools/list` returns
  `401 Unauthorized` (probed this round). So removing the token from
  `~/.claude.json` fully closes the door — unlike several LAN services in the
  inbound audit.
- Fallback re-issue path if the token is ever revoked: UI login
  (`/home/nathan/homeassistantuserpw.txt`, user `homeai`).
- `~/.claude.json` is mode 600 `agent:agent`, but the agent can `sudo cat` the
  token file anyway — token secrecy buys little against *this* agent; the real
  control is tool gating, not the secret.

## The enforcement gap (the actual finding)

`scripts/agent-run:81` invokes Claude with `--dangerously-skip-permissions`,
project `allowedTools` is empty, there are no deny rules, and no PreToolUse
hook matches `mcp__*` tools (the three hooks are brain-guard/context-guard/
owner-message). Consequence: **any unattended round — a think job, a build job,
a hijacked one — can call all 31 tools with no prompt and no gate.** The only
trace is the round transcript. PreToolUse hooks *do* enforce under skip-mode
(context-guard blocks Reads at ≥85% this very session), so a hook is a real
enforcement point, not decoration.

Secondary cost: 31 tool schemas are deferred (names only) in my session, so
prompt-space impact is modest — gating them costs little to lose.

## Options

- **A. Unregister from user scope; add on demand** for owner-interactive
  sessions only. Simple and airtight, but owner-driven chat rounds that want
  HA need a re-registration step each time (or a wrapper).
- **B. Keep the registration; add a PreToolUse deny hook** (matcher
  `mcp__homeassistant__.*`) that blocks unless a round is marked house-capable
  (e.g. a job tag/field `ha:control` flips an env file the hook checks).
  Per-job-class granularity, works under skip-permissions, one small script.
- **C. `--disallowedTools` in agent-run** for unattended drivers (the CLI
  supports the flag; verified in `claude --help`). Cheapest to implement but
  static — no per-job granularity unless agent-run grows a job field.
- **D. HA-side least privilege**: a dedicated HA user for the agent. HA
  permissions are domain-level, not per-entity, so this narrows blast radius
  (e.g. no locks domain) but the MCP server exposes everything that user can
  reach; partial mitigation only.
- **E. Token hygiene**: periodic rotation, keep the file nathan-only. Worth
  doing regardless, but it does not gate tools.

## Recommendation

**B, with C as a belt-and-braces default for unattended drivers.** Concretely:

1. Minimal allow-list per job class:
   - think / build / capability rounds: **deny all** `mcp__homeassistant__*`;
   - a `house` job class (or any job whose spec names HA): allow only the
     4 read-only tools (`GetLiveContext`, `GetDateTime`, `search_media`,
     `todo__get_items`) — and treat GetLiveContext as presence-sensitive;
   - owner-authorized control (a Discord `!` command or a job Nathan names):
     allow specific domains (light, climate, vacuum, media_player) — never
     `smarthq_create_completion_automation` and never the generic intent
     tools without an owner word in the job.
2. Implement as the hook in B (matcher on the tool name, deny with a message
   pointing here) so it holds under `--dangerously-skip-permissions`; agent-run
   can additionally pass `--disallowedTools 'mcp__homeassistant__intent__*'
   mcp__homeassistant__smarthq__*'` for unattended drivers as defense in depth.
3. Record the rotation procedure (replace HAtoken.txt → `claude mcp remove/
   add homeassistant`) in the note or a runbook line so expiry never becomes
   an outage surprise.

No follow-up jobs queued — the 08:00 digest surfaces this to Nathan.