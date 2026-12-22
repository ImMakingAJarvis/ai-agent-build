# Home Assistant roles: who can see and control which devices (HAR)

Nathan (2026-12-16): limit Home Assistant entities and devices to specific
roles. Build on an existing project if there is one. Nathan makes the repo
in the org.

Status: plan only. Nothing is queued or installed.

## What Nathan wants (2026-12-16)

| who | cameras |
|---|---|
| Nathan (HA owner account, always unrestricted) | all |
| Mom | not the upstairs cameras, not the Nathan-only ones |
| AI user (HA admin, its own account), over MCP and the API | not the restricted cameras |
| anyone else | not the Nathan-only ones |
| voice service, whoever is speaking | admin, except cameras and camera microphones |

Camera rules in ha-rbac: the Nathan-only cameras go in the household-wide
deny (the owner is unaffected); upstairs cameras go in the deny of Mom's
role and the AI role.

**The AI user being admin is fine only if its role grants no user or role
administration.** ha-rbac applies roles to non-owner admins (`policy.py`,
`async_permissions`), but an account that can edit roles can lift its own.
Making it a non-admin is better if nothing needs admin; HA's MCP docs say
every tool set except Assist needs an admin token, so check what Jarvis uses.

**Restricting the AI user turns its MCP off entirely** until har-6, because
ha-rbac refuses `/api/mcp*` for any restricted role. So har-6 comes before
the AI role is applied.

**Stopgap, no plugin:** unexpose the restricted cameras under Settings >
Voice assistants > Expose. That limits MCP's device-control tools and
Assist, for everyone. It does not limit the REST or WebSocket API, or any
other MCP tool set.

Outside HA, roles do nothing: a camera's own stream or an NVR's web page on
the LAN stays reachable. Check those separately.

## Decision: build on FezVrasta/ha-rbac

