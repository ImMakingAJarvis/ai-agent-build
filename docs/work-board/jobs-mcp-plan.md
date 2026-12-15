# Job system MCP: one safe front door for people and bots (JMC)

Nathan (2026-12-14): "we keep doing this where you're adding some
projects ... needing my password. We should make an MCP around the task
scheduling system, so that we can make it better for you and for the
agent itself to work on."

**The problem.** The job store is files under `/home/agent`, writable
only by the `agent` user. Anyone else has to go through `sudo -u agent
jarvis-jobs ...`, which needs Nathan's password: Claude Code on Nathan's
Mac, Nathan himself, and bots in containers. The dashboard runs as
`agent`, but its API covers only a few operations (stop, edit, reorder,
plan upload). Skip, requeue, driver change, hold and release exist only
in the CLI. The rules for these operations (which drivers are allowed,
the round lock on requeue, cost safety) live in `cmd/jarvis-jobs` and
nowhere else.

**The fix.** Three parts:
- One package, `internal/jobops`, holds every job operation and its
  permission rules.
- The CLI, the dashboard and a new **MCP server** all call it.
- The MCP server runs inside the dashboard at
  `http://111.1.2.27:8080/mcp`, authenticated by bearer tokens.

Claude Code on the Mac and the agents on the box add it as an MCP server
and get typed tools (`job_requeue`, `job_skip`, ...) instead of sudo.

Epic: **JMC-1**, Plane project "Job system MCP". Written against
origin/main (2026-12-14). Every card is for the local implementer
(qwen4) and ends with a runnable check. **Queue after JDB.**
`jobops` sits on the `agentjob.Store` methods, so when JDB (pgq-*)
swaps the store for Postgres, this layer does not change.

## What exists today (read before building)

Checked against origin/main on 2026-12-14 (75dcbb2+); the corrections
are marked **(corrected)**.

