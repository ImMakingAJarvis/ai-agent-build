# The PR review bot

The review bot is the GitHub side of the PR review loop: a ready pull
request in an allow-listed repo gets a review; a reviewer that asks for
changes wakes whoever wrote the branch to fix them; a few rounds and it
is over, and the merge is the owner's call. It is a plugin
(`internal/plugins/reviewbot`, spec `specs/plugin-review-bot.md`), not a
service of its own: it runs inside the plugin host (`plugind`) and reads
the same webhook stream the rest of the event-driven stack uses.

It is **off by default**. Nothing happens until the owner switches it on
(see [Switching it on](#switching-it-on)).

## Switching it on

`/settings` (the dashboard, :8080) → **Plugins** → **Review bot** → the
switch on. The settings panel shows the plugin's fields with their
defaults; the full list is in
[`specs/plugin-review-bot.md`](../specs/plugin-review-bot.md#configuration):

| key | default | what it does |
| --- | --- | --- |
| `repos` | `ImMakingAJarvis/ai-agent-build` | the allow-list: which repos' PRs get reviewed. Empty reviews nothing. |
| `reviewer` | `sonnet` | the reviewer queue the request lands on (`sonnet`, `opus`, `local`; `local` maps to `sonnet` today). |
| `max_reviews_per_day` | 5 | review requests per UTC day. At the cap the bot DMs the owner once per PR and stops requesting. |
| `dm_chat_id` | (empty) | reserved: the DM target. Empty means the owner DM the host sends. |
| `bot_login` | `jarvis-review-bot[bot]` | the GitHub login the review App posts as. Set this to the App's real login (`<slug>[bot]`); a review from anyone else is ignored. |
| `fix_driver` | `same` | who fixes a PR after changes are requested — see [Who fixes](#who-fixes-fix_driver). |

The loop's round cap is **not** a plugin setting: it is `max_rounds` in
`config/review.yaml` (3 when the file cannot be read or leaves it unset).

## What triggers a review

GitHub sends webhook events to `github-bridge`, which publishes them on
the `events` exchange; the plugin host binds the plugin to
`github.pull_request` and `github.pull_request_review` and hands every
delivery to the plugin. A `pull_request` delivery earns a review request
when it passes **every** filter, in this order:

1. the repo is in the `repos` allow-list;
2. the PR author is not a bot (GitHub bot accounts log in with a `[bot]`
   suffix);
3. the PR is not a draft;
4. the bot has not already reviewed **this head** — the marker file
   `reviewed-<pr>` carries the SHA the review was requested for, so a
   re-delivered event is a duplicate but a push (a new head) is not;
5. the UTC day's request count (`max_reviews_per_day`) is not reached;
6. for a `synchronize` action (a push onto the branch): only if the last
   verdict was not `changes_requested`, or the fix job for that round
   (`rvfix-<pr>-r<round>`) is already done — until then the author is
   still working and the reviewer would look at a head in motion.

A pass goes through the same request path the `!review` chat command
makes (`reviewrequest.RequestReviewMode`), always in mode `bot`: the
reviewer worker runs read-only and posts the verdict itself with the
review App's token.

## What is skipped, and why

Every filtered delivery logs exactly one line — `review-bot: skip` with
a `reason` — and that log is how you find out why nothing happened:

| reason | meaning |
| --- | --- |
| `not a pull request event` | the body did not parse as a PR event. |
| `repo not in allow-list` | the repo is not in `repos`. |
| `bot author` | the PR author's login ends in `[bot]`. |
| `draft` | the PR is a draft; wait for *Ready for review*. |
| `already reviewed` | the `reviewed-<pr>` marker holds this same head SHA. |
| `daily cap reached` | `max_reviews_per_day` requests went out today; the owner was DM'd once per PR. |
| `author-working` | a push landed while the round's fix job (`rvfix-<pr>-r<round>`) is still open. |
| `dup` | a review for this reviewer at this head is already in flight. |
| `fix job queued` | this round's fix job is already on the queue. |
| `not-bot` | the review delivery is not from the App's `bot_login`, or the repo is not allow-listed. |
| `round cap reached` | the PR used up `max_rounds`; the owner was DM'd once per PR. |

## The round loop, with its cap

On `github.pull_request_review` deliveries, only the review App's own
reviews count (`bot_login` + allow-listed repo; anything else skips
`not-bot`):

- **changes_requested** — the plugin queues the fix job that answers the
  review: `rvfix-<pr>-r<round>`, class build, priority 500, on the one
  agent job queue. The record's `rounds` counter says which round this
  is. When `rounds` has already reached `max_rounds` (`config/review.yaml`,
  default 3) the bot stops waking the author, DMs the owner once
  (`roundcap-<pr>` marker) and the PR is the owner's: merging is theirs
  or it is not merged.
- **approved** — the owner is DM'd once per head (`approved-<pr>-<sha>`
  marker): "Merging is yours." The bot never merges.
- **commented** (or dismissed) — not a verdict; nothing happens.

When the author pushes in response to a fix job, the `synchronize`
filter lets the next round through once the fix job is done — that is
the loop: review → changes requested → fix job → push → review again,
until approved or the round cap hands it over.

The five-minute check (`review-sweep`) keeps settling records it already
knows about even while the plugin host is down; it does not replace the
plugin.

## Who fixes (`fix_driver`)

- `same` (default): the fix job runs on the driver that wrote the branch
  — the plugin looks the branch up in the job queue (the newest job cut
  on it, ignoring the bot's own fix jobs) and uses that job's driver. A
  PR made by hand, or whose job is gone, is fixed on `local`.
- `local`: every fix runs on the local model, whoever wrote the branch.

## The review App — the owner's one-time step

GitHub will not let a PR's author approve its own PR, and the agent's
own App cannot review PRs it wrote, so the review bot posts as a
**second GitHub App**, `jarvis-review-bot`. The App is the owner's step
(about five minutes, once); the agent never sees the key in the repo.
Checklist (from `docs/work-board/review-bot-plan.md`):

1. github.com → avatar → *Settings* → *Developer settings* → *GitHub
   Apps* → *New GitHub App*. Name `jarvis-review-bot`, description
   "Posts PR reviews for Jarvis.", homepage blank. **Uncheck** "Active"
   (no webhook — github-bridge already has one).
2. Permissions (Repository): *Pull requests* **Read and write**,
   *Contents* **Read-only**, *Metadata* Read-only (chosen for you),
   everything else **No access**.
3. *Where this App can be installed*: *Only select repositories* →
   `ai-agent-build`.
4. *Create app*, open it, note the **App ID**.
5. *Generate a private key* — downloads a `.pem`.
6. *Install App* on `ImMakingAJarvis/ai-agent-build`.
7. Hand the key to the agent (it stays outside git):

       sudo install -m 600 -o agent -g agent ~/Downloads/jarvis-review-bot.*.private-key.pem \
            /home/agent/.config/ghapp-review/key.pem
       # then /home/agent/.config/ghapp-review/env:
       #   GHAPP_ID=<app id>
       #   GHAPP_ORG=ImMakingAJarvis

   Never paste the key into Discord, a PR, a note or a setting.
8. Tell the agent the App is installed. The worker mounts the directory
   read-only (`REVIEW_APP_CONF=/config/ghapp-review`) and mints the
   App's installation token with `internal/ghapp` at review time. Then
   set the plugin's `bot_login` to the App's real login
   (`<slug>[bot]`, usually `jarvis-review-bot[bot]`) — a review posted
   by anyone else skips `not-bot` and the loop never wakes anyone.

## Reading a stuck PR

The loop's state for one PR is its review record,
`~/.local/share/jarvis/review/pr-<n>.json` (written by the reviewer,
read by the plugin and the sweep). The fields that matter:

| field | how to read it |
| --- | --- |
| `rounds` | how many review rounds this PR has used. At `max_rounds` the bot has stopped waking the author — the DM said so; merging is the owner's call. |
| `last_verdict` | the App's last verdict: `changes_requested`, `approved`, or empty (never reviewed in bot mode). |
| `last_reviewed_sha` | the head the last review looked at. If `head` is newer, a new round is due — if no round came, read the `plugind` log's `review-bot: skip` reasons for that PR. |
| `mode` | `bot` for loop reviews; empty means the old interactive `!review` path. |
| `last_review_id` | the GitHub review id of the last verdict (the fix job quotes it). |
| `settled_at` | non-empty means the PR merged without a review — the sweep skips it entirely. |

The plugin's own markers live under `<data>/plugins/review-bot`
(`JARVIS_DATA_DIR`): `reviewed-<pr>` (the head a review was requested
for), `capped-<pr>` / `roundcap-<pr>` (the DM was sent),
`approved-<pr>-<sha>`, and `count-<yyyy-mm-dd>` (requests that UTC
day). A marker that exists means "already handled once" — deleting it
re-arms that one action.

A quick triage for a PR that looks stuck:

1. `jarvis-jobs list | grep rvfix` — is a fix job queued, running, or
   failed for it?
2. The record's `rounds` vs `max_rounds` — the bot may have handed it
   over on purpose.
3. the plugin host's log (`plugind`, when it ships — plg-5) for
   `review-bot: skip` lines naming the PR — the reason column above says
   what is waiting on what.

## See also

- `specs/plugin-review-bot.md` — the machine-readable spec (settings,
  markers, failure modes).
- `specs/review-queues.md` — the reviewer workers and the five-minute
  check, including bot mode.
- `docs/work-board/review-bot-plan.md` — the plan this shipped from.