#!/usr/bin/env bash
# install_nas_mount.sh — install the /mnt/jarvis NAS automount (pgq-4).
# Units: systemd/mnt-jarvis.mount + systemd/mnt-jarvis.automount.
# Credentials stay in /etc/jarvis-nas.credentials (root 0600, never in this
# repo); this script only checks it exists and fixes its ownership/mode.
#
# Undo: sudo systemctl disable --now mnt-jarvis.automount
#       sudo rm /etc/systemd/system/mnt-jarvis.mount \
#              /etc/systemd/system/mnt-jarvis.automount
#       sudo systemctl daemon-reload
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SYSTEMD_DIR=/etc/systemd/system
MOUNT_POINT=/mnt/jarvis
CREDENTIALS=/etc/jarvis-nas.credentials

cd "$REPO_ROOT"

echo "==> Installing cifs-utils when missing"
if ! dpkg -s cifs-utils >/dev/null 2>&1; then
  sudo apt-get update -qq
  sudo apt-get install -y cifs-utils
fi

echo "==> Checking $CREDENTIALS"
if [ ! -f "$CREDENTIALS" ]; then
  echo "ERROR: $CREDENTIALS is missing. Create it as root (mode 0600) with:" >&2
  echo "  username=<nas user>" >&2
  echo "  password=<nas password>" >&2
  exit 1
fi
sudo chown root:root "$CREDENTIALS"
sudo chmod 600 "$CREDENTIALS"

echo "==> Copying units to $SYSTEMD_DIR"
sudo cp "$REPO_ROOT/systemd/mnt-jarvis.mount" "$SYSTEMD_DIR/mnt-jarvis.mount"
sudo cp "$REPO_ROOT/systemd/mnt-jarvis.automount" "$SYSTEMD_DIR/mnt-jarvis.automount"

echo "==> Reloading systemd, enabling the automount"
sudo systemctl daemon-reload
sudo systemctl enable --now mnt-jarvis.automount

echo "==> Preparing the backup tree (the first access triggers the mount)"
# Not fatal when the NAS is off: soft + TimeoutSec=30 means the attempt
# fails fast; the automount retries on the next access. Re-run this script
# (or just mkdir again) once the NAS is back.
if sudo mkdir -p "$MOUNT_POINT/backups/jarvis-db"; then
  echo "    $MOUNT_POINT/backups/jarvis-db ready"
else
  echo "WARNING: could not create $MOUNT_POINT/backups/jarvis-db (NAS off?)." >&2
  echo "         The automount retries on next access; re-run when the NAS is up." >&2
fi

echo "==> Done. Verify with:"
echo "    timeout 40 ls $MOUNT_POINT >/dev/null && findmnt $MOUNT_POINT"
echo "    # as agent: touch $MOUNT_POINT/backups/.w && rm $MOUNT_POINT/backups/.w"