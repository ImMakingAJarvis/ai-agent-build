# Open-source decisions

Hand-written companion to the OSR groundwork (`docs/work-board/oss-release-plan.md`,
card osr-6). One section per open question; where the call is Nathan's, it says
so. Nothing here changes code — it records the inputs the release cards decide on.

## Licence

| licence | what it allows | what it means for a self-hosted AI system |
| --- | --- | --- |
| MIT | Use, copy, modify, merge, publish, distribute, sublicense and sell — almost anything — as long as the copyright notice and the "no warranty" disclaimer travel with the code. | Maximum adoption and the fewest constraints on plugins and forks: a plugin author keeps their own terms, and a stranger can build a closed product on the kernel. The flip side is that nobody has to share improvements, and there is no patent grant, so a large downstream player could still assert patents against the queue/slot protocol. |
| Apache-2.0 | The same permissions as MIT, plus an explicit patent grant from contributors and a defined contribution-licensing clause; requires a `NOTICE` file. | The common choice for infrastructure: patent peace matters for a system that schedules hardware and models across nodes, and the contribution clause keeps incoming patches licensable without a CLA. Slightly more boilerplate than MIT for the same practical freedoms. |
| AGPL-3.0 | Same use/modify freedoms as GPL, but any modified version made available to users over a network must offer the complete corresponding source. | Closes the hosted-fork hole: a stranger who runs a modified copy as a service must share their changes. The cost is real for this system — it scares off some adopters, and a copyleft kernel next to permissive plugins is exactly the licensing fight the plan wants to avoid. |

The two lines the epic fixes: **Apache-2.0 is the common choice for
infrastructure; AGPL if hosted forks must share changes.** Beyond those two
lines this card makes no recommendation — the licence decision lands in oss-9
and is Nathan's. (Facts, not recommendation: the tree today carries an MIT
`LICENSE`, and the plan's §6 currently proposes MIT for the kernel.)

## Name

"Jarvis" cannot ship (live trademark). Five placeholder candidates were
checked for GitHub-username availability with `gh api users/<name>` on
2026-12-14 (`gh` was available; 404 means free):

| candidate | direction (plan §6) | `gh api users/<name>` | free? |
| --- | --- | --- | --- |
| `hearth` | the hearth / the house | HTTP/2.0 200 OK | no — taken |
| `slotforge` | the queue / the slots + the forge | HTTP/2.0 404 Not Found | **yes — free** |
| `smithery` | the workshop / the forge | HTTP/2.0 200 OK | no — taken |
| `steward` | a steward | HTTP/2.0 200 OK | no — taken |
| `emberline` | the hearth (an ember keeps the house warm) | HTTP/2.0 404 Not Found | **yes — free** |

These are placeholders, not decisions — Nathan picks the name (oss-9 presents
the shortlist with evidence). Standing note: **domain and trademark checks
are manual.** `gh api` covers GitHub usernames only; a name that is free on
GitHub can still collide with a domain, a PyPI/npm/crates.io package or a
trademark, and those checks need a human with a browser. Whatever is picked:
no "Jar", no "Jarvis", no Iron Man references.

## Packaging

**Docker-compose bundle + install script.** This is the shape the target
architecture is already written for. What survives into the release is the
kernel line — one job queue, one scheduler (`resourced` with leases), the
buses (RabbitMQ, Redis), the wait/wake switchboard, the capability catalog and
the spec discipline — and the plan's four compose profiles (`core`, `slots`,
`faces`, `plugins`) map those survivors onto what a stranger actually needs,
replacing the all-or-nothing 44-service stack. One idempotent `install.sh`
(detect docker, detect GPU, write `config/facts.local.yaml` from the example,
generate the secrets, start the profile) replaces the 132 hand installers, and
versioned images per semver tag replace the detached-checkout deploy tree. The
spec discipline comes along for free: `go test ./specs/` is the CI job that
keeps the System map — generated from the same specs — honest after install.
The stateful buses run as containers with volumes, which is how the prototype
runs today minus the personal `house` services.

**Helm chart.** The architecture's unit of placement is the *slot*: a machine
that joins `resourced` through a lease, reports its engines (cuda, vulkan/igpu,
metal, remote capworker nodes) as devices, and takes no jobs with it when it
leaves. Helm charts Kubernetes deployments — homogeneous pods in a cluster it
controls — not heterogeneous hardware with a GPU here, an iGPU there and a
laptop joining over a lease. Charting the kernel would mean modelling the
stateful buses (RabbitMQ, Redis, postgres) and GPU device plugins that most
clusters do not have, and the quickstart promise ("clone → `install.sh` → one
job through the queue") becomes a cluster-bootstrap promise. Verdict: not the
release shape. Keeping the images free of host-path assumptions leaves a
community chart possible later, but it is a downstream wrapper over the
compose bundle, not a parallel product.

**Single binary with embedded services.** Tempting, because the plan collapses
the repo to one module for the kernel and the loop, queue, switchboard and
capability catalog are Go already. But what the target architecture keeps is
*separation*: engines are slots outside the process, the buses are external
systems, faces are plugins above the kernel line, and observability (token
ledger, exporters, sched-audit) runs beside the kernel. Embedding everything
in one binary would collapse the kernel/plugin line and the slot model into a
single process — the all-or-nothing problem in a new costume — and would force
an evaluator to run the whole system to exercise one piece of it. A single
binary for the *CLIs* (the queue, the bus and the scheduler clients) fits the
architecture and is worth doing; a single binary for the *system* is not.

## Secrets plan

Derived from `docs/oss/scrub-report.md` (generated by `scripts/oss-scrub-scan`
on 2026-12-14 from commit `cca04a8`; the report is script output — re-run the
script, never hand-edit it).

- **Rotate every key-material hit listed in the report** before the public
  tree is cut. The report lists them by pattern family — `key-ghs`, `key-ghp`,
  `key-anthropic`, `key-slack`, `key-pem` — across test fixtures,
  `runtime/redact/redact.go`, `docs/work-board/review-bot-plan-rvb.md` and
  `docs/runtime/tasks.json`. The report masks every value and no value is
  repeated here; rotation happens against the live stores (the dashboard
  secret store, the GitHub app installation, Anthropic, Slack) and each listed
  hit is ticked off in the report's successor run.
- **Fresh history, not a rewrite.** The report found key material in history —
  it quotes "Distinct commits containing key material: 10" — and its rule is
  that more than zero dirty commits means the release ships a fresh repo (one
  initial commit), not a rewritten one. The new public repo is therefore
  created empty and seeded with the scrubbed tree as a single initial commit;
  the old history stays private, untouched.
- The working-tree personal-data hits (3436 across 1556 files: box IPs,
  emails, names, home paths, board orgs) are the scrub gate's job (oss-8,
  oss-10), not this plan's; this card fixes only the secrets and history rule.

## Success criteria that gate starting

Nathan edits this list — it is his gate, seeded with the epic's examples.
Nothing starts until every box is ticked:

- [ ] JDB and plugins epics done
- [ ] Clean-machine install in under 30 minutes from the README
- [ ] No personal data in scrub-report
- [ ] Every kept service has a spec
- [ ] Nathan has used it a full week without touching personal config