[FezVrasta/ha-rbac](https://github.com/FezVrasta/ha-rbac) is a custom
integration (HACS), MIT, latest release v0.30.1. On 2026-12-16 it had 134
stars and a push that day. It already does the core ask: roles by area,
domain, label, floor or device; view or control; dashboards; schedules; a
denials log. It calls itself **alpha** and has had no external audit.

| other project | why not the base |
|---|---|
| SamAthanas/user-rbac (117 stars) | YAML rules on service calls; last push 2026-05 |
| Darkdragon14/ha-access-control-manager (39) | UI over HA's native groups |
| raine-works/ha-warden, NoSilver78/tessera, others (0-3) | very new or little used |

Only ha-rbac, ha-warden and tessera READMEs were read; the other rows rest
on repo metadata and search summaries.

Home Assistant core will not provide this: ha-rbac's DESIGN.md records that
the core RBAC proposal (architecture discussion #1374) was declined.

**Repo:** fork it to `ImMakingAJarvis/ha-rbac` (GitHub "Fork", not an empty
repo), so upstream fixes merge in and our changes go back as PRs.

## How it works, and what that means here

It is a proxy inside HA. HA moves to `127.0.0.1:8124`; the integration takes
over the old address and filters every request by the signed-in user's role.
The owner account is always unrestricted.

| gap | effect for us |
|---|---|
| Voice satellite runs inside HA, not through the proxy, and has no user | Anyone speaking to the Voice PE is **not** limited |
| Assist is refused outright for restricted roles | A restricted person cannot type or ask "turn off my lights" (upstream `docs/ASSIST.md` is an unbuilt proposal) |
| `/api/mcp*` is refused for restricted roles (upstream issue #107) | An agent on a restricted token must use REST/WebSocket, not MCP |
| MQTT, webhooks, automations, add-ons, shell access, Nabu Casa Remote UI | Roles do not apply |
| Not installable if HA itself holds the TLS certificate | Ours answered plain HTTP on port 80 on 2026-12-16 |
| Several roles add up | Make roles narrow and add to them; one role cannot trim another |

Needs HA 2026.8+. Ours was 2026.9.4 on 2026-10-28; recheck.

**Jarvis uses HA with a long-lived token.** If that token is the owner's,
Jarvis does anything for anyone who can talk to it. `docs/multi-user.md`
members get plain chat, so this matters once a second user exists.

## Jobs

| id | driver | depends | what |
|---|---|---|---|
| har-0 | Nathan | – | fork the repo; give the agent push access (`docs/github-access.md`) |
| har-1 | local | har-0 | throwaway HA in Docker with ha-rbac installed |
| har-2 | local | har-1 | role tests: what a restricted user can and cannot do |
| har-3 | local | – | inventory every Jarvis client of HA and its token |
| har-6 | sonnet | har-2 | MCP for restricted roles (upstream #107) |
| har-4 | Nathan + sonnet | har-2, har-3 | install on the house, Mom's role; AI role after har-6 |
| har-5 | sonnet | har-4 | voice service loses camera and microphone access |
| har-8 | sonnet + Nathan | har-5, har-6 | access audit after install |

### har-1 — test instance

In the fork: `dev/compose.yml` (official `home-assistant` image pinned to the
house version, `custom_components/ha_rbac` mounted, `demo:` enabled) and
`dev/setup.py` (create owner and one user `guest`, add the integration).
No connection to the real house.
Check: `docker compose -f dev/compose.yml up -d && python3 dev/setup.py`
exits 0 and the integration shows as loaded.

### har-2 — role tests

`dev/test_roles.py` against har-1. Also a role for the camera rules above: a household-denied camera is absent
for a non-owner user and a non-owner admin (states, `/api/camera_proxy`,
media browser), present for the owner; a user with no role bound does not
see it either. Role `Guest`: one area, view and control.
Assert as `guest`: allowed light turns on; a lock in another area is absent
from `/api/states` and refused on `/api/services`; `conversation.process` and
`/api/mcp` are refused; owner is unaffected.
Check: `python3 dev/test_roles.py` passes.

### har-3 — access audit before install

Nathan (2026-12-16): audit all of this when implementation starts. Read-only;
never print a token or password. Write `docs/ha-access.md` covering:
- every HA client (jarvis-ha, notify, jarvis-homeai, the `homeassistant` MCP
  server, `jarvis_voice`, the brain's voice path): what it calls and whether
  it can control devices;
- every long-lived token: owning account, where it is stored, which users and
  agent accounts can read that file, and any owner token among them;
- HA shell, SSH, add-on and backup access from the box;
- camera credentials and direct camera streams reachable from the box;
- automations and scripts that touch a camera or its microphone.
Check: every `HA_TOKEN` reader found by `git grep HA_TOKEN` is listed, and
each item above has an answer or "could not check" with the reason.

### har-4 — install on the house

Take a full HA backup first. Confirm: HA version, install type, TLS, whether
Nabu Casa Remote UI is on. Install through HACS. The setup restarts HA and
reverts itself if it does not come back within five minutes. Start with one
test user on one non-critical area. Then verify the satellite, MQTT sensors,
the Companion app and Jarvis's MCP access still work.
Rollback: remove the integration (HA returns to its old port), or restore.

### har-5 — voice service: admin, minus cameras and microphones

Nathan (2026-12-16): treat the voice service as admin; only limit camera and
microphone access. No per-speaker roles. Using har-3's inventory, give the
voice service its own non-owner account (never the owner token) with a role
that denies the camera entities and anything else that reaches a camera
microphone. ha-rbac also refuses `assist_satellite.*`, `conversation.*` and
`/api/mcp*` for any restricted role: check whether the service uses any of
them (announcements, for one) before applying, and wait for har-6 if it uses
MCP.
Assume an agent may go rogue with this token. So the role grants no user or
role administration, no add-ons, no backups (they hold every token) and no
editing of automations or scripts (they run with no user, so no role applies
to them). Scripts and automations that already exist and touch a camera are
still reachable if the role may trigger them: deny those too. The service and
its agents must hold no owner token: find the account behind each existing
token (har-3) and revoke any owner one. No HA shell access and no camera
passwords on the box.

Check: with the service's token, a camera is absent from `/api/states` and
`/api/camera_proxy/<entity>` is refused; a light still switches.

### har-6 — MCP for restricted roles

Comment on upstream #107 before building. Judge each `tools/call` like a
service call, filter read results, refuse anything unclassified. PR upstream.
Check: upstream tests plus har-2 extended to MCP.

### har-8 — access audit after install

Repeat har-3 on the live setup, then try to break in as each restricted
account (Mom, voice service, AI user): camera state, proxy image, stream,
media browser, snapshot by script or automation, direct camera stream.
Confirm old owner tokens are revoked. Nathan reviews the result.
Check: every attempt is recorded as refused, or filed as a card.

## Not in this plan

- Speaker identification and limits on unknown voices: later, if wanted.
  Candidates: witold-gren/home-assistant-assist-speaker-id (Apache-2.0),
  BobMcGlobus/Murdock (MIT). Both young, neither tried.

- Filtering Assist for restricted users (`docs/ASSIST.md`): large, depends on
  non-public HA APIs. Revisit after har-4.
- Syncing Jarvis `users.json` roles to HA roles: two roles there today,
  map by hand.

## Open questions for Nathan

1. Which cameras are upstairs, and which are yours only?
2. Is your own login the HA **owner** account (not just an admin)?

Answered 2026-12-16: remote access is over Nathan's own local VPN, not Nabu
Casa; no separate NVR. VPN traffic reaches HA at its normal address, so roles
apply to it.
