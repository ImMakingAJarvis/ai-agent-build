#!/usr/bin/env bash
# install_agent_run.sh — install agent-run.service so coding rounds start on boot.
# Same pattern as scripts/install_chat.sh (system unit, User=agent, atomic bin copy).
#
# Inhibit without disable:  touch /var/lib/jarvis/agent-run.disabled
# Undo:                     rm /var/lib/jarvis/agent-run.disabled && sudo systemctl start agent-run
# Also:                     sudo systemctl disable --now agent-run
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN_DIR=/usr/local/bin
SYSTEMD_DIR=/etc/systemd/system
NOTES_DIR=/var/lib/jarvis

cd "$REPO_ROOT"

echo "==> Installing agent-run script atomically"
# chmod to the target mode BEFORE the rename: the file must never exist at
# its final name with the wrong mode, even briefly (card agent-run-doorbells).
sudo cp "$REPO_ROOT/scripts/agent-run" "$BIN_DIR/agent-run.tmp"
sudo chmod 755 "$BIN_DIR/agent-run.tmp"
sudo mv -f "$BIN_DIR/agent-run.tmp" "$BIN_DIR/agent-run"

echo "==> Installing jarvis-swap atomically (agent-run's photo-window bracket calls it)"
sudo cp "$REPO_ROOT/scripts/jarvis-swap" "$BIN_DIR/jarvis-swap.tmp"
sudo mv -f "$BIN_DIR/jarvis-swap.tmp" "$BIN_DIR/jarvis-swap"
sudo chmod 755 "$BIN_DIR/jarvis-swap"

echo "==> Installing agent-local atomically"
sudo cp "$REPO_ROOT/scripts/agent-local" "$BIN_DIR/agent-local.tmp"
sudo mv -f "$BIN_DIR/agent-local.tmp" "$BIN_DIR/agent-local"
sudo chmod 755 "$BIN_DIR/agent-local"

echo "==> Installing agent-run-restart atomically"
sudo cp "$REPO_ROOT/scripts/agent-run-restart" "$BIN_DIR/agent-run-restart.tmp"
sudo mv -f "$BIN_DIR/agent-run-restart.tmp" "$BIN_DIR/agent-run-restart"
sudo chmod 755 "$BIN_DIR/agent-run-restart"

# The round prompt's MACHINE SNAPSHOT comes from this script; without an
# installer it was put in place by hand once and drifted behind the repo.
echo "==> Installing jarvis-stack-status atomically"
sudo cp "$REPO_ROOT/scripts/jarvis-stack-status" "$BIN_DIR/jarvis-stack-status.tmp"
sudo mv -f "$BIN_DIR/jarvis-stack-status.tmp" "$BIN_DIR/jarvis-stack-status"
sudo chmod 755 "$BIN_DIR/jarvis-stack-status"

echo "==> Building and installing jarvis-jobs atomically (the round runner: J5 per-job worktrees)"
# sudo's secure_path usually lacks /usr/local/go/bin, and building as root
# would use an empty module cache — resolve go explicitly and build as the
# invoking user when we are root (warm GOMODCACHE, no re-downloads).
GO_BIN="$(command -v go 2>/dev/null || true)"
[[ -x "$GO_BIN" ]] || GO_BIN=/usr/local/go/bin/go
[[ -x "$GO_BIN" ]] || { echo "go toolchain not found; cannot build jarvis-jobs" >&2; exit 1; }
BUILD_AS=("$GO_BIN")
if [[ "$(id -u)" -eq 0 && -n "${SUDO_USER:-}" && "$SUDO_USER" != "root" ]]; then
  BUILD_AS=(sudo -u "$SUDO_USER" -H "$GO_BIN")
fi
"${BUILD_AS[@]}" build -o /tmp/jarvis-jobs.build.$$ ./cmd/jarvis-jobs
sudo cp /tmp/jarvis-jobs.build.$$ "$BIN_DIR/jarvis-jobs.tmp"
sudo mv -f "$BIN_DIR/jarvis-jobs.tmp" "$BIN_DIR/jarvis-jobs"
sudo chmod 755 "$BIN_DIR/jarvis-jobs"
rm -f /tmp/jarvis-jobs.build.$$