- `cmd/jarvis-jobs/main.go`:
  - `skip` = `store.SetStatus(id, State{Status: Skipped})`;
  - `requeue` = `cmdRequeue` (flags `-driver`, `-class`, `-priority`;
    `store.SetDriver`, `store.SetOrder`, then `SetStatus(Ready)`).
    **(corrected)** There is **no round-lock refusal** on main:
    `RoundLocked` does not exist anywhere in the tree, and PR #467
    (cloud spend safeguards) is still open. `jobops.Requeue` is the
    logic above, nothing more — do not write code against a lock that
    is not there, but keep the `Caller.JobID` field so #467 can add the
    self-requeue exception later without changing the signature;
  - `add`, `show`, `list`, `pause`, `stop`, `plan-deliver`, `next`,
    `yield`, `tag`, `finish`, … **(corrected)** There is **no `hold`
    or `release` subcommand** (the store has both methods; only the CLI
    and the dashboard's queue page are missing them), and `message` is
    **not** a per-job write: `cmdMessage` calls `inbox.Send`, i.e. it
    queues text on the *agent's inbox*, which is a different thing from
    messaging one job.
- `internal/agentjob/store.go`: `Ingest`, `Get`, `List`, `SetStatus`,
  `SetDriver`, `SetOrder`, `Hold`, `Release`, `Stop`, `SetPins`,
  `ReadFile`, `JobDir` — plus `Edit`, `SetRouting`, `AddTag`,
  `ApplyOrder`, `Children`, `OpenChildren`, `Next`, `Claim`, `Recover`,
  `SweepDeps` **(corrected: the list was not exhaustive)**.
  `Spec` has no `CreatedBy` field yet (jmc-6 adds it at the end).
  The per-job message write is `Store.AppendMessages(id, LoopMessage{
  Role: "user", Content: <json string>})` (`internal/agentjob/
  loopmsg.go`, written by `runtime/api/write.go` and the loop) — that
  is what `jobops.Message` wraps.
- `internal/dashboard`:
  - `openAgentJobStore()`;
  - `POST /api/jobs/{id}/stop`, `POST /api/queue/edit`,
    `POST /api/queue/reorder`, `POST /api/plans` **(corrected)** — the
    upload is no longer a bare handler: it is
    `(*plans).handlePlanUpload` in `plans.go` (the route is
    `mux.HandleFunc("POST /api/plans", … s.plans.handlePlanUpload …)`),
    so jmc-6 extracts `uploadPlan` from that method;
  - auth in `auth.go`: Discord session; `requireOwner`; with
    `DASHBOARD_AUTH` off everyone is the bypass owner.
- Users and roles: `internal/users` (`RoleOwner`, members).
- Secrets on the box: `~/.config/jarvis/` (agent-owned, 0600 files).
- There is **no MCP library** in `go.mod`. The protocol subset needed
  is small JSON-RPC over HTTP POST; jmc-4 writes it with the standard
  library (no new dependency).

## Decisions

- **One place for job operations**: `internal/jobops`. The CLI keeps its
  commands but calls `jobops`, so the rules cannot drift between front
  doors.
- **Callers have an identity and a role**, checked in `jobops`:
  - `owner`: Nathan, and Claude Code acting for Nathan on his Mac. Every
    operation.
  - `agent`: bots (local, sonnet, opus, superagent). Read everything.
    Add jobs. Message any job. Change (requeue, skip, hold, release,
    stop) **only jobs they created** (`Spec.CreatedBy == caller`).
  - `reader`: read tools only.
- **Paid drivers need the owner.** Only an `owner` caller may set a
  paid driver on add or requeue. An agent gets a clear error: "paid
  drivers need Nathan: ask with jarvis-mq ask nathan". This is the cost
  guard after the 2026-12-13 incident.
  **(corrected)** `agentjob.IsPaidDriver` **does not exist**. The
  tree's only paid/cloud notion is `laneOf` in
  `cmd/jarvis-jobs/lanes.go`: `sonnet` and `opus` are the cloud lane,
  everything else (`local`, `igpu`, `superagent`, `loop`, photo) is
  local. `haiku` appears only in open PR #467's fixer ladder, not in
  `Store.SetDriver`'s accepted list. So `jobops` owns the set:
  `var paidDrivers = map[string]bool{"sonnet": true, "opus": true,
  "haiku": true}` in `rules.go`, with a comment naming `lanes.go` as
  the source of truth to keep in step with, and the error text names
  exactly the drivers in that map. When #467 lands and adds a driver,
  it lands here too.
- **Every change is audited**: one JSON line per write call in
  `<dataDir>/jobops-audit.jsonl` (time, caller, op, job, args, result).
  The dashboard shows the last 100.
- **Tokens, not sessions**, for `/mcp`: `Authorization: Bearer <token>`.
  Tokens are random 32-byte hex strings. Only their SHA-256 is stored, in
  `~/.config/jarvis/mcp-tokens.json` (0600). Minting needs the CLI as
  `agent`, which is fine: it happens once per caller.
- **The MCP transport** is "streamable HTTP" in its simplest form: the
  client POSTs JSON-RPC, and the server answers with one JSON body
  (`Content-Type: application/json`). No SSE, no sessions. Claude Code
  supports this (`claude mcp add --transport http`).

## Cards

| id | driver | depends | title |
| --- | --- | --- | --- |
| jmc-1 | local | – | `internal/jobops`: the operations, callers, roles and rules |
| jmc-2 | local | jmc-1 | jarvis-jobs CLI calls jobops (no behaviour change) |
| jmc-3 | local | jmc-1 | the audit log and the token file (`jarvis-jobs mcp-token`) |
| jmc-4 | local | – | `internal/mcpserver`: minimal MCP over HTTP (initialize, tools/list, tools/call) |
| jmc-5 | local | jmc-3, jmc-4 | dashboard `/mcp`: bearer auth and the read tools |
| jmc-6 | local | jmc-5, jmc-2 | the write tools, plan upload as a function, `CreatedBy` on add |
| jmc-7 | local | jmc-6 | dashboard audit card, `docs/jobs-mcp.md`, specs, agent setup |
| jmc-8 | local | jmc-7 | live check from the Mac and from an agent round |

---

### jmc-1 — `internal/jobops`: operations, callers, roles and rules (driver: local)

**Files:** new `internal/jobops/jobops.go`, `rules.go`, `jobops_test.go`.

**Types.**
```go
package jobops

type Role string
const (
    RoleOwner  Role = "owner"
    RoleAgent  Role = "agent"
    RoleReader Role = "reader"
)

type Caller struct {
    ID    string // "nathan-mac", "local", "sonnet", ...
    Role  Role
    JobID string // the caller's own running job, when known (JARVIS_JOB_ID); may be empty
}

type Ops struct {
    Store *agentjob.Store
    Audit func(Entry)        // nil: no audit (jmc-3 sets it)
    Now   func() time.Time   // nil: time.Now
}

type RequeueOpts struct {
    Driver   string // "" keeps
    Class    string // "" keeps
    Priority *int   // nil keeps
}

var ErrForbidden = errors.New("forbidden")
```

**Operations** (each one calls `check` first, then the store, then
`Audit` with the result; errors wrap `ErrForbidden` when the rules say no):
- `Queue(c) ([]agentjob.Job, error)`: ready, running, waiting and
  claimed jobs, in `List` order.
- `Show(c, id) (agentjob.Job, error)`
- `Add(c, sp agentjob.Spec) (agentjob.Job, error)`: sets
  `sp.CreatedBy = c.ID` (jmc-6 adds the field; until then skip this
  line), validates the id (`agentjob.ValidID`), and checks the driver
  rule.
- `Requeue(c, id, o RequeueOpts) error`: the exact logic of today's
  `cmdRequeue`, moved here. **(corrected)** That is
  `SetDriver` → `SetOrder` → `SetStatus(Ready)`; there is no round lock
  on main to carry over (see "What exists today"). `Caller.JobID` stays
  in the struct so PR #467's self-requeue exception can be added later
  without a signature change.
- `Skip(c, id) error`, `Hold(c, id, reason) error`,
  `Release(c, id) error`, `Stop(c, id) error`.
- `Message(c, id, text) error`: **(corrected)** `Store.AppendMessages`
  with `LoopMessage{Role: "user", Content: <json-encoded text>}` — the
  write `runtime/api/write.go` already does for a job's conversation
  log. It is **not** `jarvis-jobs message`, which queues on the agent's
  inbox (`inbox.Send`) and has nothing to do with one job.

**Rules** (`rules.go`, one function `check(c Caller, op string, j *agentjob.Job, newDriver string) error`):

| op | owner | agent | reader |
| --- | --- | --- | --- |
| queue, show | yes | yes | yes |
| add | yes | yes; driver must not be paid | no |
| message | yes | yes | no |
| requeue, skip, hold, release, stop | yes | only if `j.CreatedBy == c.ID`; a requeue to a paid driver is refused | no |

The paid-driver error text is exactly: `paid drivers (sonnet, opus,
haiku) need Nathan: ask with "jarvis-mq ask nathan"`.

**Check:** `go test ./internal/jobops/` with a temp store:
- every cell of the table, one sub-test each;
- an agent requeueing its own job to `sonnet` → `ErrForbidden`;
- an owner requeue with Driver `local`, Class `fix`, Priority 5 →
  `Show` reflects all three, and the status is ready;
- `Skip` sets the status to skipped;
- every write calls `Audit` once with op, job and caller.

### jmc-2 — jarvis-jobs CLI calls jobops (driver: local)

**Files:** `cmd/jarvis-jobs/main.go`, its tests; `specs/jarvis-jobs.md`.

**Behaviour.** `skip`, `requeue`, `stop` and `add` call `jobops.Ops`
instead of the store directly, and `hold` / `release` are **new**
subcommands (the store methods exist; the CLI never exposed them) —
both thin wrappers over `jobops`. **(corrected)** `message` stays as it
is: it is the agent inbox, not a job operation, so it does not go
through `jobops`. The CLI's
caller is `Caller{ID: "cli:" + os.Getenv("USER"), Role: RoleOwner,
JobID: os.Getenv("JARVIS_JOB_ID")}`: whoever can run the binary as
`agent` already has full access, so the CLI keeps today's power. Output
and exit codes stay identical.

**Check:** `go test ./cmd/jarvis-jobs/` (the existing tests pass
unchanged), plus one new test per subcommand that the call goes through
`jobops` — a `Caller{Role: RoleReader}` write is refused — and that the
output and exit codes of `skip`, `requeue`, `stop`, `hold` and `release`
are unchanged.

### jmc-3 — the audit log and the token file (driver: local)

**Files:** new `internal/jobops/audit.go`, `tokens.go`, tests;
`cmd/jarvis-jobs/main.go` (new `mcp-token` subcommand);
`specs/jarvis-jobs.md`.

**Audit.**
```go
type Entry struct {
    At     time.Time      `json:"at"`
    Caller string         `json:"caller"`
    Role   Role           `json:"role"`
    Op     string         `json:"op"`
    Job    string         `json:"job,omitempty"`
    Args   map[string]any `json:"args,omitempty"`
    OK     bool           `json:"ok"`
    Error  string         `json:"error,omitempty"`
}
func FileAudit(path string) func(Entry)          // appends one JSON line (O_APPEND), 0600
func ReadAudit(path string, n int) ([]Entry, error) // the last n, newest first
```
Path: `<dataDir>/jobops-audit.jsonl` (`agentjob.DataDir()`).

**Tokens.** File `~/.config/jarvis/mcp-tokens.json`:
`{"tokens":[{"sha256":"<hex>","caller":"nathan-mac","role":"owner","created":"<RFC3339>"}]}`.
```go
func LoadTokens(path string) (Tokens, error)
func (t Tokens) Lookup(bearer string) (Caller, bool) // constant-time compare of sha256
func AddToken(path, caller string, role Role) (token string, err error) // 32 random bytes hex; writes 0600 atomically
func RevokeToken(path, caller string) (int, error)
```
CLI: `jarvis-jobs mcp-token add <caller> <owner|agent|reader>` prints
the token once, with a line "store it now; it is not shown again";
`mcp-token list` shows callers and roles, never hashes;
`mcp-token revoke <caller>`.

**Check:** `go test ./internal/jobops/ ./cmd/jarvis-jobs/`: the
`AddToken` → `Lookup` round trip; a wrong token fails; the file mode is
0600; `ReadAudit` returns the last 2 of 3 entries, newest first; the
token never appears in the file.

### jmc-4 — `internal/mcpserver`: minimal MCP over HTTP (driver: local)

**Files:** new `internal/mcpserver/mcpserver.go`, `mcpserver_test.go`.

**API.**
```go
type Tool struct {
    Name        string
    Description string
    InputSchema map[string]any // JSON Schema object
    Handler     func(ctx context.Context, args json.RawMessage) (string, error) // text result
}
type Server struct {
    Name, Version string
    Tools         []Tool
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request)
```

**Protocol** (JSON-RPC 2.0; only POST; one request object per body;
answer `Content-Type: application/json`):
- `initialize` → `{"protocolVersion": <the client's requested version
  if it is "2025-06-18" or "2025-03-26", else "2025-06-18">,
  "capabilities": {"tools": {}}, "serverInfo": {"name","version"}}`.
- `notifications/initialized` and any other method without an `id` →
  HTTP 202, empty body.
- `ping` → `{}`.
- `tools/list` → `{"tools":[{"name","description","inputSchema"}]}`.
- `tools/call` with `{"name","arguments"}`:
  - an unknown tool → JSON-RPC error -32602;
  - a handler error → result
    `{"content":[{"type":"text","text":"<error>"}],"isError":true}`;
  - otherwise `{"content":[{"type":"text","text":"<result>"}]}`.
- Bad JSON → -32700; an unknown method → -32601.
- GET → 405 (no SSE stream).

**Check:** `go test ./internal/mcpserver/` with httptest: initialize,
tools/list with two tools, a call that succeeds, a call whose handler
errors (`isError` true), an unknown method, a notification → 202.

### jmc-5 — dashboard `/mcp`: bearer auth and the read tools (driver: local)

**Files:** new `internal/dashboard/mcp.go`, `mcp_test.go`;
`internal/dashboard/dashboard.go` (route `POST /mcp`, **outside** the
Discord login gate: it has its own bearer check); `specs/dashboard.md`;
the dashboard compose service: mount
`/home/agent/.config/jarvis/mcp-tokens.json` read-only and set env
`JOBOPS_TOKENS`.

**Auth.** Read the `Authorization: Bearer` header and look it up in
the tokens. Reload the file when its mtime changes. Missing or wrong →
401 `{"error":"bad token"}`. The caller goes into the request context;
handlers build `jobops.Ops` with `Audit: FileAudit(...)`.

**Read tools** (results are compact text: one job per line,
`id  status  driver  class/priority  title`):
- `queue`: no args → the ready/running/waiting jobs.
- `job_show`: `{id}` → spec and state as indented JSON, plus the
  last 30 lines of `acceptance.txt` when present.
- `job_log`: `{id, lines?: 1-400, default 80}` → the tail of
  `output.txt`, or of `transcript.txt` when output is empty.
- `jobs_recent`: `{n?: default 30}` → the most recent finished jobs with
  status and error.

**Check:** `go test ./internal/dashboard/ -run MCP`: no token → 401; a
reader token can call `queue`; `tools/list` lists the four tools.

**Deploy:** rebuild the dashboard. **Verify live** (with a reader token
from jmc-3):
`curl -s -X POST 127.0.0.1:8080/mcp -H "Authorization: Bearer $T" -H 'Content-Type: application/json' -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"queue","arguments":{}}}'`.

### jmc-6 — the write tools, plan upload as a function, `CreatedBy` on add (driver: local)

**Files:** `internal/dashboard/mcp.go`, `plans.go` (extract
`func (s *Server) uploadPlan(ctx, owner, filename string, body []byte,
title, class string, priority int) (planResult, error)` from the
handler; the HTTP handler calls it), tests;
`internal/agentjob/store.go` (`Spec.CreatedBy string
json:"created_by,omitempty"`, at the end of the struct); `internal/jobops`
(`Add` sets it); `specs/dashboard.md`, `specs/jarvis-jobs.md`.

**Write tools** (each one calls `jobops` and returns one line saying
what changed, or the error):
- `job_add`: `{id, title, instructions, driver?: default local, class?,
  priority?, depends_on?: [ids], acceptance?: [string]}`.
- `job_requeue`: `{id, driver?, class?, priority?}`.
- `job_skip`, `job_hold` (`{id, reason?}`), `job_release`, `job_stop`:
  `{id}`.
- `job_message`: `{id, text}`.
- `plan_upload`: `{filename, text, title?, class?, priority?}`. Refused
  for text over 60 KB, with the message "split the plan: the planner
  reads at most 64 KB". **(corrected)** the cap to reuse is
  `planMaxTextBytes = 64 << 10` in `plans.go` — the text carried into
  the epic record's instructions and the planner's prompt. The upload
  endpoint's own file cap is `maxPlanBytes = 20 << 20` (20 MB); the
  tool refuses at 60 KB so a plan that fits the file cap still fits the
  planner's window.
- `board_comment`: `{ref, text}` → the board outbox, the same call as
  `jarvis-board comment` (model prefix = the caller id).

**Check:** `go test ./internal/dashboard/ -run MCP`:
- an agent token: `job_add` with driver `opus` → `isError` with the
  paid-driver text;
- an agent `job_add` local job, then `job_skip` of it → ok;
- an agent `job_skip` of a job another caller created → `isError`
  forbidden;
- an owner `job_requeue` with driver `sonnet` → ok, and the audit file
  has the line;
- a `plan_upload` of 70 KB → `isError` "split the plan".

### jmc-7 — dashboard audit card, `docs/jobs-mcp.md`, specs, agent setup (driver: local)

**Files:**
- `internal/dashboard/templates/settings.html` (or the People/Work
  section if UIX landed first): a read-only "Job changes" card with
  `GET /api/jobops/audit` (owner), showing the last 100 entries;
- `internal/dashboard/mcp.go` (that route);
- new `docs/jobs-mcp.md`;
- `specs/dashboard.md`, `specs/jarvis-jobs.md`;
- `docs/agent-claude.md`: a short "Jarvis jobs MCP" section beside the
  Home Assistant one.

**The doc** explains: what the tools are, the role table, the
paid-driver rule, the audit file, and both setups.
- Nathan's Mac, run once on the box as `agent`:
  `jarvis-jobs mcp-token add nathan-mac owner`. Then on the Mac:
  `claude mcp add --transport http --scope user jarvis-jobs http://111.1.2.27:8080/mcp --header "Authorization: Bearer <token>"`.
- Agents on the box: `jarvis-jobs mcp-token add agent-bots agent`, then
  as `agent`:
  `claude mcp add --transport http --scope user jarvis-jobs http://127.0.0.1:8080/mcp --header "Authorization: Bearer <token>"`.
  One shared agent token means bots can change only jobs created by
  `agent-bots`. That is acceptable for now; per-driver tokens are a
  later card.

**Check:** `go test ./internal/dashboard/ ./specs/`; the doc exists and
names every tool from jmc-5 and jmc-6 (a test in `mcp_test.go` reads
the doc and checks each tool name appears).

### jmc-8 — live check from the Mac and from an agent round (driver: local)

**Steps.**
1. As `agent` on the box: mint a `reader` token `jmc8-check` and run
   the jmc-5 curl. Then revoke it.
2. Ask Nathan (Discord notify, `--item JMC-1`) to run the two
   `mcp-token add` commands and the two `claude mcp add` commands from
   `docs/jobs-mcp.md`. The bot never handles his token.
3. In a local round: `claude mcp list` shows `jarvis-jobs` connected.
   Call `queue`, `job_add` a throwaway local job `jmc8-probe` with
   `instructions: "no-op"`, `job_skip` it, and read the audit card on
   `/settings` showing both lines.
4. Try `job_requeue jmc8-probe driver opus` as the agent → the
   paid-driver error.
5. `jarvis-board comment JMC-1 "<what worked, what did not>"`.

**Check:** steps 3 and 4 behave as described, and the audit shows
caller `agent-bots`.

---

## Provenance and ordering (2026-12-14)

This is the plan uploaded from the dashboard on 2026-12-14 (epic record
`epic-jobs-mcp-plan-1797294450`, plan job
`plan-jobs-mcp-plan-1797294450`). It is committed as uploaded, except
for the **(corrected)** marks above, each checked against origin/main
on 2026-12-14: PR #467 is unmerged and `RoundLocked` does not exist in
the tree; `agentjob.IsPaidDriver` does not exist (the paid notion is
`laneOf` in `cmd/jarvis-jobs/lanes.go`); `jarvis-jobs message` is the
agent inbox, not a per-job write; the CLI has no `hold`/`release`
subcommand; and the plan upload moved from a bare handler into the
`plans` service type.

**Queue after JDB.** JDB (`pgq-*`, `plan-jobs-db-plan-part1-…`) rewrites
`internal/agentjob`'s write path, backend seam and outside readers, and
`cmd/jarvis-jobs` — the same files jmc-1, jmc-2, jmc-3 and jmc-6 touch.
The plan's own reasoning is that `jobops` sits *on* the store's methods
and does not change when the store becomes Postgres, so JMC does not
need JDB finished, only its seams settled. Delivered therefore: **jmc-1
carries an explicit dependency on the four JDB seam cards** (pgq-7 one
write path, pgq-8 runner/yield, pgq-9 Postgres write path, pgq-13 read
path) and the rest of the chain follows it transitively. If the MCP
front door is wanted sooner, drop those four dependencies and jmc-1 runs
immediately — nothing else in JMC needs Postgres.

Delivered as `plan-jobs-mcp-plan-1797294450-t1` … `-t8`, class build,
driver `local`, one `task.submitted` event per card. The eight cards
were filed with `jarvis-jobs plan-deliver --keep-executor` (the
hand-filed path, `specs/plandeliver.md`), so their `depends_on` holds
only the seven intra-plan edges: `planworker.Deliverer` maps dependency
ids to job ids **within the list** and drops anything else
(`internal/planworker/deliver.go`). The four JDB gate dependencies were
therefore added to `-t1`'s stored spec after delivery, out of band, and
verified with `jarvis-jobs show` — the same thing done for
`plan-review-bot-plan-1797287312-t5`. The gate is real: `readyCandidates`
(`internal/agentjob/group.go`) skips a ready job whose deps are not done,
and `SweepDeps` leaves it ready (not parked) because all four are ready,
not failed or missing. A cross-epic `depends_on` in a TaskList is still
worth supporting in the Deliverer; that is not this card.

**Board prerequisite.** `JMC` is not in `PLANE_PROJECTS`, so
`jarvis-board item JMC-1` does not resolve today and the TaskList's
`epic` field carries the epic record job id
(`epic-jobs-mcp-plan-1797294450`) instead of a Plane item id — the
dashboard-friendly precedent. jmc-7 and jmc-8 reference `--item JMC-1`;
whoever picks those up needs the project scaffolded first, the one
supported way:

    plane-epic create "Job system MCP" --identifier JMC
