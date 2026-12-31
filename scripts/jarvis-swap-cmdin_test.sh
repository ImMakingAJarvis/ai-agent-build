#!/usr/bin/env bash
# Regression test: closing a swap window with the brain already serving
# must stop the art and bench compose services as well as the call engines.
set -euo pipefail

REPO="$(cd "$(dirname "$0")/.." && pwd)"
SWAP_SRC="$REPO/scripts/jarvis-swap"

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
mkdir -p "$WORK/bin" "$WORK/repo" "$WORK/state"

DOCKER_LOG="$WORK/docker.log"
: > "$DOCKER_LOG"

cat > "$WORK/bin/docker" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$DOCKER_LOG"
exit 0
EOF
cat > "$WORK/bin/jarvis-watchdog" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
chmod +x "$WORK/bin/docker" "$WORK/bin/jarvis-watchdog"
export DOCKER_LOG
PATH="$WORK/bin:$PATH"

export JARVIS_SWAP_SOURCE_ONLY=1
. "$SWAP_SRC"

# Keep every file written by cmd_in inside the temporary test directory.
REPO="$WORK/repo"
STATE="$WORK/state"
LOG="$STATE/swap.log"
WINDOW_STATE="$STATE/swap-window.json"
: > "$LOG"
DRY_RUN=0

brain_up() { return 0; }
notify() { :; }
loopd_call() { return 0; }

cmd_in --reason test

if ! grep -qE '(^|[[:space:]])compose stop art bench([[:space:]]|$)' "$DOCKER_LOG"; then
  echo "FAIL: docker log missing 'compose stop art bench' on the brain-already-serving path" >&2
  exit 1
fi

echo "PASS: brain-already-serving close stops art and bench"
