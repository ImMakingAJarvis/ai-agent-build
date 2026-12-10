# DeepSeek Super Agent — pivot evaluation (2026-12-07)

**Job:** `chat-1796673160-dbdb` — "use Opus to investigate whether we should pivot
to using DeepSeek's superagent (instead of building our own harness), and build our
plugins instead."

**Method:** Opus 5.5 (Claude API, 11 web searches) researched the product and drafted
the analysis; the local brain verified the load-bearing claims against primary sources
(the prototype's `README.md` and `SETUP.md`, fetched 2026-12-07) and finalized this doc.
Claims that could not be verified are marked UNVERIFIED.

**TL;DR recommendation: do not do the full pivot.** DeepSeek's "super agent" is not a
hosted platform with a plugin store — it is a **self-hosted research prototype (MIT)**,
a proactive coding agent for *one* GitHub repository, packaged on their pre-1.0
"Harness" (`dsh`) runtime. Pivoting would swap one self-maintained harness for another
self-maintained harness that its own README calls "research code, not production-ready
software." Instead: (1) MCP-ify our services so any harness (ours, Claude Code, dsh)
can use them, (2) optionally run a time-boxed 2-week trial of DeepSeek models as a cloud
driver for coding-only, non-personal jobs, (3) borrow their router/worker design ideas
into our own harness. Confidence ~80%.

## 1. What DeepSeek's super agent actually is

| Fact | Value | Source |
|---|---|---|
| Release | On GitHub 2026-11-01, MIT, with a companion design report ("Exploring Super-agent Design") | github.com/deepseek-ai/dsh-superagent-prototype |
| Status | "Research prototype for reference only, not an official DeepSeek product" — **verified verbatim in the README** | same |
| Scope | Proactive coding agent for one GitHub repo; listens to GitHub and, optionally, Feishu; opens a work item, works in its own session/directory, answers with e.g. a PR; web panel shows what needs a person | README, SETUP.md (verified) |
| Runtime | "DeepSeek Harness" (`dsh` CLI, product page deepseek.com/en/harness/): v0.1, developer preview, "THERE WILL BE COMPATIBILITY-BREAKING CHANGES"; model adapter, tools, session log and even the agent loop are replaceable plugins | deepseek.com/en/harness/, secondary coverage |
| Architecture | A Router layer plus multiple Worker sessions | secondary coverage |
| Self-reported result | p95 completion 29.5 → 15.7 min vs a single session with subagents | x.com/kimmonismus (anecdotal) |
| Requirements | Node 22.19+/24+, pnpm, git, tmux, Python 3.8+, gh CLI, `dsh` + a model provider, a dedicated GitHub agent account | SETUP.md (verified) |
| Headless use | Headless one-shot mode, JSON-RPC SDK, ACP adapter, Python SDK | secondary coverage |
| MCP | Ships an MCP client plugin (stdio local, streamable HTTP remote) | secondary coverage |
| Models | Model-agnostic: DeepSeek V4 by default, also Anthropic, OpenAI, custom OpenAI-compatible endpoints | secondary coverage |
| Default model price | deepseek-flash $0.15 in / $0.60 out per M tokens off-peak, doubling at peak (INFERRED-relevant; confirm on the official pricing page before relying on it) | secondary coverage |
| Price-change history | Caixin, 2026-08-14: "DeepSeek Launches V4-Pro and Raises API Prices by as Much as 1,100%" | Caixin via secondary |
| Data handling (DeepSeek's own API) | Stored in China, kept as long as the account exists, used for training unless the user opts out | jazz.security (secondary) |
| US legal status | No federal ban on private/consumer use; a federal order requires federal civilian agencies to remove DeepSeek-related products | secondary |
| Reliability | Status page lists 5 incidents in November 2026, including "Web/API partially unavailable" on Nov 3 and Nov 6 | status.deepseek.com |
| Repo host | github.com only, no GitHub Enterprise Server | secondary |

**UNVERIFIED / unknown:**

- **Conflicting report:** one secondary source says "DeepSeek has made the coding agent
  available through API access and a web-based interface" — contradicts the README.
  Checking for a hosted endpoint on platform.deepseek.com would settle it.
- **No Discord source:** none found. The repo's "008 Cookbook: adding a Source" implies
  we'd write our own.
- **Scheduling/wakeups:** the only claim of built-in scheduling is a secondary blog;
  cron, webhook triggers and 24/7 Router uptime need the official docs.
- **Other:** Harness telemetry defaults, API rate limits, whether an official plugin
  review process exists (the "plugin hubs" found look third-party), US signup
  requirements, self-hosting/enterprise roadmap. Outage counts disagree between sources
  (19 vs 55 "major" this year).

## 2. Fit analysis against our stack

**(a) Maintenance.** The pivot does not remove maintenance: we would still self-host a
Node stack on a preview runtime that promises breaking changes, while leaving our
Go/Python expertise behind. *INFERRED:* maintenance rises during the move and stays at
least as high afterward.

**(b) Model quality.** Harness is model-agnostic, so model quality is separate from the
harness. Their default (V4.1 Flash, reported 552B params / ~8B active) does not fit a
4090 — using it means DeepSeek's cloud or a third-party host. We have no matched
benchmark of it against the local 27B on real Jarvis jobs.

**(c) Cost.** Our default is ~$0 marginal (local GPU). *INFERRED* estimate for DeepSeek
as the main brain at ~18M input + 0.9M output tokens/day: roughly $150–440 per 3 months
depending on cache hit rate. A past 1,100% price increase makes any forecast fragile.

**(d) Privacy.** This is the hard constraint. DeepSeek's own API reportedly stores
inputs in China, keeps them for the life of the account, and trains on them unless you
opt out. That rules out sending Home Assistant state, photos or personal messages to
their API. Running dsh against a local model (llama.cpp) avoids this entirely — but see (h).

**(e) Integration.** What is already MCP (Home Assistant) or bus-shaped carries over;
three things do not fit a coding agent's plugin model: the GPU swap window (host-level
scheduling that pauses the brain), the Kafka/RabbitMQ event bus (async capability
results), and the in-repo spec-enforcement tests (which must stay in CI either way).

**(f) Control.** Our harness is itself a product we iterate: the round loop, guards,
budgets and the event flow are first-class features. With dsh, in theory everything is
a plugin (MIT), but in practice that means forking and rebasing a fast-moving preview —
or configuring only prompts and plugins and giving up our loop.

**(g) Lock-in / terms.** Code lock-in is low (MIT). The risk sits in the DeepSeek API if
we use it: China jurisdiction, pricing swings, and the federal-removal order as a
regulatory signal.

**(h) Local brain + iGPU helper.** They survive the pivot only if dsh points at
llama.cpp. *INFERRED:* then we have swapped harnesses but kept the same model — gaining
nothing on quality, paying all the porting cost. The photo pipeline's GPU handoff stays
our code either way.

## 3. Plugin mapping — what "build our plugins instead" would mean

| Our service | Plugin form | Effort | Blocker |
|---|---|---|---|
| Home Assistant (already MCP) | Existing MCP server via their MCP client plugin | S | none |
| Vector memory (SQLite + MiniLM) | MCP server | S–M | indexing every job transcript needs hooks into their session log |
| Image gen / transcription / VLM workers | MCP tools wrapping the bus | M | async results arrive through Kafka |
| Discord DM ask/answer | A new Superagent "Source" (cookbook 008) | M–L | no Discord source exists (UNVERIFIED) |
| GPU swap window | — | L | host-level scheduling that pauses the brain; no equivalent abstraction |
| Job queue / serial loop / guards / budgets | Replaced by the Router | L | loses our first-class features |
| Spec-enforcement tests | Stays in the repo as CI | S | their agent must still respect it |
| Plane / kanban, dashboard, Moshi voice | MCP or stays outside the agent | M | dashboard loses its loop telemetry |

## 4. Options compared

| Option | Pros | Cons | ~3-month cost |
|---|---|---|---|
| (i) Status quo | $0 marginal; private; full control | we carry all harness work alone | ~$0 + power |
| (ii) DeepSeek as an added cloud driver (coding-only, non-personal jobs) | cheap, strong model for that lane; zero risk to the private lane | privacy filtering needed; Nov outage history | ~$150–440 *INFERRED* |
| (iii) MCP-ify our services | any harness (ours, Claude Code, dsh) can use them; lowers future switching cost in every direction | some porting work | engineering time only |
| (iv) Full pivot to dsh-superagent | ready-made router/worker design worth reading | research code, breaking preview, coding-only scope, rewrite of the GPU + event flow, privacy if their API is used | weeks of rework |

## 5. Recommendation

1. **Do (iii) now** — expose the services that are not yet MCP (vector memory, the
   capability workers, Discord) as MCP servers. It is the only option that makes the
   "which harness" question cheap to answer later, whatever dsh (or anything else)
   becomes.
2. **Optionally run (ii)** for two weeks on coding-only, non-personal jobs, through a
   US-based host if one is available; gate it on the privacy filter (no HA state,
   photos or messages).
3. **Borrow, don't adopt:** the router/worker split, the observe-before-act discipline,
   and the "acts only when asked or when a written rule allows" authorization model
   (their `docs/000-philosophy.md` / `002-authorization.md`) are worth reading and
   lifting into our own harness.
4. **Keep `internal/superagent`** — it already implements the shape of their design
   (plan → bounded execute → verify) against the local brain, with our guards.

**Reconsider the pivot only if (falsifiable):**

- dsh reaches 1.0 with a stable plugin API;
- DeepSeek ships an official, general-purpose Super Agent (non-GitHub sources,
  scheduling, webhooks, hosted or self-hosted with support);
- dsh running our local 27B beats our harness on a matched job benchmark;
- DeepSeek offers a US-hosted, no-training API tier.

## 6. Open questions for Nathan

1. Would you accept any cloud model outside Anthropic seeing code-only jobs, or should
   everything off-box stay with Claude?
2. Is the harness a product we are building, or a means to an end? That changes how
   much option (iv) is worth.
3. Should we invest in a matched benchmark (dsh + local 27B vs our `loopd`/`agent-run`
   rounds) before deciding anything further?

## Sources

- `github.com/deepseek-ai/dsh-superagent-prototype` — README.md, SETUP.md (fetched and
  verified by the local brain, 2026-12-07)
- `deepseek.com/en/harness/` — Harness product page
- `status.deepseek.com` — incident history
- Opus 5.5 research pass (Claude API, web search): secondary sources cited inline
  (sumus.ai, tech.yahoo.com, x.com/kimmonismus, ai-tldr.dev, datastudios.org,
  composio.dev, coworker.ai, felloai.com, jazz.security, aiwiz.uk, Caixin). Items
  resting on secondary sources only are marked in §1.
