# GitHub App repo creation — why the bot cannot, and the fix checklist

Recorded 2026-12-14, job `plan-review-bot-plan-1797287312-t10`
(rvb-10). Nathan asked whether the bot can create a repository; the
answer today is **no**, and this doc is the evidence and the one-time
fix.

Companion doc: `docs/github-access.md` (the broader access model, the
`buildjarvis` test, and the invariants around collaborators and merging).
This file only covers repo creation for the `ImMakingAJarvis` org.

## TL;DR

| Question | Answer |
| --- | --- |
| Can the bot create a repo in `ImMakingAJarvis`? | No — `POST /orgs/ImMakingAJarvis/repos` returns **403** `Resource not accessible by integration`. |
| Why? | The App declares `repository_creation: write`, but installation `173893356` was never granted it. The granted set at the installation is a subset of the declared set. |
| What fixes it? | One-time owner action: accept the pending permission change on the installation (or reinstall the App) so the granted set matches the declared set. |
| Does the review bot need this? | No. The review bot App (rvb epic) is PR-comment only — it must **not** get `repository_creation` or `administration`. |
| Risk of the fix | Low for `repository_creation` alone. The App still cannot delete or rename repos, change visibility, or edit settings — those need the separate `administration` permission, which stays off (see `docs/github-access.md` "Invariants"). |

## 1. The probe

```bash
GH_TOKEN=$(ghapp-token) gh api orgs/ImMakingAJarvis/repos \
  -X POST -f name=jarvis-repo-create-probe -f private=true
```

Exact response (2026-12-14, installation token for org
`ImMakingAJarvis`, installation `173893356`):

```
{
  "message": "Resource not accessible by integration",
  "documentation_url": "https://docs.github.com/rest/repos/repos#create-an-organization-repository",
  "status": "403"
}
gh: Resource not accessible by integration (HTTP 403)
```

The probe repo was **not** created (no cleanup needed):

```bash
GH_TOKEN=$(ghapp-token) gh api repos/ImMakingAJarvis/jarvis-repo-create-probe
# 404 Not Found
GH_TOKEN=$(ghapp-token) gh api orgs/ImMakingAJarvis/repos --jq '.[] | .name'
# ai-agent-build
# ODO
# EventLoopSuperAgentPlugin
```

The same 403 reproduces for public repos (no `-f private=true`) — the
block is on the permission, not on visibility.

## 2. The permission gap

Two endpoints, two different answers.

### 2a. What the App declares (app-level, `GET /app`)

Mint an App JWT (the same one `/usr/local/bin/ghapp-token` uses
internally — see `internal/ghapp/ghapp.go`) and call
`GET https://api.github.com/app`:

```json
{
  "id": 5313087,
  "name": "ThisAppIsMakingAJarvis",
  "permissions": {
    "actions": "write",
    "agent_secrets": "write",
    "contents": "write",
    "issues": "read",
    "issue_fields": "read",
    "issue_types": "read",
    "members": "read",
    "metadata": "read",
    "organization_secrets": "read",
    "pull_requests": "write",
    "repository_creation": "write",
    "secrets": "write",
    "workflows": "write"
  }
}
```

`repository_creation: write` is declared.

### 2b. What the installation was granted (`GET /app/installations/173893356`)

Same JWT, different endpoint:

```json
{
  "id": 173893356,
  "app_id": 5313087,
  "account": "ImMakingAJarvis",
  "repository_selection": "all",
  "permissions": {
    "actions": "write",
    "contents": "write",
    "metadata": "read",
    "workflows": "write",
    "agent_secrets": "write",
    "pull_requests": "write"
  }
}
```

`repository_creation` is **absent** from the granted set, even though
the App declares it. Also absent: `issues`, `issue_fields`,
`issue_types`, `members`, `organization_secrets`, `secrets`, and
`administration` (the latter is deliberate — see
`docs/github-access.md` "Invariants").

`repository_selection: "all"` means the installation covers every repo
in the org, including any created in the future — so the repo-selection
scope is **not** the blocker. The blocker is purely the missing grant.

This matches the observation in `docs/github-access.md` "Second
finding": the App *declares* the permission but the installation has
not been granted it. The doc inferred that GitHub asks the org owner to
re-accept the App's permission set when the App's permissions change
afterwards; that is the likely mechanism, but the REST page for the
endpoint only documents OAuth / classic PAT scopes and does not
explicitly cover the App permission model, so it is inference, not a
quoted spec.

## 3. What is needed to create repos

To create a repository in an org via the App, the installation must be
granted:

- **`repository_creation: write`** — the specific permission for
  `POST /orgs/{org}/repos`. This is what is missing today.

That is **all** that is needed. `administration` is a *different*
permission (repo settings, visibility, protection rules, deletion) and
is not required for creation. Keeping it off is the invariant in
`docs/github-access.md`.

> The card text for rvb-10 says "the App needs organization permission
> **Administration: Read and write** to create repos". That is not
> correct — `repository_creation: write` alone is sufficient, and
> `administration` would also let the App delete repos and change
> settings, which we do not want. This doc records the correct
> permission.

## 4. Fix checklist (Nathan, one-time)

The App is installed on `ImMakingAJarvis` (installation `173893356`,
`repository_selection: all`). The App-level permission set already
declares `repository_creation: write`, but the installation has not
accepted it. The fix is an owner-side accept on the installation:

1. Open the App's installation settings:
   <https://github.com/organizations/ImMakingAJarvis/settings/installations/173893356>
   (org → Settings → GitHub Apps → `ThisAppIsMakingAJarvis` →
   Configure).
