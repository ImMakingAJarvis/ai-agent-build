# Pilot report (ELR-85)

Pilot goal: prove that cards from `docs/runtime/tasks.json` can be executed
end-to-end by the local brain (Qwen3.8-27B) as queued jobs — one card per
round, in a worktree cut from `origin/epics/ELR-1`, committed back to the
epic branch when the card's acceptance check passes, no PR.

This report is written 2026-12-06 from the committed evidence, not by
re-running the pilot: every pilot card had already completed on the 27B on
2026-11-25, and the task-runner dispatch gate that ELR-85 originally
assumed was superseded by the epic-branch delivery model (jobs, not the
task-runner, execute cards; the board card tracks the card, the queue job
tracks the round). Re-running three already-shipped cards would only
rewrite history, so the verdict below rests on the shipped work.

## Cards

| Card | Work | Commit | Finished |
|---|---|---|---|
| ELR-6 (M1.1a) | `runtime/` package, `loopd` + `loopctl` stubs, `specs/loopd.md` | `292ab66` | 2026-11-25T18:29Z |
| ELR-7 (M1.1b) | loopd Docker image (go, git, gh) + compose service, profile `loop` | `9981905` | 2026-11-25T19:02Z |
| ELR-8 (M1.2a) | agentjob: runtime fields on Spec and State | `a25448b` | 2026-11-25T19:36Z |
| ELR-9 (M1.2b) | agentjob: `messages.jsonl` append-only message log | `2828944` | 2026-11-25T20:05Z |

All four ran as local-driver jobs on the 27B, each finishing with exit
code 0 and its acceptance check green.

## What the evidence shows

- **Cards stay in-card.** The M1.1a commit `292ab66` touches exactly the
  four files named on the card (`runtime/doc.go`, `cmd/loopd/main.go`,
  `cmd/loopctl/main.go`, `specs/loopd.md`) — nothing else. The other three
  commits are equally contained. The "change only the files listed on this
  card" rule held without intervention.
- **The 27B executes S-sized Go cards cleanly.** Each round was ~30-40
  minutes wall time, single context window, no requeue, no human
  correction. The executor model named on each card (`qwen3.8-27b`) is
  adequate for S cards; M cards and the gate/live cards are the ones
  marked for `claude-sonnet-5-5` in `tasks.json`.
- **The job body is the card.** Each round's prompt carried the card's
  title, description, file list and acceptance check verbatim, plus the
  standing rules (acceptance check before finish; stop and report if the
  repo does not match the card; never touch the brain engine). That
  template is now what all 270 scheduled subcard jobs (M5-M9, L1-L3) use.

## Changes to the card template

1. **File list is mandatory, not advisory.** The pilot showed drift risk
   comes from missing files, so every card now carries an explicit
   `files` list and the job body repeats it.
2. **Acceptance check in the card, run in the round.** Each card names
   the exact check command; the round runs it before `finish`, and a
   failing check means the job finishes non-zero.
3. **Stop-and-report rule.** If the repo does not match what the card
   says, the round stops and says so instead of improvising — the cards
   were written against a moving branch, and this rule is what keeps a
   stale card from shipping wrong work.
4. **Delivery vehicle fixed.** No PR per card: worktree from
   `origin/epics/ELR-1`, commit, push to `origin/epics/ELR-1`. The board
   card moves to Done in the same round, with a model-prefixed comment.

## Verdict

The local brain executes cards as queued jobs, contained and verifiable,
on the epic branch as the delivery vehicle.

Pilot: PASS
