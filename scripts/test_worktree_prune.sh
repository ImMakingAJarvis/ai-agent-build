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

# Stub jarvis-jobs (card pgq-21): prune reads the store through
# `jarvis-jobs show -json <id>`, which honours JARVIS_DATA_DIR. The stub
# merges the fixture job.json + state.json the same way, so the test is
# hermetic and passes before the new binary is deployed.
mkdir -p "$T/bin"
cat > "$T/bin/jarvis-jobs" <<'EOT'
#!/usr/bin/env bash
[ "$1" = "show" ] && [ "$2" = "-json" ] || exit 1
python3 - "$JARVIS_DATA_DIR/jobs/$3" <<'PY'
import json, os, sys
d = sys.argv[1]
try:
    spec = json.load(open(os.path.join(d, "job.json")))
except Exception:
    sys.exit(1)
try:
    state = json.load(open(os.path.join(d, "state.json")))
except Exception:
    state = {}
spec.update(state)
print(json.dumps(spec))
PY
EOT
chmod +x "$T/bin/jarvis-jobs"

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
# Job docs in a throwaway JARVIS_DATA_DIR: prune reads the store through
# `jarvis-jobs show -json` (card pgq-21), which honours JARVIS_DATA_DIR.
for jd in "job-done done" "job-dirty done" "job-running running"; do
  set -- $jd
  mkdir -p "$T/data/jobs/$1"
  printf '{"title":"%s","tags":[]}' "$1"  > "$T/data/jobs/$1/job.json"
  printf '{"status":"%s"}' "$2"          > "$T/data/jobs/$1/state.json"
done
echo "uncommitted work" > "$T/trees/sandbox/job-dirty/uncommitted.txt"

# age everything past the 48h cutoff: tree files + git admin dirs
for d in "$T"/trees/sandbox/*/ "$T"/repos/sandbox.git/worktrees/*/; do
  [ -d "$d" ] && find "$d" -exec touch -d "72 hours ago" {} + 2>/dev/null
  [ -d "$d" ] && touch -d "72 hours ago" "$d" 2>/dev/null
done

run() { PATH="$T/bin:$PATH" REPOS_ROOT="$T/repos" TREES_ROOT="$T/trees" \
       JARVIS_DATA_DIR="$T/data" \
       OLDER_THAN_H=48 DRY="$1" bash "$(dirname "$0")/jarvis-worktree-prune"; }

# --- dry run: says what it would do, changes nothing ---
out=$(run 1)
echo "$out" | grep -q "DRY-RUN would release sandbox/job-done" \
  && ok "dry run names job-done" || bad "dry run missed job-done: $out"
echo "$out" | grep -q "KEEP sandbox/job-dirty.*DIRTY" \
  && ok "dry run keeps dirty tree" || bad "dirty tree not kept: $out"
echo "$out" | grep -q "KEEP sandbox/job-running.*running" \
  && ok "dry run keeps running job" || bad "running job not kept: $out"
echo "$out" | grep -q "KEEP sandbox/no-state.*no job in the store" \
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
mkdir -p "$T/data/jobs/job-fresh"
printf '{"title":"job-fresh","tags":[]}' > "$T/data/jobs/job-fresh/job.json"
echo '{"status":"done"}' > "$T/data/jobs/job-fresh/state.json"
wt get sandbox job-fresh >/dev/null 2>&1 || { echo "setup: get job-fresh failed"; exit 1; }
touch "$T/trees/sandbox/job-fresh/just-touched"
out=$(run 0)
echo "$out" | grep -q "RELEASED sandbox/job-fresh" && bad "fresh tree was released" \
  || ok "finished-but-active tree not released"
[ -d "$T/trees/sandbox/job-fresh" ] && ok "fresh tree survived" \
  || bad "fresh tree was deleted"

echo; echo "pass=$PASS fail=$FAIL"
[ "$FAIL" -eq 0 ]