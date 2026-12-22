#!/usr/bin/env bash
# Tests for the Queue section of scripts/jarvis-stack-status: the per-state
# counts and the per-band composition (job-id families) behind each count.
#
#   bash scripts/stack_status_queue_test.sh
set -u
cd "$(dirname "$0")/.."

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

pass=0
fail=0
ok()  { pass=$((pass+1)); printf 'ok   - %s\n' "$1"; }
bad() { fail=$((fail+1)); printf 'FAIL - %s\n' "$1"; }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1 (want [$3] got [$2])"; fi; }
has() { case "$2" in *"$3"*) ok "$1";; *) bad "$1 (missing [$3] in: $2)";; esac; }
hasnt() { case "$2" in *"$3"*) bad "$1 (unexpected [$3] in: $2)";; *) ok "$1";; esac; }

mkdir -p "$tmp/bin"

# Fake jarvis-jobs: a fixed `list` table plus the store's summary line.
cat > "$tmp/bin/jarvis-jobs" <<'EOT'
#!/usr/bin/env bash
[ "$1" = "list" ] || exit 0
cat <<'LIST'
ready    chat-1797856056-ea82            nathan  something
running  improve-engine-restart-1835     nathan  a round
running  improve-stack-status-bands      nathan  this round
waiting  review-7812b2d2-c2              nathan  review
waiting  review-3fd58651                 nathan  review
waiting  review-f16096fb                 nathan  review
waiting  chat-1797849265-0e36            nathan  chat
parked   task-1796866758-ae3a337f        nathan  task
parked   task-1797396930-7c567612        nathan  task
parked   plan-deploy-x                   nathan  plan
failed   chat-1794006715-9749            nathan  chat
failed   chat-1794024361-5457            nathan  chat
failed   chat-1794090835-340e            nathan  chat
done     done-job-1                      nathan  history
# 14 jobs: 1 ready, 2 running, 4 waiting, 3 parked, 3 failed, 1 done
LIST
EOT
chmod +x "$tmp/bin/jarvis-jobs"

# Load the script (no .py extension) as a module.
load() {
  PATH="$tmp/bin:$PATH" python3 - "$PWD/scripts/jarvis-stack-status" <<'EOT'
import importlib.machinery, importlib.util, json, sys
loader = importlib.machinery.SourceFileLoader("ss", sys.argv[1])
spec = importlib.util.spec_from_loader("ss", loader)
ss = importlib.util.module_from_spec(spec)
loader.exec_module(ss)

# 1. family extraction
fam = [ss.job_family(i) for i in (
    "review-7812b2d2-c2", "chat-1797849265-0e36",
    "improve-engine-restart-1835-attribution", "nodash", "")]
print("FAM " + " ".join(fam))

# 2. queue_counts: flat counts + band composition, summary line skipped
q = ss.queue_counts()
print("COUNTS " + json.dumps(q["counts"], sort_keys=True))
print("WAIT " + json.dumps(q["bands"]["waiting"], sort_keys=True))
print("PARKED " + json.dumps(q["bands"]["parked"], sort_keys=True))

# 3. human rendering of a minimal report
report = {"containers": [], "engines": [], "known_engines": [],
          "host": {"ram_free": "1 GiB", "ram_total": "2 GiB"},
          "services": {}, "queue": q, "swap": None, "context": None,
          "ok": True, "problems": []}
ss.print_human(report)
EOT
}

out=$(load) || { echo "script failed to load"; exit 1; }

check "family is the id's first segment" "$(sed -n 's/^FAM //p' <<<"$out")" \
  "review chat improve nodash "
check "flat counts unchanged" "$(sed -n 's/^COUNTS //p' <<<"$out")" \
  '{"done": 1, "failed": 3, "parked": 3, "ready": 1, "running": 2, "waiting": 4}'
check "waiting band composition" "$(sed -n 's/^WAIT //p' <<<"$out")" \
  '{"chat": 1, "review": 3}'
check "parked band composition" "$(sed -n 's/^PARKED //p' <<<"$out")" \
  '{"plan": 1, "task": 2}'

human=$(sed -n '/^Queue (agent jobs):/,$p' <<<"$out")
has "counts line still printed" "$human" "failed 3, parked 3, ready 1, running 2, waiting 4"
has "band tally for a big band" "$human" "waiting: review×3, chat×1"
has "band tally for parked" "$human" "parked: task×2, plan×1"
has "band tally for failed" "$human" "failed: chat×3"
hasnt "band below the threshold gets no line" "$human" "running: improve×2"
hasnt "done is history, never broken down" "$human" "done: done×1"

# "+N other" when a band has more families than BAND_TOP shows.
other=$(PATH="$tmp/bin:$PATH" python3 - "$PWD/scripts/jarvis-stack-status" <<'EOT'
import importlib.machinery, importlib.util, sys
loader = importlib.machinery.SourceFileLoader("ss", sys.argv[1])
spec = importlib.util.spec_from_loader("ss", loader)
ss = importlib.util.module_from_spec(spec)
loader.exec_module(ss)
ss.BAND_MIN, ss.BAND_TOP = 3, 2
q = {"counts": {"waiting": 10},
     "bands": {"waiting": {"review": 5, "chat": 3, "task": 2}}}
ss.print_human({"containers": [], "engines": [], "known_engines": [],
                "host": {}, "services": {},
                "queue": q, "ok": True, "problems": []})
EOT
)
has "'+N other' folds the tail families" "$other" "waiting: review×5, chat×3 +2 other"

printf '\n%d passed, %d failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]