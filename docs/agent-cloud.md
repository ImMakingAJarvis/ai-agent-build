# agent-cloud (cloud rounds)

`agent-cloud` is the second dispatch lane: it runs the sonnet/opus jobs from
the job store next to `agent-run`, each in its own worktree, so a paid round
no longer waits for a local round to end and the brain no longer sits idle
while a sonnet round runs. It is a systemd service (`systemd/agent-cloud.service`,
script `scripts/agent-cloud`), active only with `AGENT_LANES=split`: agent-run
then takes the local lane and this loop takes the cloud lane
(`jarvis-jobs next -lane cloud`, full auto only). Up to `cloud_workers`
parallel loops run (default 1, range 1..6).

The full mechanics — lane split, NoBrakes markers, signal directories,
`needs-brain` jobs and the brain hold, the credit-balance fallback — are in
**specs/agent-cloud.md** and **docs/agent-lanes.md**. What follows is what
every cloud round shares with every local round.

## Job notes (`job-notes.md`)

Cloud rounds run through the same round runner (`internal/agentjob` +
`internal/runner`) as local rounds, so the job-notes rule is identical: each
round is asked to write a `job-notes.md` of at most 40 lines in its worktree
root — decisions made and why, discoveries a future round needs, gotchas, and
what is left. Code-level facts go in code comments; the change itself belongs
in the commit and the PR, not in the note.

- The runner stores the notes under the job in `job_files` (as
  `job-notes.md`); the dashboard job page shows them.
- A round that wrote no notes gets the fallback: the runner logs
  `job notes missing` and stores the round's final result text instead,
  capped at 200 lines.
- Notes longer than the cap are truncated with a `…(truncated)` marker rather
  than failing the round.

## Round transcripts

Same as the local lane: the raw stream no longer goes to stdout (only the
loop's `==>` lines remain in the service logs). It is written to
`/var/lib/jarvis/transcripts/<job>-<round>.jsonl` and compressed to
`<job>-<round>.jsonl.zst` at round end; the compressed path is recorded in
`jobs.transcript_ref` and shown as a link on the job page. Transcripts are
write-only — nothing reads them back to run a job — and they are pruned after
`TRANSCRIPT_KEEP_DAYS` (default 30) days by `scripts/jarvis-transcript-prune`
on the 03:30 nightly timer (`jarvis-transcript-prune.timer`, installed by
`scripts/install_transcript_prune.sh`). Details in
docs/agent-run.md, "Round transcripts".