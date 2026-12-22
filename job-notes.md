# job-notes — improve-jobs-list-title-field

## Decisions
- **The job's premise was stale, and I said so instead of building it.** `jarvis-jobs list -json` already carries the title at `.spec.title` (2558/2627 jobs); `/api/jobs` carries `title` on 48/50 records; `/parked` and `/failed` already print it under the id link. Building "titles in the list output" would have been rebuilding shipped work.
- **No top-level `title` key added to the CLI contract.** `cmd/jarvis-jobs/main.go`'s "The JSON contract" comment forbids shape changes without a version bump. The confusion that produced this job is fixed by naming the path in `list --help` and `specs/jarvis-jobs.md` instead.
- **`queueJob.Title` left raw on purpose.** `/api/queue`'s title feeds the inline Edit dialog, which prefills from it and posts it back through `/api/queue/edit` → `st.Edit`. A synthetic label there would be persisted into `job.json` as a job's real title on the next save. Do not "fix" blank queue titles by substituting a label.
- **Parent label, not the brief's first line.** Every title-less job is a `spawn_task` side-task and all of them open with the identical "Fix side-task. Your parent job's tool call failed…" line — a brief fallback would fill the pile with the same text. The parent id/title is unique and says where the failure happened. One level deep only.

## Discoveries for a future round
- Title-less jobs are real and ongoing: 8/184 parked, 7/112 failed, all `task-*`/`review-*` side-tasks. Their `job.json` has `title: ""` and no `spec` wrapper — the CLI's `spec` object *is* job.json, so `spec.title == ""` means the job was created without one.
- The dashboard's Recent Jobs table had no title column at all; `JobRecord.Title` was already populated and simply unused by the template.
- `displayTitle` existed but was wired only into `waiting.go` and `workers.go`. It is now also a template func (`jobLogFuncs`).
- Live-verification recipe that does not touch the running service: `docker build -f docker/jarvis-go/Dockerfile --build-arg BIN=cmd/dashboard -t <tmp tag> .`, then run it on a spare port with the same `--env-file`, `-e HOME=/home/agent`, `-e DASHBOARD_ADDR=:8099`, a throwaway `RABBITMQ_URL`, the data dirs mounted **`:ro`**, and an empty scratch dir over `…/jarvis/secrets`. Without `HOME` it panics on `/.local`; without the secrets scratch it panics on `chmod … read-only file system`. The throwaway read the real store (184 parked, same as `:8080`).

## Gotchas
- `gofmt -l` flags ~30 dashboard files at HEAD — the repo is not gofmt-clean under this Go version. Do not reformat unrelated files; check `git show HEAD:<file> | gofmt -d` before blaming your edit.
- `jarvis-discord notify --item none` fails ("none" is not a Plane id). Call it with no `--item`.
- `jarvis-notes add` writes to the **live** checkout's `notes/agent/`, not the worktree's. The worktree note is still what the Stop hook wants.

## What is left
- PR #879 is open, MERGEABLE, not deployed. The dashboard image runs older code until it merges — deploy is a compose build of `dashboard`, not a config change.
- A *failed*-page side-task row is unit-tested only: none of the 7 untitled failures is inside `/failed`'s shown window, so there was no live row to look at. Say so if asked for live proof of that page.
- The queue's ready set has no untitled jobs today, so the queue surface has no observed blank titles — it was left alone deliberately, not overlooked.