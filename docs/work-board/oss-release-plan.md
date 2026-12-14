# Clean open-source release under a new name (OSR) — later

Nathan (voice, 2026-12-13): "this whole system is a prototype ... at
some point take everything we have, write down a big spec, and release
it as a full open-source product", under a new org and a new name (not
"Jarvis"), with the lessons learned and without the dead code and stale
references.

**Not urgent.** This epic does the groundwork only: inventories,
reports and drafts that Nathan reads before deciding to start. No card
here changes code, services or the repo's history. Implementation
cards come later, in a second plan, after Nathan signs off on the
success criteria (osr-6).

Epic: **OSR-1**, Plane project "Open-source release". Written against
origin/main `2cd2b7f` (2026-12-14). Every card is for the local
implementer (qwen4): small, spelled out, with a runnable check. All
output goes under `docs/oss/`.

## What exists to build on

- `specs/*.md`: one spec per service with YAML front matter (`id`,
  `name`, `summary`, `group`, `kind`, `status`, `compose`, `binaries`,
  `ports`, `docs`, `depends_on`). `specs/specs.go` parses it; the
  System map at `/map` draws it. This is the inventory's source.
- `config/models.yaml` and `config/facts.yaml`: the central model
  registry and shared facts.
- `docs/work-board/*.md`: the plans, the best record of decisions and
  of what was tried and dropped (for "lessons learned").
- Personal data known to be in the tree: the box's LAN addresses
  (`111.1.2.x`), Discord ids, Nathan's name and GitHub login, the
  Plane URL, `/home/agent` paths.

## Cards

| id | driver | depends | title |
| --- | --- | --- | --- |
| osr-1 | local | – | `scripts/oss-inventory`: core / personal / dead classification from the specs |
| osr-2 | local | – | `scripts/oss-scrub-scan`: personal-data and secret scan report (tree + history) |
| osr-3 | local | – | dead-code report: Go packages and scripts nothing uses |
| osr-4 | local | osr-1 | lessons learned: one page per subsystem from the plans and incidents |
| osr-5 | local | osr-1, osr-3, osr-4 | target architecture draft: what survives, what is replaced |
| osr-6 | local | osr-2, osr-5 | licence, name, packaging options and the success criteria that gate the start |

---

### osr-1 — `scripts/oss-inventory`: core / personal / dead from the specs (driver: local)

**Files:** new `scripts/oss-inventory` (Python 3, standard library
only, executable), `scripts/test_oss_inventory.py`, output
`docs/oss/inventory.md`; `specs/jarvis-stack.md` docs list gains the
script (the spec test requires a spec to claim new scripts; check
`specs/README.md` for the rule and follow it).

**Behaviour.**
- Read every `specs/*.md` except `README.md` and `_template.md`; parse
  the front matter between the first two `---` lines (simple
  `key: value` and `[a, b]` lists are enough; skip `depends_on`'s
  nested lines except the `to:` values).
- Classify each spec, first rule that matches wins:
  1. `status` is `retired`, `inert`, `deprecated` or `planned`, or the
     summary says "inert" → **dead**;
  2. `group` is `external` → **external** (a dependency, not ours);
  3. id or summary mentions any of: `jellyfin`, `sim-racetrack`,
     `home-assistant`, `ha`, `nas`, `moshi`, `art`, `photo` → **personal**
     (keep this list at the top of the script as `PERSONAL_HINTS`);
  4. else → **core**.
- Write `docs/oss/inventory.md`: a table per class with columns
  id | name | kind | summary | depends on, then counts per class, then
  a "needs a human call" list: every spec where rule 3 matched only on
  the summary.
- `--json` prints the same as JSON for later cards.

**Check:** `python3 scripts/test_oss_inventory.py` (three fake specs in
a temp dir → one per class) and `scripts/oss-inventory && test -s docs/oss/inventory.md`.

### osr-2 — `scripts/oss-scrub-scan`: personal data and secrets report (driver: local)

**Files:** new `scripts/oss-scrub-scan` (Python 3, standard library),
`scripts/test_oss_scrub_scan.py`, output `docs/oss/scrub-report.md`;
the spec that claims scripts (as osr-1).

**Behaviour.**
- Patterns (a list at the top of the script, each with a name):
  private IPv4 (`10.`, `172.16–31.`, `192.168.`) and the box's
  `111.1.2.` addresses; Discord snowflakes (`\b\d{17,20}\b` near the
  words discord/user/channel/owner on the same line); emails; the
  strings `Nathan`, `nathan`, `Nathan219`, `/home/agent`,
  `ImMakingAJarvis`; key material (`-----BEGIN`, `ghs_`, `ghp_`,
  `sk-ant-`, `xox[abp]-`, `AKIA[0-9A-Z]{16}`).
- Scan the working tree with `git ls-files` (skip binary files and
  `notes/`), then the history with
  `git log --all -p --no-color -G '<the key-material patterns joined>'`
  for key material only (history is big; names in history are expected).