2. If GitHub shows a **"Pending permission request"** banner (or a
   list of permissions the App has asked for but the installation has
   not accepted), click **Accept** / **Grant new permissions**.
3. If there is no pending banner, edit the App's permissions instead:
   org → Settings → GitHub Apps → `ThisAppIsMakingAJarvis` →
   **Repository permissions** → confirm `Repository creation forks:
   Read and write` (the UI label for `repository_creation`) is set,
   then **Save** (top-right), then return to the installation page
   (step 1) and accept the new permission set.
4. Verify the grant landed (installation endpoint with an App JWT):

   ```bash
   # mint a JWT the same way /usr/local/bin/ghapp-token does internally
   CONF="$HOME/.config/ghapp"; source "$CONF/env"
   now=$(date +%s)
   b64() { openssl base64 -A | tr '+/' '-_' | tr -d '='; }
   hdr=$(printf '{"alg":"RS256","typ":"JWT"}' | b64)
   pay=$(printf '{"iat":%d,"exp":%d,"iss":"%s"}' \
         $((now - 60)) $((now + 540)) "$GHAPP_ID" | b64)
   sig=$(printf '%s.%s' "$hdr" "$pay" \
         | openssl dgst -sha256 -sign "$CONF/key.pem" | b64)
   jwt="$hdr.$pay.$sig"
   curl -fsS -H "Authorization: Bearer $jwt" \
        -H "Accept: application/vnd.github+json" \
        https://api.github.com/app/installations/173893356 \
     | jq '.permissions | has("repository_creation")'
   # expect: true
   ```

5. Re-run the probe:

   ```bash
   GH_TOKEN=$(ghapp-token) gh api orgs/ImMakingAJarvis/repos \
     -X POST -f name=jarvis-repo-create-probe -f private=true
   # expect: 201 Created with the new repo's JSON
   GH_TOKEN=$(ghapp-token) gh api -X DELETE \
     repos/ImMakingAJarvis/jarvis-repo-create-probe
   # expect: 204 No Content (cleanup)
   ```

If step 2 shows no pending banner and step 3 does not surface a save,
the App's permission set may need to be edited at the App level first
(org → Settings → GitHub Apps → `ThisAppIsMakingAJarvis` → edit →
Repository permissions), then the installation accepts the new set.

## 5. What does **not** change

- **`administration` stays off.** It is not needed for repo creation,
  and granting it would also let the App delete repos, rename them,
  change visibility, and edit protection rules. The invariant in
  `docs/github-access.md` "Invariants" keeps the write set at
  {Nathan, App} for content only.
- **The review bot App stays read-and-comment.** The rvb epic's review
  bot (rvb-4 onward) posts PR reviews and must not have
  `repository_creation`, `administration`, or `contents: write`. It is
  a separate GitHub App with its own installation
  (`~/.config/ghapp-review/`), installed only on `ai-agent-build`. Do
  not merge the two Apps' permission sets.
- **`buildjarvis` is a separate problem.** The App is not installed on
  that org at all (see `docs/github-access.md` "Result: buildjarvis");
  installing it there is a separate one-time action and a separate
  token path in `ghapp-token` (`GHAPP_ORG`). This doc does not cover
  it.

## 6. Risk

Granting `repository_creation: write` to the main App on
`ImMakingAJarvis`:

- **Lets the App create repos in the org.** That is the goal.
- **Does not let it delete repos, rename them, or change visibility.**
  Those need `administration`, which stays off.
- **Does not let it push to `main` without a PR.** Branch protection
  (when added — see `docs/github-access.md` "Pending") still applies.
- **Scope is `all` repositories**, so the App can create any repo in
  the org. If that is too broad, switch the installation to
  "Only select repositories" and pick the ones the App should see;
  new repos will need to be added explicitly.

The review bot App (rvb) is a separate installation with a separate
permission set; the fix above does not touch it.

## 7. Re-running this check

```bash
# 1. Probe creation (expect 403 today, 201 after the fix)
GH_TOKEN=$(ghapp-token) gh api orgs/ImMakingAJarvis/repos \
  -X POST -f name=jarvis-repo-create-probe -f private=true

# 2. Installation repo count and granted permissions (App JWT)
CONF="$HOME/.config/ghapp"; source "$CONF/env"
now=$(date +%s)
b64() { openssl base64 -A | tr '+/' '-_' | tr -d '='; }
hdr=$(printf '{"alg":"RS256","typ":"JWT"}' | b64)
pay=$(printf '{"iat":%d,"exp":%d,"iss":"%s"}' \
      $((now - 60)) $((now + 540)) "$GHAPP_ID" | b64)
sig=$(printf '%s.%s' "$hdr" "$pay" \
      | openssl dgst -sha256 -sign "$CONF/key.pem" | b64)
jwt="$hdr.$pay.$sig"
curl -fsS -H "Authorization: Bearer $jwt" \
     -H "Accept: application/vnd.github+json" \
     https://api.github.com/app/installations/173893356 | jq .

# 3. App-level declared permissions (App JWT)
curl -fsS -H "Authorization: Bearer $jwt" \
     -H "Accept: application/vnd.github+json" \
     https://api.github.com/app | jq .permissions
```

## See also

- `docs/github-access.md` — the broader access model, the
  `buildjarvis` test, the invariants, and the pending branch-protection
  step.
- `docs/work-board/review-bot-plan-rvb.md` — the rvb epic; rvb-10 is
  this card.
- `internal/ghapp/ghapp.go` — the Go library that mints installation
  tokens from the App key (used by `ghapp-token`).
- `specs/github.md` — the GitHub spec.