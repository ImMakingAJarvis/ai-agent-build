# The Jarvis jobs MCP server

The job queue behind a tool interface. The dashboard serves one endpoint,
`POST /mcp`, speaking the JSON-RPC surface `internal/mcpserver` implements;
a Claude session (or any MCP client) connects to it with a bearer token and
gets the queue as tools instead of as a CLI to shell out to.

Specs: `specs/dashboard.md` (the route and the audit card),
`specs/jarvis-jobs.md` (the token file and `mcp-token`).

The endpoint is **not** the Discord session and not the login cookie. An MCP
client is a program: no browser, no cookies. It authenticates with its own
bearer token, checked against the token file below on every request.

**This is how jobs are scheduled** (Nathan, 2026-12-17: nobody schedules
work by putting something in a folder). Adding, requeuing, holding, skipping
and messaging a job is a tool call here — not a `job.json` written into
`~/.local/share/jarvis/jobs/<id>/` and not `jarvis-jobs add` except for the
fields listed under "What the CLI still carries" below.

## The tools

Four read tools (jmc-5) and nine write tools (jmc-6). Every write is
`internal/jobops` and nothing else — the role check, the paid-driver rule and
the "an agent changes only its own jobs" rule live in one table
(`internal/jobops/rules.go`), not in the tool handlers.

### Read

| Tool | What it does |
| --- | --- |
| `queue` | The active queue — ready, running and waiting jobs, one per line. |
| `job_show` | One job's spec and state as JSON, plus the tail of its `acceptance.txt`. Takes `id`. |
| `job_log` | The tail of a job's `output.txt` (`transcript.txt` when that is empty). Takes `id`, optional `lines` (1–400, default 80). |
| `jobs_recent` | The most recently finished jobs with their status and error. Optional `n` (default 30). |

### Write

| Tool | What it does |
| --- | --- |
| `job_add` | Queue a new job. `id`, `title`, `instructions`; optional `driver`, `class`, `priority`, `depends_on`, `acceptance`. The caller is recorded on it (`CreatedBy`), so an agent may change the jobs it created. |
| `job_requeue` | Put a job back in the queue; may re-set `driver`, `class`, `priority`. |
| `job_skip` | Mark a job skipped: it leaves the queue for good and anything depending on it is parked. |
| `job_hold` | Take a ready job out of the active queue with a `reason`. |
| `job_release` | Put a held job back to ready. |
| `job_stop` | Park a running job: its round is killed and it leaves the active queue. |
| `job_message` | Append a `text` line to a job's conversation log. |
| `plan_upload` | Upload a plan file and queue the planning job, as `POST /api/plans` does. Takes `filename`, `text`, optional `title`, `class`, `priority`. Refused over 60 KB — split the plan. |
| `board_comment` | Queue a comment on a work-board item (Plane), as `jarvis-board comment` does. Takes `ref` (e.g. `T2I-3`) and `text`. |

## What the CLI still carries

`job_add` takes `id`, `title`, `instructions`, `driver`, `class`,
`priority`, `depends_on` and `acceptance` — and nothing else. These job
fields exist in the store but have no MCP tool yet, so they stay on
`jarvis-jobs` (the box-local CLI the runner itself uses):

| Field | CLI flag |
| --- | --- |
| reasoning effort | `add -effort` / `run -effort` |
| tags (incl. `photo`, `nightly`, `eq5-*`) | `add -tags` / `tag` |
| photo prompt + follow-up sidecars | `add -prompt`, `add -followup` |
| kanban task link | `add -kanban-task` |
| owner and source | `add -owner`, `add -source` |
| rewriting `instructions` after the fact | no path yet — post a `job_message` correction, or skip and `job_add` a fresh job |

So a photo job is queued by image-queue ingestion or by
`jarvis-jobs add -tags photo -prompt "…"` (docs/brain-swap.md), and a job
whose instructions turn out to be wrong is corrected with `job_message`
until an edit tool exists. Everything else — new work, requeue, skip, hold,
release, stop, message, plan upload, board comment — goes through the tools
above. Filling these gaps in `job_add` is the follow-up that would let the
CLI retire to runner-internal.

## The role table

