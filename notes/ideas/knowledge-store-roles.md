# knowledge-store-roles — who owns which fact, and the one rule that stops triply-restated facts

**Scope.** The sibling think notes each police one store: `docs-index` (docs/),
`memory-index-hygiene` (MEMORY.md + fact files), `notes-workflow-review`
(notes/ persistence). This note covers the *between* — the ownership matrix,
sync/retention, and the single write-time rule. It re-litigates no per-store
decision.

## What I found

**The five stores are not peers; they sit in three layers.**

1. **Derived reader** — the vector graph (jarvis-memory, 3,551 docs from five
   source tags: past job records 1,188, job store 2,080, kanban 145, queue 2,
   repo-doc 136; notes pushed by `jarvis-notes`). It owns nothing, is rebuilt
   every 15 min, and a search hit is a pointer (source+path), not a fact.
2. **Canonical, versioned** — `specs/` (per-service, machine-checked by
   `go test ./specs`, draws the System map), `docs/` (runbooks, reference,
   plans, captures), and — outside the job's list of five — the two
   CLAUDE.md files: the always-loaded instruction layer the other stores
   promote *into*.
3. **Working record, high churn** — `notes/` (conversations, ideas, audits,
   agent-progress, agent/{done,system,asked}) and MEMORY.md (index always
   loaded, fact files on demand).

**Drift is real and measurable.** The single fact "how much of the 4090 does
the brain hold at idle" sits in four static places with three different
numbers: `docs/local-brain.md:21` (~18.5 GB), `specs/engine.md:50` (~18.5 GB),
agent CLAUDE.md line ~119 (~18.5 GB) and line ~164 (~17.6 GB) — while today's
round snapshot says 19.6/24.0 GB. Root cause: it is a **live-state** fact, and
no store is forbidden from freezing live state. Config facts are the same
class but benign: port 11434 appears in 15+ spec/doc files; each is a
legitimate *use*, but only `specs/engine.md` should be the *definition*.

**Two distinct failure modes, two distinct remedies:**
*restatement* (fact copied into N stores) needs a write-time rule;
*staleness* (a copy goes out of date) needs retention/TTL — which the
siblings already cover.

## The one rule: one home, one link — and config vs. state

**One home, one link:** every fact has exactly one owner (matrix below). A
non-owner that needs the fact writes a pointer (`specs/engine.md`,
`[[slug]]`, "see docs/brain-swap.md"), never a copy. This generalizes
memory-index-hygiene's R3/R4 from the memory store to all five. It costs one
thought at write time; the canary audit (option 4) is the enforcement net,
not the rule itself.

**Config vs. state:** specs owns *config* (what should be: ports, quant,
ctx, env var names). The round snapshot (`jarvis-stack-status`) owns
*state* (what is: VRAM now, containers up, queue depth). A static store may
carry state only **qualitatively** ("the brain holds most of the 4090 →
photos run in the swap window"); the number belongs to the snapshot. This
alone kills the 18.5/17.6/19.6 class.

## Ownership matrix

| Fact kind | Owner | Where else it may appear |
|---|---|---|
| Per-service facts: ports, env *names*, health, deploy, deps, failure modes | `specs/<id>.md` | runbooks link; memory only for a gotcha the spec lacks |
| Procedures / runbooks (how to do X) | one doc in `docs/` | CLAUDE.md carries a one-line trigger, never the body |
| Standing rules / agent behaviour | the two CLAUDE.md files | memory: never (R3) |
| Learned gotchas / environment quirks (else re-discovered) | MEMORY.md | promote to docs/specs when durable + general, then delete |
| What happened (rounds, verbatim decisions) | `notes/conversations/` | graph (derived) |
| Shipped / system / asked standing record | `notes/agent/*.md` | done.md holds *pointers* (PR #n), never a restatement |
| In-flight job state | job store + `notes/agent-progress-*.md` | memory: never (it expires) |
| Dated one-off artifacts | `docs/captures/` (docs-index convention) | not notes/ |
| All of the above, searchable | the vector graph | derived — never an owner, never cited as source |

## Sync + retention (who updates whom, when)

- specs → System map: automatic on dashboard rebuild (already true).
- notes → graph: `jarvis-notes` push immediate + 15-min reindex (already true).
- docs → graph: reindex snapshot (already true).
- CLAUDE.md: explicit promotion PR only (model-swap-knowledge-gap), never
  auto-synced.
- MEMORY.md: written at job end; a recalled fact proven stale is fixed or
  deleted in the same round (memory-index-hygiene R1–R6: TTL on date-bound
  facts, 4 KB cap, monthly pass).
- Retention: specs — never deleted while the service lives (go test
  enforces); docs — never deleted, captures *moved* not deleted;
  notes/conversations — append-only, keep forever (2.7 MB, cheap,
  searchable); agent-progress — **ephemeral**, archived at job end (five
  currently sit at notes/ root, some for finished jobs); memory — per
  R2/R5/R6; graph — none (rebuilt).

## Division of labour with the siblings

- **docs-index** → inside docs/: the map, captures convention, frontmatter
  if the set passes ~150 files.
- **memory-index-hygiene** → inside MEMORY.md: pruning, TTL, caps, R1–R6.
- **notes-workflow-review** → inside notes/: the persistence/backup path
  (its option C).
- **This note** → *between* them: the matrix, one-home-one-link,
  config-vs-state, the sync table. The constitution; the siblings are the
  per-store housekeeping law.

## Options (for the 08:00 digest)

1. **Ship the matrix as `docs/knowledge-stores.md`** — one page (this
   note's content), a docs-only PR, linked from the notes sections of both
   CLAUDE.md files.
2. **De-freeze the static stores of state** — strip the VRAM numbers from
   `specs/engine.md:50`, `docs/local-brain.md:21` and the two agent-CLAUDE.md
   spots; keep the qualitative rule; the snapshot owns the number. Same pass
   turns contradiction-style memory entries (the
   `evb-done-line-via-jarvis-notes` class) into pointer-only entries.
3. **One-line write-time rule in both CLAUDE.md files** — "Before writing a
   fact, name its owner per docs/knowledge-stores.md; a non-owner writes a
   pointer, not a copy." Highest leverage: it acts at write time, before
   drift exists.
4. **Canary audit** — a monthly think round greps a short canary list
   (ports, key paths, VRAM numbers, open-PR states) across the five stores
   and reports restatements to the digest. The enforcement net for 1–3; can
   fold into memory-index-hygiene's R6 monthly pass.
5. **Archive the five finished `notes/agent-progress-*` files** — one-line
   cleanup demonstrating the retention rule; can ride the notes-workflow-
   review option-C work.

## Recommendation

**1 + 2 + 3 now** (one small docs PR + one CLAUDE.md edit, or a single PR
touching both), **4 as the standing cadence**, **5 when convenient**.
Rationale: 1–3 change what gets *written* (write-time, near-zero cost each);
4 catches what slips through (audit-time, one think round a month); and every
sibling stays in its lane — nothing here reopens a per-store decision.
