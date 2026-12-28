# Offline Deepseek PR reviewer

## Goal

Let the existing local Deepseek-V4.1-Flash-1214 model review every PR while
its tools are confined to the PR worktree and the explicitly allowed PR
operations. It must not have general internet access, a cloud API key, or a
fallback to Sonnet.

## Feasibility

Yes. The model can run locally and review code without web access. The
important boundary is not the model name: it is the tool and network sandbox.
A reviewer with a shell, `web_fetch`, or arbitrary HTTP client can still reach
the internet even when the model is local.

The existing Deepseek planner engine is inference-compatible, but it is only
available in a planning window and is not a continuously running PR reviewer.
The PR consumer itself stays CPU-only; the planner engine remains a separate
GPU/profile-gated service. A review therefore has to be scheduled in that
window rather than pretending the engine is always resident.

## Proposed design

1. **PR worktree.** Reuse the review worker's throwaway worktree from the
   shared bare mirror. The reviewer gets the diff, then reads and searches the
   full code needed for the review. No live checkout, host mount, or Docker
   socket is exposed to the model.
2. **Local backend.** Add an OpenAI-compatible runner to `cmd/review-worker`
   for the full model id `deepseek-v4.1-flash-1214-q2`, using
   `planner-engine:11437` only while the planning window is open. Keep the
   existing worktree, Go gate, review state, and bot-mode checks.
3. **Routing.** Register the model with the `reviewer` role in
   `config/models.yaml` and add that full id under `reviewers` in
   `config/review.yaml` with `queue: review.local` and `kind: local`.
   Do not use the `local` alias: it currently maps to Sonnet.
4. **Restricted tools.** Expose only fixed handlers for repository reading,
   diff/search, worktree writes, the Go gate, git operations on the same PR
   branch, and worker-mediated GitHub/Plane updates. There is no generic
   shell, `web_fetch`, `web_search`, curl/wget tool, or arbitrary HTTP tool.
   Every path is confined to the worktree and every command is constructed
   by the worker, not by a model-written shell string.
5. **Network boundary.** Allow only the planner engine, RabbitMQ, GitHub/git,
   and Plane destinations needed by the worker. Deny other egress with an
   explicit relay/allowlist or an equivalent enforced network policy. The
   model must not receive a general-purpose network namespace or credentials.
   Image builds must use a prebuilt/offline image so building the reviewer
   does not become a back door to the internet.
6. **PR updates.** The worker, not the model, holds the GitHub App credential
   and posts reviews. Comments and closes are explicit operations. A merge is
   never a direct push to `main`; it remains gated by the existing
   `merge_allow` policy and owner approval. The reviewer never sees the App
   token, and the existing HEAD/clean-worktree checks remain mandatory.
7. **Planner integration.** Keep `jarvis-planner` enabled with Deepseek as the
   default planner. A review request is parked until the planning window can
   serve it; the planner controller, never the review round, owns any brain
   swap.

## Implementation slices

- Add the local HTTP runner and `review.local` consumer with focused tests.
- Add the restricted tool set and tests proving web/generic shell/network
  tools are absent or refused, including path escape and push-to-main cases.
- Add the full-model registry/review config entries and queue routing tests.
- Add the CPU-only compose consumer, spec updates, and no-GPU/image-freshness
  checks. Do not add a second model or cloud fallback.
- Add an end-to-end review request on a non-production test PR, then verify
  the verdict, record, PR update, and blocked-network behavior.

## Safety and verification

- No secrets in the repo, notes, prompts, or model-visible environment.
- Preserve read-only bot mode when it is selected; never discard or overwrite
  a reviewer's changes without resetting to the recorded head and reporting it.
- Verify `go build ./...`, `go vet ./...`, `go test ./...`, and
  `go test ./specs/`.
- Verify live: planner `/health`, one local chat/tool call, actual
  `review.local` consumption, verdict persistence, PR update, and denied
  external network access. These live checks are not complete in the plan-only
  round and must be marked `NOT VERIFIED LIVE` until they run.

## Current state

The planner is already enabled and configured for
`deepseek-v4.1-flash-1214-q2`; it is idle when no plans are waiting. The PR
review queue has cloud consumers but no local PR consumer, and `review.local`
is currently refused by `cmd/review-worker`. This plan does not claim that the
reviewer is implemented or deployed.