- **Never print a matched secret value.** For key-material hits write
  only file, line (or commit), pattern name and the first 4 characters
  followed by `…`.
- Report: counts per pattern; top 30 files by hits; every key-material
  hit in the tree and in history (that is the "must rotate or
  rewrite" list); a closing section "History: rewrite or fresh repo?"
  with the count of commits that contain key material.

**Check:** `python3 scripts/test_oss_scrub_scan.py` (a temp git repo
with a fake `ghp_` token in one commit → reported with only `ghp_…`,
the full value absent from the report) and
`scripts/oss-scrub-scan && test -s docs/oss/scrub-report.md`.

### osr-3 — dead-code report: Go packages and scripts nothing uses (driver: local)

**Files:** new `scripts/oss-deadcode` (bash), output
`docs/oss/dead-code.md`; the spec that claims scripts.

**Behaviour.**
- Go: `go list -f '{{.ImportPath}}' ./internal/...` for all packages;
  `go list -deps ./cmd/... ./reel/... 2>/dev/null` for the used ones;
  the difference (minus `_test`-only packages) is "internal packages no
  binary imports".
- Commands: every `cmd/<x>` that no spec lists in `binaries`.
- Scripts: every file in `scripts/` that is not referenced by name in
  any other file of the repo (`git grep -l -w <name>` minus itself),
  not claimed by a spec, and not a test.
- Write the three lists to `docs/oss/dead-code.md`, each with a "why it
  might still be alive" column left blank for Nathan.

**Check:** `bash scripts/oss-deadcode && grep -c '^| ' docs/oss/dead-code.md`
prints a number; `go test ./specs/` passes.

### osr-4 — lessons learned: one page per subsystem (driver: local)

**Files:** new `docs/oss/lessons.md`.

**Steps.** For each subsystem in this list — job queue and store,
scheduling and resources (resourced), model engines and swapping,
reviews, Plane/board sync, chat and voice, error queue, deploy — read
the matching plans in `docs/work-board/` and grep
`notes/agent/system.md` and `docs/` for "incident", "lesson", "never",
"2026-". Write, per subsystem, at most 8 bullets in this form:
"**What we did** → **what went wrong / what we learned** → **what the
product should do**", each with a source link (file path). Include the
2026-12-13 duplicate cloud rounds and the file job store's race (the
JDB plan) as entries.

**Check:** `docs/oss/lessons.md` exists, has one `## ` heading per
subsystem in the list, and every bullet has a file path
(`grep -c '\](' docs/oss/lessons.md` ≥ number of bullets).

### osr-5 — target architecture draft (driver: local)

**Files:** new `docs/oss/architecture.md`.

**Content** (fixed outline; fill each part from osr-1, osr-3, osr-4
and the plans named):
1. **Goal in one paragraph**: an AI operating system for one home
   machine that grows into a small cluster: one job queue, one
   scheduler handing out slots, plugins as reflexes.
2. **What survives** (from inventory "core"): one line each.
3. **What is replaced**, with the plan that replaces it: the file job
   store → Postgres (`jobs-db-plan.md`); hand-rolled listeners →
   plugins (`plugins-plan.md`); per-machine scripts → nodes
   (`mac-node-plan.md`); the DeepSeek super agent trial outcome
   (`deepseek-superagent-plan.md`) as an open question.
4. **What is left out** (inventory "personal" and "dead").
5. **Configuration**: everything personal moves into one config file
   (list the keys: owner, Discord, Plane URL, LAN addresses, model
   paths), with `config/models.yaml` and `config/facts.yaml` as the
   pattern.
6. **Open questions for Nathan** (numbered).

**Check:** the six headings exist; every "replaced" line links a plan
file that exists (`ls` each path).

### osr-6 — licence, name, packaging options and the gating success criteria (driver: local)

**Files:** new `docs/oss/decisions.md`.

**Content.**
- **Licence**: a table of MIT, Apache-2.0, AGPL-3.0 with one line each
  on what it allows and what it means for a self-hosted AI system; no
  recommendation beyond "Apache-2.0 is the common choice for
  infrastructure; AGPL if you want hosted forks to share changes".
- **Name**: Nathan picks it. List 5 placeholders only to test the
  checks: for each, `gh api users/<name>` (404 means the org name is
  free) and a note to check the domain and trademarks by hand.
- **Packaging**: docker compose bundle + one install script vs. a Helm
  chart vs. a single binary with embedded services; one paragraph each,
  tied to what osr-5 keeps.
- **Secrets plan**: from osr-2: rotate every key-material hit; start
  the new repo with a fresh history (recommended when osr-2 found key
  material in history) or rewrite.
- **Success criteria that gate starting** (a checklist Nathan edits):
  e.g. the JDB and plugins epics done; install on a clean machine in
  under 30 minutes from the README; no personal data in `scrub-report`;
  every kept service has a spec; Nathan has used it a full week without
  touching personal config.

**Check:** the five headings exist; finish with
`jarvis-discord notify --item OSR-1 "OSR groundwork ready for review: docs/oss/"`.