Three roles. A token carries exactly one; there is no way to escalate a
token's role afterwards — issue a new one.

| Operation | `owner` | `agent` | `reader` |
| --- | --- | --- | --- |
| `queue`, `job_show` | yes | yes | yes |
| `job_add` | yes | yes, but not on a paid driver | no |
| `job_message` | yes | yes | no |
| `job_requeue`, `job_skip`, `job_hold`, `job_release`, `job_stop` | yes | only jobs the caller created, and no paid driver on a requeue | no |
| `plan_upload`, `board_comment` | yes | yes | no |

- **`owner`** — Nathan, and Claude Code acting for him on his machine. Every
  operation, the paid drivers included.
- **`agent`** — a bot on the box (local, sonnet, opus, superagent). It may
  queue and message anything, but it may **change only the jobs it created**.
  A job with no recorded creator — everything queued before `CreatedBy`
  existed, and every path that has no caller — belongs to nobody an agent may
  change.
- **`reader`** — read the queue and nothing else. Every write is refused.
- An unknown role is refused outright: a caller whose identity never reached
  the server gets no writes.

## The paid-driver rule

`sonnet`, `opus` and `haiku` spend Nathan's money on a cloud API for every
round. Only an `owner` may put a job on one. The set is
`internal/jobops/rules.go` (`paidDrivers`) and the refusal is exact:

```
paid drivers (sonnet, opus, haiku) need Nathan: ask with "jarvis-mq ask nathan"
```

That is the cost guard after 2026-12-13, when rounds nobody asked for burned
cloud tokens. Adding a paid driver to the registry means adding it to
`paidDrivers` in the same change.

## The audit file

Every **attempted** job operation — refused ones included — is appended as
one JSON line to `<dataDir>/jobops-audit.jsonl`
(`jobops.DefaultAuditPath`, mode 0600, opened `O_APPEND`). Override the
location with `JOBOPS_AUDIT`.

Refusals are in there deliberately: a caller that was told no is more worth
reading back than one that was helped.

Each entry:

```json
{"at":"2026-12-15T05:40:00Z","caller":"agent-bots","role":"agent","op":"add","job":"demo-1","args":{"driver":"local"},"ok":true}
```

`op` is the jobops operation name (`add`, `message`, `requeue`, `skip`,
`hold`, `release`, `stop`, `queue`, `show` — `internal/jobops`), **not** the
MCP tool name: the line for a `job_add` call says `"op":"add"`, and the one
for a `job_skip` says `"op":"skip"`. Reads are not audited — only the write
operations are, refused or not.

The dashboard shows the last 100 of them on **Settings → Job changes**
(owner only), served by `GET /api/jobops/audit` (`?n=` looks further back,
never past 100). That page is read-only — it cannot change a job, and nothing
there deletes an entry.

## Setup

