# GitHub access model

Decision 2026-11-18 (Nathan, job `chat-1795025589-376f`): the repo stays
**public with forking allowed** — anyone may fork and open a PR. What is
locked down is **approval and merging**: only the owner (Nathan) and the
GitHub App `thisappismakingajarvis` may approve or merge PRs.

## Why external PRs cannot land

- The org has **no members** and the repo has **no collaborators or
  teams** (checked 2026-11-18). The collaborators list includes any team
  granted repo access (it appears as a `Team` entry), and the empty org
  members list rules out org-wide repo access. So the only accounts with
  **write access** to `ImMakingAJarvis/ai-agent-build` are the org owner
  and the app installation.
- GitHub only shows the approve button to users with write access, and a PR
  author **cannot approve their own PR**. Merging likewise requires write
  access. An external fork author has neither.

Therefore no external code can reach `main` without an approval or merge by
one of us.

## Invariants (do not break these)

- Do **not** add collaborators, teams, or org members with write access
  without an explicit decision; the write set must stay {Nathan, app}.
- Never approve or merge a PR made by anyone other than the two of us.
- The app's permission set (see "Verifying" below) deliberately has **no
  Administration** — the agent cannot change repo settings, visibility, or
  protection rules on its own.

## Pending: branch protection on `main` (Nathan, one-time)

Enforcement is currently de facto (no one else has write access). To make it
structural — surviving a future collaborator and blocking force pushes and
deletions — add a branch-protection rule in the repo UI:

Settings → Branches → **Add rule** (branch name `main`):

- **Require pull request reviews before merging**: 1 approval
  (leave "Require review from Code Owners", "Dismiss stale approvals", and
  "Require branches to be up to date before merging" off)
- **Restrict force pushes**: on
- **Restrict deletions**: on
- **Include administrators**: off (owner keeps bypass)

Alternative: grant the app the **Administration** repository permission
(org → app settings → Repository permissions → Administration: Read and
write → Save, then Grant new permissions on the installation
`settings/installations/173893356`) so the agent can create and manage the
rule via API instead.

## Verifying the access state

    GH_TOKEN=$(ghapp-token) gh api orgs/ImMakingAJarvis/members
    # expect [] (owner is never listed)
    GH_TOKEN=$(ghapp-token) gh api repos/ImMakingAJarvis/ai-agent-build/collaborators
    # expect [] (teams with repo access appear here as Team entries)
    GH_TOKEN=$(ghapp-token) gh api repos/ImMakingAJarvis/ai-agent-build
    # private:false, allow_forking:true, pull_request_creation_policy:"all"

The app's granted permissions (no `administration` expected) come from the
installation endpoint, which needs an app JWT rather than the installation
token — the `ghapp-token` script builds one internally.

## Repo creation — tested 2026-12-12 (job `chat-1797119650-6aab`)

Nathan asked whether the agent can create a repository in the `buildjarvis`
org. **It cannot.** No repository was created anywhere by this test.

### The only GitHub credential on this box

`/usr/local/bin/ghapp-token` mints a GitHub App installation token for
`GHAPP_ORG=ImMakingAJarvis` (installation `173893356`); git's global
`credential.helper` shells out to the same script. There is no other
credential: no `~/.netrc`, no `~/.git-credentials`, no `GITHUB_TOKEN` /
`GH_TOKEN` in the environment, and nothing GitHub-shaped in the jarvis
secrets store (`jarvis-secrets list`). So every path below runs as the app.

### Result: `buildjarvis`

The app (`ThisAppIsMakingAJarvis`, id `5313087`) is **not installed on that
org**, so it has no identity there and creation is refused.

| Check | Result |
| --- | --- |
| `GET /orgs/buildjarvis` | 200 — org exists (id `269479892`, name "BuildJarvis Project") |
| `GET /orgs/buildjarvis/installation` (app JWT) | **404** — app not installed |
| `POST /orgs/buildjarvis/repos` | **403** `Resource not accessible by integration` |
| `gh repo create buildjarvis/jarvis-test` | **403** GraphQL `Resource not accessible by integration (createRepository)` |

The spelling in the ask, `buildajarvis`, does not exist at all — both
`GET /orgs/buildajarvis` and `GET /users/buildajarvis` return 404. A 404
there means "not a public org/user visible to this token"; the control
`GET /orgs/github` returns 200, so public orgs *are* readable with it.
A private org the app is not installed on would look identical, so the
404 on `/orgs/buildjarvis/installation` is the load-bearing result.

### Second finding: creation fails in our own org too

`POST /orgs/ImMakingAJarvis/repos` returns the same 403 — for private and
public repos alike. The app *declares* the permission but the installation
has not been granted it:

- app-level (`GET /app`): `repository_creation: write`, plus actions,
  contents, pull_requests, secrets, workflows, agent_secrets, members,
  issues, organization_secrets, metadata.
- installation-level (`GET /orgs/ImMakingAJarvis/installation`, id
  `173893356`, `repository_selection: all`): only **actions, contents,
  metadata, workflows, agent_secrets, pull_requests** — no
  `repository_creation`, and no `administration` (the latter is deliberate,
  see "Invariants" above).

So today the agent can work in the three repositories the installation can
see (`ai-agent-build`, `ODO`, `EventLoopSuperAgentPlugin`) but cannot create
a fourth. GitHub asks an org owner to re-accept an app's permission set when
the app's permissions change afterwards; that is the likely fix, but it is
**inference** — the REST page for the endpoint documents only OAuth/classic
PAT scopes and does not cover the app permission model, so it was not
confirmed against GitHub's docs.

### Re-running this check

    GH_TOKEN=$(ghapp-token) gh api orgs/buildjarvis --jq .login          # org exists?
    GH_TOKEN=$(ghapp-token) gh api orgs/buildjarvis/installation         # app installed?
    GH_TOKEN=$(ghapp-token) gh api -X POST orgs/buildjarvis/repos -f name=jarvis-test

For the installation's granted permissions, mint an app JWT (as
`ghapp-token` does internally) and call
`GET /orgs/ImMakingAJarvis/installation` — the installation token alone
gets a 401 there.

### What would unblock it (owner action, one-time)

1. **For `buildjarvis`**: install the app on that org (org → Settings →
   GitHub Apps → Configure → install `thisappismakingajarvis`). Note that
   `ghapp-token` mints for exactly one org (`GHAPP_ORG`), so a second org
   needs its own token path in that script before the agent could use it.
2. **For `ImMakingAJarvis`**: accept the app's repository-creation permission
   on installation `173893356` (or reinstall the app) so the granted set
   matches the app's declared permissions.
