# The merge gate audit — is `merge_allow` enforced?

Written 2026-12-21 by improve job `improve-merge-allow-empty-audit`. It
answers one question the stack has been asking itself for a month:
`config/review.yaml` carries

```yaml
# Empty until Nathan adds a model id. No model merges to main while this is empty.
merge_allow: []
```

and `origin/main` took merges anyway. Short answer: **the comment describes
an intention, not a gate.** Nothing in the repo, and nothing in GitHub's
settings, refuses a merge because `merge_allow` is empty. What actually
protects `main` is the written rule every round follows ("I review and
merge", "It does not merge to `main` unless its id is in `merge_allow`")
plus Nathan merging by hand — and that held for every merge since
2026-12-16, but not before.

## What the code says

- `internal/reviewcfg` loads the list (`MergeAllow []string`
  `yaml:"merge_allow"`, `internal/reviewcfg/reviewcfg.go:28`). Loading is
  real and tested (`reviewcfg_test.go` asserts the repo's own file is
  empty).
- The gate itself is `reviewturn.Decide` (`internal/reviewturn/merge.go`):
  stamps, turn-not-pushed, turn token, not held, actor on `merge_allow`.
  It is correct code.
- **`Decide` has no caller.** `grep -rn "internal/reviewturn" --include=*.go .`
  returns exactly two files outside the package: `cmd/review-sweep/main.go`
  (imports `reviewturn.AuthorJob` only) and `cmd/rev-seed/main.go` (a
  seeded job list). `grep -rn "MergeAllow"` matches `reviewcfg.go`, its
  tests, `reviewturn/merge_test.go` and docs — never a service. So
  `TestMergeAllow` is the only runtime-facing behaviour of the empty list,
  and it asserts the *config*, not a merge.
- No service or script merges either. `internal/reviewmerge` only *reacts*
  to a merge ("a merge counts as the review approval", woken by the
  `pull_request` webhook); `cmd/review-sweep` says so at `main.go:98`
  (its merge listener was cut over in PR #662); the review-bot plugin tells
  its own rounds "Do not open a new PR and do not merge"
  (`internal/plugins/reviewbot/fix.go:83`).

## The merge tally (verified against GitHub)

`gh pr list --state merged --json number,mergedBy,mergedAt`, run
2026-12-21:

| window | merged by `Nathan219` (owner) | merged by `thisappismakingajarvis[bot]` |
| --- | --- | --- |
| last 20 PRs (#712 → #733, 2026-12-16 → 12-21) | 20 | 0 |
| last 100 PRs | 57 | 43 |
| last 300 PRs | 208 | 92 |

All 92 bot merges fall in one window: **2026-12-15T04:49:54Z →
2026-12-16T00:03:05Z** (~19 h, during the jobs-db cutover). Nothing has
been merged by that identity since. Every merge commit's committer is
`GitHub <noreply@github.com>`, i.e. a server-side merge, not a local
`git merge`.

Sampled timeline, PR #701:

```
gh api repos/ImMakingAJarvis/ai-agent-build/issues/701/timeline
  {"actor":"thisappismakingajarvis[bot]","event":"merged","created_at":"2026-12-15T23:58:54Z"}
```

Those PRs were also *authored* by the app, so the pattern is
open-and-merge under the same installation identity — no repo script does
it, which leaves a round running `gh` with the app token (or a human using
that token) as the actor. The repo's notes for 2026-12-15 do not record a
batch merge, so who authorised it is not established here; the actor is.

## GitHub-side settings

The repo has one ruleset on the default branch, `Protect Main`
(id 27689453, enforcement `active`), and it contains two rules:
`deletion` and `non_fast_forward`. No required review, no
restrict-that-can-merge list, no bypass actors. So GitHub does not refuse
a bot merge either — which is consistent with the 92 above.

## What this means

1. `merge_allow: []` is **advisory**. It binds models that read
   `docs/agent-loop.md` / `docs/agent-claude.md` and the reviewer prompt,
   and it is asserted empty by a test. It does not stop anything.
2. The comment in `config/review.yaml` overstates that: read as a
   description of the system it is false, and 92 merges are the evidence.
3. The convention has held since 2026-12-16 — the last 20 merges are all
   the owner's — so this is a latent gap, not an active breach.

## Enforcement

Filed as proposal **imp-20261221-1e9ef8** ("merge_allow is a convention,
not a gate — enforce owner-only merges to main", area `review`), three
pieces in increasing cost: a daily merge-actor audit that Discord-notifies
on a non-owner merge; extending the `Protect Main` ruleset so the
installation token cannot merge; and, only if Nathan ever wants model
merges, wiring `reviewturn.Decide` into a real merge path and rewording the
config comment to say the list is advisory until then.

Reproduce the tally:

```sh
GH_TOKEN=$(ghapp-token) gh pr list --repo ImMakingAJarvis/ai-agent-build \
  --state merged --limit 300 --json number,mergedBy,mergedAt
GH_TOKEN=$(ghapp-token) gh api repos/ImMakingAJarvis/ai-agent-build/rulesets
```