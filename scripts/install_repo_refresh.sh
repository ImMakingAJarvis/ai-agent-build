#!/usr/bin/env bash
# install_repo_refresh.sh — deploy the shared mainline store refresher (J2).
#
# Installs:
#   - /usr/local/bin/jarvis-worktree      (built from this checkout, cmd/)
#   - /usr/local/bin/jarvis-repo-refresh (the refresh loop)
#   - /etc/systemd/system/jarvis-repo-refresh.{service,timer}
# Bootstraps:
#   - /var/lib/jarvis/repos and /var/lib/jarvis/trees
#   - default slug lines in /var/lib/jarvis/repos/config (idempotent)
#   - the mirrors themselves (one `jarvis-worktree ensure` per slug)
# Then enables + starts jarvis-repo-refresh.timer (every 5 min).
#
# Undo: sudo systemctl disable --now jarvis-repo-refresh.timer
# See specs/jarvis-repo-refresh.md.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN_DIR=/usr/local/bin
SYSTEMD_DIR=/etc/systemd/system
REPOS_ROOT=/var/lib/jarvis/repos
TREES_ROOT=/var/lib/jarvis/trees

cd "$REPO_ROOT"

echo "==> Building jarvis-worktree from this checkout"
go build -o /tmp/jarvis-worktree.j2 ./cmd/jarvis-worktree
sudo cp /tmp/jarvis-worktree.j2 "$BIN_DIR/jarvis-worktree.tmp"
sudo mv -f "$BIN_DIR/jarvis-worktree.tmp" "$BIN_DIR/jarvis-worktree"
sudo chmod 755 "$BIN_DIR/jarvis-worktree"
rm -f /tmp/jarvis-worktree.j2

echo "==> Installing jarvis-repo-refresh atomically"
sudo cp "$REPO_ROOT/scripts/jarvis-repo-refresh" "$BIN_DIR/jarvis-repo-refresh.tmp"
sudo mv -f "$BIN_DIR/jarvis-repo-refresh.tmp" "$BIN_DIR/jarvis-repo-refresh"
sudo chmod 755 "$BIN_DIR/jarvis-repo-refresh"

echo "==> Installing systemd units"
sudo cp "$REPO_ROOT/systemd/jarvis-repo-refresh.service" "$SYSTEMD_DIR/jarvis-repo-refresh.service"
sudo cp "$REPO_ROOT/systemd/jarvis-repo-refresh.timer" "$SYSTEMD_DIR/jarvis-repo-refresh.timer"
sudo systemctl daemon-reload

echo "==> Bootstrapping store dirs"
mkdir -p "$REPOS_ROOT" "$TREES_ROOT"

echo "==> Ensuring default slugs in $REPOS_ROOT/config"
CONFIG="$REPOS_ROOT/config"
touch "$CONFIG"
add_default() { # slug url
  grep -qE "^$1([[:space:]]|$)" "$CONFIG" || echo "$1 $2" >> "$CONFIG"
}
add_default ai-agent-build https://github.com/ImMakingAJarvis/ai-agent-build.git
add_default odo https://github.com/ImMakingAJarvis/odo.git
add_default reel https://github.com/ImMakingAJarvis/Reel.git

echo "==> Bootstrapping/refreshing mirrors (one ensure per slug)"
while read -r slug _url; do
  [[ -z "${slug// /}" || "$slug" == \#* ]] && continue
  echo "--- ensure $slug"
  jarvis-worktree ensure "$slug" --repos-root "$REPOS_ROOT" || \
    echo "WARN: ensure $slug failed (timer will retry)" >&2
done < "$CONFIG"

echo "==> Enabling timer"
sudo systemctl enable --now jarvis-repo-refresh.timer

echo "==> Done"
systemctl list-timers jarvis-repo-refresh.timer --no-pager || true
du -sh "$REPOS_ROOT"/*.git 2>/dev/null || true
df -h / | tail -1