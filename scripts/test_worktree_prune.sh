#!/usr/bin/env bash
# test_worktree_prune.sh — sandboxed end-to-end test of jarvis-worktree-prune
# (shared mainline J6). Builds a throwaway store under mktemp, exercises all
# four gates, never touches /var/lib/jarvis. Run: bash scripts/test_worktree_prune.sh
set -uo pipefail

T=$(mktemp -d /tmp/j6-prune-test.XXXXXX)
trap 'rm -rf "$T"' EXIT
PASS=0; FAIL=0
ok()   { PASS=$((PASS+1)); echo "ok   — $*"; }
bad()  { FAIL=$((FAIL+1)); echo "FAIL — $*"; }

wt() { jarvis-worktree "$@" --repos-root "$T/repos" --trees-root "$T/trees"; }

# --- fixture: origin repo with main ---
mkdir -p "$T/repos"
git -C "$T" init -q -b main origin-src
git -C "$T/origin-src" -c user.email=t@t -c user.name=t commit -q --allow-empty -m init
git clone -q --bare "$T/origin-src" "$T/origin.git"
wt ensure sandbox --origin "$T/origin.git" >/dev/null 2>&1 \
  || { echo "setup: ensure failed"; exit 1; }

for id in job-done job-dirty job-running no-state; do
  wt get sandbox "$id" >/dev/null 2>&1 || { echo "setup: get $id failed"; exit 1; }
done
mkdir -p "$T/jobs/job-done" "$T/jobs/job-dirty" "$T/jobs/job-running"
echo '{"status":"done"}'    > "$T/jobs/job-done/state.json"
echo '{"status":"done"}'    > "$T/jobs/job-dirty/state.json"
echo '{"status":"running"}' > "$T/jobs/job-running/state.json"
echo "uncommitted work" > "$T/trees/sandbox/job-dirty/uncommitted.txt"

# age everything past the 48h cutoff: tree files + git admin dirs
for d in "$T"/trees/sandbox/*/ "$T"/repos/sandbox.git/worktrees/*/; do
  [ -d "$d" ] && find "$d" -exec touch -d "72 hours ago" {} + 2>/dev/null
  [ -d "$d" ] && touch -d "72 hours ago" "$d" 2>/dev/null
done

run() { REPOS_ROOT="$T/repos" TREES_ROOT="$T/trees" JOBS_DIR="$T/jobs" \
       OLDER_THAN_H=48 DRY="$1" bash "$(dirname "$0")/jarvis-worktree-prune"; }

# --- dry run: says what it would do, changes nothing ---
out=$(run 1)
echo "$out" | grep -q "DRY-RUN would release sandbox/job-done" \
  && ok "dry run names job-done" || bad "dry run missed job-done: $out"
echo "$out" | grep -q "KEEP sandbox/job-dirty.*DIRTY" \
  && ok "dry run keeps dirty tree" || bad "dirty tree not kept: $out"
echo "$out" | grep -q "KEEP sandbox/job-running.*running" \
  && ok "dry run keeps running job" || bad "running job not kept: $out"
echo "$out" | grep -q "KEEP sandbox/no-state.*no job state" \
  && ok "dry run keeps jobless tree" || bad "jobless tree not kept: $out"
[ -d "$T/trees/sandbox/job-done" ] && ok "dry run released nothing" \
  || bad "dry run deleted a tree"

# --- real run: releases only job-done ---
out=$(run 0)
echo "$out" | grep -q "RELEASED sandbox/job-done" \
  && ok "real run releases job-done" || bad "job-done not released: $out"
[ ! -d "$T/trees/sandbox/job-done" ] && ok "job-done tree is gone" \
  || bad "job-done tree still there"
[ -d "$T/trees/sandbox/job-dirty" ] && ok "dirty tree survived" \
  || bad "dirty tree was deleted"
[ -d "$T/trees/sandbox/job-running" ] && ok "running tree survived" \
  || bad "running tree was deleted"
[ -d "$T/trees/sandbox/no-state" ] && ok "jobless tree survived" \
  || bad "jobless tree was deleted"
echo "$out" | tail -1 | grep -q "errors=0" && ok "no errors" || bad "errors in sweep"

# --- recent activity protects a finished job (gate 3 keeps are silent
#     by design — active trees are the common case; assert the tree
#     survives and is not named for release) ---
mkdir -p "$T/jobs/job-fresh"
echo '{"status":"done"}' > "$T/jobs/job-fresh/state.json"
wt get sandbox job-fresh >/dev/null 2>&1 || { echo "setup: get job-fresh failed"; exit 1; }
touch "$T/trees/sandbox/job-fresh/just-touched"
out=$(run 0)
echo "$out" | grep -q "RELEASED sandbox/job-fresh" && bad "fresh tree was released" \
  || ok "finished-but-active tree not released"
[ -d "$T/trees/sandbox/job-fresh" ] && ok "fresh tree survived" \
  || bad "fresh tree was deleted"

# --- stray (unregistered) directory: kept, counted not-worktree, exit 0
#     (2026-12-20: five such dirs made the weekly sweep exit 1 and the unit
#     sat in failed for days). Needs a freshly built jarvis-worktree: the
#     exit-3 contract for ErrNotWorktree postdates the installed binary. ---
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
mkdir -p "$T/bin" "$T/jobs/job-stray"
echo '{"status":"done"}' > "$T/jobs/job-stray/state.json"
mkdir -p "$T/trees/sandbox/job-stray"
echo leftover > "$T/trees/sandbox/job-stray/notes.txt"
find "$T/trees/sandbox/job-stray" -exec touch -d "72 hours ago" {} + 2>/dev/null
touch -d "72 hours ago" "$T/trees/sandbox/job-stray"
if (cd "$REPO_ROOT" && go build -o "$T/bin/jarvis-worktree" ./cmd/jarvis-worktree) 2>/dev/null; then
  out=$(PATH="$T/bin:$PATH" run 0); rc=$?
  echo "$out" | grep -q "KEEP sandbox/job-stray.*not a registered git worktree" \
    && ok "stray dir kept with reason" || bad "stray dir not kept: $out"
  echo "$out" | tail -1 | grep -q "not-worktree=1" \
    && ok "summary counts not-worktree" || bad "summary missing not-worktree count: $out"
  echo "$out" | tail -1 | grep -q "errors=0" \
    && ok "stray dir is not a sweep error" || bad "stray dir counted as error: $out"
  [ "$rc" -eq 0 ] && ok "sweep exits 0 with only a stray left" || bad "sweep exited $rc"
  [ -f "$T/trees/sandbox/job-stray/notes.txt" ] && ok "stray dir content survived" \
    || bad "stray dir was deleted"
else
  bad "could not build jarvis-worktree for the stray-dir case"
fi

echo; echo "pass=$PASS fail=$FAIL"
[ "$FAIL" -eq 0 ]