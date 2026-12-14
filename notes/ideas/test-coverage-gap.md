# test-coverage-gap — the gate passes because the interesting code has no tests next to it

## What `go test ./...` actually proves (measured)

Main module: **95 packages, 199 test files, ~1,213 `Test*` functions**
(cmd 306, internal 874, scripts 8 bash/py). `reel/` is a separate module
with its own CI — the root gate does not cover it.

Coverage is heavily concentrated: `internal/agentjob` (128 tests),
`internal/hermes`, `internal/planworker`, `internal/dashboard`,
`internal/queue`, `internal/capworker`, `internal/bridge`, `internal/plane`,
`cmd/jarvis-chat` carry most of it. Everything else is thin or bare.

- **Zero-test internal packages** (real logic, not thin wrappers):
  `internal/config` (293 lines), `internal/metrics` (260),
  `internal/engine` (163 — the systemctl start/stop/health engine-manager
  used for swaps), `internal/notifier` (129). Most `cmd/` zero-test
  packages are thin wrappers over tested internals — not a concern.
- **Tautologies: not found.** I sampled the 25 smallest test files
  (17–59 lines each, e.g. `planeassign_test.go`, `queue/consumer_declare_test.go`);
  they all make real assertions. The problem is untested surface, not fake
  tests.
- ~30 `t.Skip`s, nearly all in `*_live_test.go` (need a live broker/HA) —
  legitimate gating, not a hole.

So the gate proves: the code in ~10 packages behaves, and nothing panics
in the other 85.

## The five incident behaviours, checked against their tests

1. **job-store recovery & finish transitions — best covered, one real gap.**
   `internal/agentjob` tests restart idempotency, migration, ingest
   idempotency, yield/finish interplay, wake timeouts. But `Store.Recover()`
   (store.go:467, the Claimed/Running/Paused × dead-PID sweep) has only one
   indirect test, and the `finish()` transition table (run.go:1068) is not
   tested per-state. Subtle case: Finish on a **Ready** job keeps status
   Ready *and* still stamps `FinishedAt` (the `!yielded` branch) — a
   status/FinishedAt inconsistency with no test. This is the loop's spine;
   a table test over (status × exitCode → resulting status, FinishedAt,
   queue membership) is the single highest-value remaining test here.

2. **kshadow parity check — thinnest coverage.** `internal/kshadow/parity.go`
   (`Report()`, the whole point of the shadow) and `mirror.go` (337 lines)
   have **zero tests**; only state round-trip and attribution are tested.
   A parity regression means the dashboard tile and `jarvis-kq parity`
   silently lie — exactly the drift the Kafka migration cannot afford.
   `Report()` takes interfaces (State/Admin/Kafka), so a table test with
   fakes is trivial: (amqp counters × shadow counts → row status),
   including the documented fallback when the admin API is unreachable.

3. **Swap-window bracket — auto path covered, manual path bare.**
   `cmd/resourced` window controller: 17 tests (lifecycle, unacked, rule 3,
   brain-wait, stale marker, retry, game/voice holds) — good. But
   `scripts/jarvis-swap` is **771 lines of bash, zero tests**: handoff
   file, `--force` gating, health polling, the watchdog-maintain failsafe
   that "the brain is never stranded off" rests on. The stranding failure
   would happen in the bash, not in resourced.

4. **Discord notify delivery check — it is agent behaviour, not code.**
   "Verify via API, never re-run blindly (delete own dupes via DELETE)"
   lives in CLAUDE.md and my memory — nothing in the repo enforces it.
   What *is* code: `chat.Notify` is a 6-line wrapper, and `split()`
   (discord.go:440, 2000-char chunking) has no test — a boundary bug would
   silently truncate or split mid-code-block. A real delivery check
   (list channel messages, dedupe) would be a feature, not a test.

5. **Notes-PR tail merge — no code exists to test.** It is a manual git
   procedure (union against origin/main, "verify pure insertions"). Both
   incidents (#214-style dropped lines; #203 shipping conflict markers
   into main) are procedure failures. The union algorithm itself is a
   ~50-line pure function once scripted (main content + working-tree tail
   → union; assert pure insertion; reject conflict markers).

## Options

- **A. agentjob transition-table test** — table over Recover's sweep and
  finish() per (status × exitCode), asserting status + FinishedAt + queue
  membership. ~100 lines, existing store fakes. Protects the loop spine.
- **B. kshadow parity table test with fakes** — ~80 lines, zero new
  infrastructure. Protects the Kafka migration's only health signal.
- **C. Script the notes union** (`jarvis-notes-union`, or a Go command) +
  table tests incl. marker rejection — converts a recurring incident class
  from agent discipline into a checked invariant.
- **D. bats tests for `scripts/jarvis-swap`** — handoff file, force gate,
  state parsing. Only worth it if swap incidents recur.
- **E. `chat.split` boundary tests + Notify error path** — 30 lines, cheap,
  do it alongside B.
- **F. Fill zero-test internal pkgs** (config/metrics/engine/notifier) —
  mostly thin wrappers; lowest value.

## Recommendation

**B, then A** — both are small pure-Go table tests with existing fakes,
and they are the only two of the five where the *core* logic (not a
wrapper, not a script, not a procedure) currently has zero tests.
Then **C**: it is one small script + tests and removes the most
recurring incident class in the notes history. Skip D and F for now;
E piggybacks on B's PR.