echo "==> Installing agent-cloud atomically (the cloud lane; idles unless AGENT_LANES=split)"
sudo cp "$REPO_ROOT/scripts/agent-cloud" "$BIN_DIR/agent-cloud.tmp"
sudo chmod 755 "$BIN_DIR/agent-cloud.tmp"   # mode before rename, as above
sudo mv -f "$BIN_DIR/agent-cloud.tmp" "$BIN_DIR/agent-cloud"
sudo cp systemd/agent-cloud.service "$SYSTEMD_DIR/agent-cloud.service"
# Not enabled here: turning the cloud lane on is a deliberate step
# (docs/agent-lanes.md — set AGENT_LANES=split, then enable --now).

echo "==> Installing agent-run drop-ins (no restart)"
sudo mkdir -p "$SYSTEMD_DIR/agent-run.service.d"
# Broker URL for every binary a round spawns (jarvis-photo, jarvis-mq,
# jarvis-jobs). Missing this = "RABBITMQ_URL is not set" on every broker
# call from a round. specs/rabbitmq.md, "Failure modes".
if [[ ! -f /home/agent/.config/jarvis/rabbitmq-host.env ]]; then
  echo "WARNING: no rabbitmq-host.env — run scripts/jarvis-rabbit-env first."
  echo "         agent-run will refuse to start until it exists (plain EnvironmentFile=)."
fi
# Every drop-in in the tree, not a named list: a drop-in added to the repo
# and left out of an explicit cp here is installed nowhere, which is how
# rabbitmq-env.conf (the broker URL for every round) lived on this box only
# and never in git until 2026-12-21. Copy the directory's *.conf instead; a
# drop-in the box has and the repo does not is left alone (cp only writes
# what the tree has), so this never deletes anything.
sudo cp systemd/agent-run.service.d/*.conf "$SYSTEMD_DIR/agent-run.service.d/"

echo "==> Installing logrotate cap for agent.log (copytruncate; StandardOutput=append: never rotates)"
sudo mkdir -p /etc/logrotate.d
sudo cp "$REPO_ROOT/logrotate/jarvis-agent-run" /etc/logrotate.d/jarvis-agent-run

echo "==> Notes/inhibit dir (agent owns, nathan can touch the disable file)"
sudo mkdir -p "$NOTES_DIR"
sudo chown agent:nathan "$NOTES_DIR"
sudo chmod 2775 "$NOTES_DIR"

echo "==> Installing systemd unit"
sudo cp systemd/agent-run.service "$SYSTEMD_DIR/agent-run.service"
sudo systemctl daemon-reload
sudo systemctl enable agent-run

if [[ -f "$NOTES_DIR/agent-run.disabled" ]]; then
  echo "==> $NOTES_DIR/agent-run.disabled exists; not starting"
  exit 0
fi
if pgrep -f '/usr/local/bin/agent-run' >/dev/null; then
  echo "==> agent-run already running; enabled for next boot, not starting a second copy"
  # Documented exception to the "restart, not start" rule (PR #876 / #821):
  # the loop holds the queue and any running round, so the installer never
  # restarts it — agent-run-restart is the sanctioned path and it defers to
  # the gap between rounds. Say so at the trap, or the binaries installed
  # above sit inactive while the old loop keeps serving (the 2026-12-21
  # lost-restart incident, specs/agent-run.md "Failure modes").
  echo "==> The running loop keeps the OLD script/binaries; the ones just"
  echo "==> installed apply at the next restart. To apply them now:"
  echo "==>     agent-run-restart"
  echo "==> (never 'systemctl restart agent-run' — that kills the running round)"
  exit 0
fi

echo "==> Starting agent-run"
sudo systemctl start agent-run
sleep 2
if systemctl is-active --quiet agent-run; then
  echo "==> agent-run is active"
else
  echo "==> ERROR: agent-run failed to start" >&2
  journalctl -u agent-run --no-pager -n 30 >&2 || true
  exit 1
fi
