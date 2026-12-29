#!/usr/bin/env bash
# Tests for scripts/improve_topup.py (dual backlog, repeatable refills)
# and the think pause switch (Nathan, 2026-12-12).
#
#   bash scripts/improve_topup_test.sh
set -u
cd "$(dirname "$0")/.."

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

pass=0
fail=0
ok()  { pass=$((pass+1)); printf 'ok   - %s\n' "$1"; }
bad() { fail=$((fail+1)); printf 'FAIL - %s\n' "$1"; }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1 (want [$3] got [$2])"; fi; }

mkdir -p "$tmp/bin" "$tmp/data/jobs" "$tmp/repo/config"

# Fake jarvis-jobs: records `add` by creating the job dir (status ready,
# the given tags) — the job store IS the dedupe ledger the script reads.
cat > "$tmp/bin/jarvis-jobs" <<'EOT'
#!/usr/bin/env bash
id=""; tags=""
while [ $# -gt 0 ]; do
  case "$1" in
    -id) id="$2"; shift 2;;
    -tags) tags="$2"; shift 2;;
    *) shift;;
  esac
done
[ -n "$id" ] || exit 1
mkdir -p "$JARVIS_DATA_DIR/jobs/$id"
printf '{"status":"ready"}' > "$JARVIS_DATA_DIR/jobs/$id/state.json"
tl=$(printf '%s' "$tags" | sed 's/,/","/g; s/^/["/; s/$/"]/')
printf '{"tags": %s}' "$tl" > "$JARVIS_DATA_DIR/jobs/$id/job.json"
EOT
chmod +x "$tmp/bin/jarvis-jobs"

run_improve() {
  JARVIS_REPO_DIR="$tmp/repo" JARVIS_DATA_DIR="$tmp/data" \
    PATH="$tmp/bin:$PATH" python3 scripts/improve_topup.py
}
run_think() {
  JARVIS_REPO_DIR="$tmp/repo" JARVIS_DATA_DIR="$tmp/data" \
    PATH="$tmp/bin:$PATH" python3 scripts/think_topup.py
}
job() { [ -d "$tmp/data/jobs/$1" ]; }
status() { python3 -c "import json,sys; print(json.load(open(sys.argv[1]))['status'])" \
  "$tmp/data/jobs/$1/state.json"; }
nrefills() { ls -d "$tmp/data/jobs"/improve-refill-* 2>/dev/null | wc -l; }

day=$(date -u +%Y%m%d)

# 1. Floor: entries in the repo backlog become improve jobs, up to FLOOR.
printf '# Improve backlog\n\n## Entries\n- alpha: first target\n- beta: second\n' \
  > "$tmp/repo/config/improve-backlog.md"
out=$(run_improve)
job improve-alpha && ok "queues improve-alpha" || bad "queues improve-alpha"
job improve-beta && ok "queues improve-beta (floor 2)" || bad "queues improve-beta"

# 2. Exhausted backlog -> refill queued (repeatable policy).
printf '# Improve backlog\n\n## Entries\n' > "$tmp/repo/config/improve-backlog.md"
# consume the two ready jobs so the floor is not already met
printf '{"status":"done"}' > "$tmp/data/jobs/improve-alpha/state.json"
printf '{"status":"done"}' > "$tmp/data/jobs/improve-beta/state.json"
rm -rf "$tmp/data/jobs"
out=$(run_improve)
job "improve-refill-$day-1" && ok "exhausted backlog queues a refill" \
  || bad "exhausted backlog queues a refill (out: $out)"

# 3. Refill still active -> no second refill.
out=$(run_improve)
check "no duplicate refill while one is active" "$(nrefills)" "1"

# 4. Live backlog (<data>/improve/backlog.md) entries are consumed.
mkdir -p "$tmp/data/improve"
printf '# Improve backlog (live)\n\n- gamma: live target\n' > "$tmp/data/improve/backlog.md"
printf '{"status":"done"}' > "$tmp/data/jobs/improve-refill-$day-1/state.json"
out=$(run_improve)
job improve-gamma && ok "live backlog entry queued" \
  || bad "live backlog entry queued (out: $out)"

# 5. Think pause flag -> top-up is a no-op even with backlog entries.
printf '# Think backlog\n\n## Entries\n- t1: something\n' > "$tmp/repo/config/think-backlog.md"
rm -f "$tmp/data/jobs/improve-gamma/state.json" # irrelevant, keep quiet
touch "$tmp/data/think-paused"
out=$(run_think)
printf '%s' "$out" | grep -q PAUSED && ok "think top-up reports PAUSED" \
  || bad "think top-up reports PAUSED (out: $out)"
job think-t1 && bad "think-t1 must NOT be queued while paused" \
  || ok "no think job queued while paused"
rm "$tmp/data/think-paused"
run_think >/dev/null
job think-t1 && ok "think resumes when flag removed" || bad "think resumes when flag removed"

# 6. A real verification job tagged improve is not an idle-floor job.
floor="$tmp/floor"
mkdir -p "$floor/jobs/real-verify" "$floor/jobs/idle-run"
printf '%s' '{"status":"ready"}' > "$floor/jobs/real-verify/state.json"
printf '%s' '{"status":"ready"}' > "$floor/jobs/idle-run/state.json"
printf '%s' '{"tags":["improve"],"class":"build","source":"verify"}' > "$floor/jobs/real-verify/job.json"
printf '%s' '{"tags":["improve"],"class":"background","source":"improve"}' > "$floor/jobs/idle-run/job.json"
count=$(JARVIS_DATA_DIR="$floor" python3 -c 'import sys; sys.path.insert(0, "scripts"); import improve_topup as m; print(m.count_active_improve())')
check "real tagged verification does not satisfy idle floor" "$count" "1"

printf '\n%d passed, %d failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]