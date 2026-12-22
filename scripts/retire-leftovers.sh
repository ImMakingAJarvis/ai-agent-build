#!/usr/bin/env bash
# retire-leftovers.sh — read-only sweep for retired-service leftovers.
#
# Reports (and removes nothing):
#   1. exited containers whose image no compose service declares — a
#      retired service's containers, or one-off test/demo containers;
#   2. images that no container (running or exited) references and that
#      no compose service declares — `docker rmi` candidates, subject to
#      the guards in docs/service-retirement.md §2 (rollback images and
#      build-tool images are legitimate non-leftovers).
#
# Run from the repo root (needs docker-compose.yml). Always exits 0:
# this is a report, the judgment is the operator's.
set -euo pipefail

COMPOSE="${COMPOSE:-docker-compose.yml}"
if [[ ! -f $COMPOSE ]]; then
    echo "retire-leftovers: run from the repo root ($COMPOSE not found)" >&2
    exit 1
fi

# Images declared by compose services — declared means "in use", never flagged.
compose_images=$(grep -E '^[[:space:]]+image:[[:space:]]*' "$COMPOSE" |
    sed 's/.*image:[[:space:]]*//' | tr -d '"' | sort -u)

# Image refs as recorded by containers (name:tag, or a short id when the
# container's tag was rebuilt away) — a reference of either kind counts.
ref_images=$(docker ps -a --format '{{.Image}}' | sort -u)

echo "== exited containers whose image no compose service declares =="
found=0
while IFS=$'\t' read -r name image status; do
    if ! grep -qxF "$image" <<<"$compose_images"; then
        printf '  %-24s %-40s %s\n' "$name" "$image" "$status"
        found=1
    fi
done < <(docker ps -a --filter status=exited --format '{{.Names}}\t{{.Image}}\t{{.Status}}')
[[ $found == 0 ]] && echo "  (none)"

echo "== images no container references and no compose service declares =="
found=0
while IFS=$'\t' read -r ref id size; do
    if [[ $ref == "<none>"* ]]; then continue; fi
    if grep -qxF "$ref" <<<"$compose_images"; then continue; fi
    if grep -qxF "$ref" <<<"$ref_images" || grep -qxF "$id" <<<"$ref_images"; then continue; fi
    printf '  %-45s %-14s %s\n' "$ref" "$id" "$size"
    found=1
done < <(docker images --format '{{.Repository}}:{{.Tag}}\t{{.ID}}\t{{.Size}}')
[[ $found == 0 ]] && echo "  (none)"

echo "report only — removal guards: docs/service-retirement.md"