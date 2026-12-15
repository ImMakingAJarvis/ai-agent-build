---
id: nas
name: NAS (TempleOfTime)
summary: Synology NAS at 111.1.2.222 — hosts Plane and is the durable store for benchmark results and future media.
group: external
kind: external
status: external
ports: ["SMB, DSM 5000/5001"]
units: [mnt-jarvis.mount, mnt-jarvis.automount]
docs: [docs/reel/jellyfin-baseline.md]
depends_on: []
---

## Purpose

Durable storage off this box (Nathan, 2026-11-04: save benchmark results
to the NAS; the local 1 TB SSD is working space). Media source for Reel
later. The on-box half is the backup mount: `mnt-jarvis.automount`
mounts the share at `/mnt/jarvis` on first access and drops it after
10 idle minutes.

## Interfaces

- SMB share `JarvissFolder` on `//111.1.2.222` (Nathan, 2026-11-04:
  "Jarvissfolder is what I meant" — the live NAS lists `JarvissFolder`;
  a share named plain `Jarviss` has never existed there, though months of
  notes waited for it under the misreading).
- Credentials in `/etc/jarvis-nas.credentials` (root 600; `username=` /
  `password=` lines, the mount.cifs format). Never in this repo.

## Configuration

- `systemd/mnt-jarvis.mount`: `What=//111.1.2.222/JarvissFolder`,
  `Where=/mnt/jarvis`, `Type=cifs`, options
  `credentials=/etc/jarvis-nas.credentials,uid=1001,gid=1001,file_mode=0640,dir_mode=0750,vers=3.0,soft,nofail,_netdev`,
  `TimeoutSec=30`. uid/gid 1001 is `agent`, so backup jobs write as the
  agent user.
- `systemd/mnt-jarvis.automount`: `Where=/mnt/jarvis`,
  `TimeoutIdleSec=600`, `WantedBy=multi-user.target` — the enabled unit;
  the mount is pulled in on access.
- `soft` + `TimeoutSec=30` + `nofail` are deliberate: a hung network
  mount once stalled the whole box (notes/ideas/cpu-load-audit.md, the
  2026-11-19 FUSE hang). A NAS that is off must fail fast, never hang.
- Backup tree: `/mnt/jarvis/backups/jarvis-db` (created by
  `scripts/install_nas_mount.sh`).

## Data

- Benchmark results and backups; future media library.

## Deploy

    sudo scripts/install_nas_mount.sh

Installs cifs-utils when missing, copies both units to
`/etc/systemd/system/`, checks `/etc/jarvis-nas.credentials` (root 600),
enables `mnt-jarvis.automount`, and creates the backup tree. Re-run after
editing either unit file (the script copies, systemd does not read
`systemd/` in place).

## Verify live

    timeout 40 ls /mnt/jarvis >/dev/null && findmnt /mnt/jarvis
    # expect FSTYPE=cifs on /mnt/jarvis (the ls triggers the automount)

    # as agent (uid 1001 must be able to write through the mount):
    touch /mnt/jarvis/backups/.w && rm /mnt/jarvis/backups/.w

    systemctl is-enabled mnt-jarvis.automount   # enabled

## Failure modes

- NAS off or share unreachable: the automount trigger fails fast (`soft`,
  30 s timeout, `nofail`) and **backups fall back to local**
  (`/mnt/ssd1t`, per notes/ideas/backup-audit.md) — nothing stalls, the
  boot is not held. Re-check with `findmnt /mnt/jarvis` once the NAS is
  back; the automount retries on the next access automatically.
- Missing or wrong `/etc/jarvis-nas.credentials`: the mount trigger fails
  (auth error in `journalctl -u mnt-jarvis.mount`); the install script
  refuses to enable without the file.
- The share named in the Reel plan did not exist; the agent guessed share
  names twice before Nathan clarified (2026-11-04) — and the clarification
  ("Jarvissfolder is what I meant") was then misread as `Jarviss`, so
  weeks of notes waited on a share name that never existed. Check
  `smbclient -L //111.1.2.222 -A /etc/jarvis-nas.credentials` before
  trusting a share name from notes.