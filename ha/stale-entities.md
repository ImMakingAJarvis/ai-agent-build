# Removing stale (duplicate) entities from Home Assistant

A Matter/Zigbee/HomeKit device that is **re-provisioned** keeps its device
registry entry but gets a *new* node id, so the integration creates a second
set of entities next to the first. The old set stays `unavailable` forever
and shows up as duplicates in the UI with the same friendly name.

Real example (2026-12-20, `chat-1797456611-526e`): the REMAC M1 Smart
Curtain in the main bedroom was re-paired. One device
(`bd68bc76a81ff5ecadf5d2ca74753794`, area `main_bedroom`, config entry
`01M06FFA31D92EY6FYWD3MY9JE`) carried two entity sets:

| unique_id prefix | state | entity_ids |
| --- | --- | --- |
| `8FD077FCCFAE7871-000000000000000C-…` (old node) | unavailable | `cover.main_bedroom_smart_curtain`, `…_identify`, `…_configuration_status`, `…_reverse_motor_direction`, `…_firmware`, plus 7 disabled `*_motor_*` diagnostics |
| `8FD077FCCFAE7871-000000000000000D-…` (new node) | live | the same five, plus diagnostics, all with a `_2` entity_id suffix |

## Find them

The REST API only exposes states, and states do not show the node id, so go
through the WebSocket API for the registry:

```bash
TOK=$(sudo cat /home/nathan/HAtoken.txt)          # long-lived token, never commit
# states (what the owner sees):
curl -s -H "Authorization: Bearer $TOK" http://111.1.2.200/api/states \
  | python3 -m json.tool | grep -i curtain
# registry (unique_id, device_id, config_entry_id, disabled_by):
#   ws://111.1.2.200/api/websocket  ->  {"type":"config/entity_registry/list"}
#   ws://111.1.2.200/api/websocket  ->  {"type":"config/device_registry/list"}
```

The unique_id of a Matter entity embeds the node id
(`<fabric>-<node>-MatterNodeDevice-…`), which is what tells the two sets
apart. Group by that prefix and the dead set is obvious.

## Before deleting anything

1. **Check what references the old entity_id.** An automation that targets
   the unavailable copy fails silently every run. Today's logbook showed the
   dawn automation driving `cover.main_bedroom_smart_curtain_2`, i.e. the
   *new* one, so the old set was unreferenced:

   ```bash
   curl -s -H "Authorization: Bearer $TOK" http://111.1.2.200/api/logbook/$(date +%F)
   ```

2. **Back the entries up** — `config/entity_registry/list` filtered to the
   doomed ids, plus their current states, written to a file outside the repo.
   Removal is not reversible from the API.

## Delete them

`config/entity_registry/remove` over the WebSocket API. Two gotchas that
cost time on 2026-12-20:

- It takes **`entity_id` (singular)**, not `entries: [registry ids]`. The
  list form answers `invalid_format … required key not provided at
  'entity_id'`.
- Several back-to-back removals on one connection answer
  **`id_reuse: Identifier values have to increase.`** and change nothing.
  The same call succeeds on a **fresh connection** — retry per entity with a
  reconnect, and re-list the registry afterwards to confirm.

Always read the reply: a `{"success": false, "error": …}` payload looks
identical to success if the script only prints `result`.

Verify with `config/entity_registry/list` (the stale ids are gone) and
`/api/states` (no `unavailable` left for that device).

## What is left after

The live entities keep their `_2` suffix — HA has no API to rename an
`entity_id`, and reclaiming the clean id would mean deleting the *working*
entities and letting the integration recreate them, which breaks anything
pointing at them (the dawn automation, for one). The friendly name is
unchanged ("Smart Curtain"), so the UI shows one cover. Leave it.