Every token below can also be minted from the dashboard's **MCP tokens**
page (`/mcp-tokens`) instead of the CLI — see
[Managing tokens → From the dashboard](#from-the-dashboard).

### Nathan's Mac

Mint an owner token on the box, as `agent`:

```
jarvis-jobs mcp-token add nathan-mac owner
```

It prints the bearer once and says so — **store it now, it is not shown
again**. Then on the Mac:

```
claude mcp add --transport http --scope user jarvis-jobs \
  http://111.1.2.27:8080/mcp \
  --header "Authorization: Bearer <token>"
```

Use the box's LAN address, never `localhost` — the Mac is another machine.

### Agents on the box

Mint an agent token, as `agent`:

```
jarvis-jobs mcp-token add agent-bots agent
```

Then, as `agent`:

```
claude mcp add --transport http --scope user jarvis-jobs \
  http://127.0.0.1:8080/mcp \
  --header "Authorization: Bearer <token>"
```

One shared agent token means every bot using it can change only the jobs
created by `agent-bots` — the caller id on the token is what the
"only jobs it created" rule compares against. That is acceptable for now;
per-driver tokens are a later card.

## Managing tokens

```
jarvis-jobs mcp-token add <caller> <owner|agent|reader>   # prints the token once
jarvis-jobs mcp-token list                                # caller, role, created
jarvis-jobs mcp-token revoke <caller>                    # delete it
```

The store is `~/.config/jarvis/mcp-tokens.json` (`jobops.DefaultTokenPath`),
override with `JOBOPS_TOKENS`. The dashboard reads it read-only and re-reads
when its mtime moves, so **a rotation or a revocation needs no restart**.

### From the dashboard

**MCP tokens** (`/mcp-tokens`, owner only) is the same three operations in a
browser — mint a token for a new client (e.g. the laptop Hermes) without sudo
or a shell on the box:

| | |
| --- | --- |
| `GET /api/mcp-tokens` | caller, role, created for every token — never a hash or a token |
| `POST /api/mcp-tokens` | body `{"caller":"hermes-laptop","role":"agent"}`; returns `{"token":"jmcp_...","caller":...,"role":...}` **once** |
| `DELETE /api/mcp-tokens/{caller}` | revoke every token for that caller |

All three sit behind `requireOwner`, same as `/api/secrets` and `/api/users`.
`role` defaults to `agent`; `owner` is honoured only when the request spells
it out — the endpoint grants no role the caller does not already have (it is
itself owner-only), so it is the CLI's `mcp-token add <caller> owner` through
a browser, not an escalation. `caller` must match
`^[a-z0-9][a-z0-9-]{1,31}$` and may not already have a token (409). Every
mint and revoke is written to the same audit file above, as `mcp_token_add`
/ `mcp_token_revoke`, keyed on the owner acting and the target caller — never
the token itself.

The page shows the token once in a box with a Copy button and the two
ready-to-paste lines: the `~/.config/jarvis/mcp-token` save command and the
`claude mcp add ...` line from Setup above. It says plainly: *shown once;
store it now* — the dashboard cannot show it again, exactly like the CLI.

### The token format

Every token `jobops.AddToken` mints — from the CLI or the dashboard — is
`jmcp_` + 32 random bytes hex-encoded (64 characters, 69 total):
`jobops.TokenPrefix`. The prefix is cosmetic — a marker for secret scanners
and for a human skimming a config file — but `Lookup` does not check it: it
hashes whatever the client sends, so a token minted before the prefix
existed (bare 64 characters, no prefix) keeps working unchanged. Old tokens
are never migrated or re-minted; they just keep working next to new ones.

## Checking it works

With a token in hand, one JSON-RPC call:

```
curl -s http://127.0.0.1:8080/mcp \
  -H "Authorization: Bearer <token>" \
  -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

A wrong or revoked token is a 401 — the same flat `{"error":"bad token"}` for
a missing header and for an unknown one, so a caller cannot learn which ids
are real.

`tools/list` is **not** role-filtered: every valid token, reader included,
is answered with all 13 tools. The role table is enforced on `tools/call`,
where a refusal comes back as a normal result with `isError` set and the
rule as its text — not as a JSON-RPC error. So a reader sees the write tools
in the list and is told no when it calls one.

### Re-checking the live endpoint

After a dashboard deploy (or after touching the token file), run the matrix
against the LAN address — the path a client on another machine actually
takes. Mint a throwaway caller first; it is revoked at the end.

```
jarvis-jobs mcp-token add mcp-probe agent
# copy the token it prints into TOK, then:
TOK=<token>
MCP=http://111.1.2.27:8080/mcp
call() { curl -s "$MCP" -H "Authorization: Bearer $TOK" \
  -H 'Content-Type: application/json' -d "$1"; }

call '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'          # 13 tools
call '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"queue","arguments":{}}}'
                                                               # the active queue

# Both of these must come back isError with the rule as the text, and both
# must append a line to jobops-audit.jsonl with "ok":false:
call '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"job_add","arguments":{"id":"mcp-probe-paid","title":"probe","instructions":"probe","driver":"sonnet"}}}'
call '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"job_skip","arguments":{"id":"a-job-someone-else-created"}}}'

jarvis-jobs mcp-token revoke mcp-probe
```

Verified end to end on 2026-12-21: 13 tools listed for agent and reader
tokens, `queue` read, an agent `job_add` on `local` (created-by recorded,
audited `ok:true`), and the paid-driver add, another caller's `job_hold`,
the reader's `job_add` and `plan_upload` all refused with their rule text —
five attempts, five audit lines, refusals included.