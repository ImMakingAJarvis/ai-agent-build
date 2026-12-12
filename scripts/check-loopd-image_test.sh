#!/usr/bin/env bash
# check-loopd-image_test.sh — the fixture test for
# scripts/check-loopd-image.sh (card ELR-133, M4.9d): the real files
# pass all four checks, and each check fails on the fixture that breaks
# it (a Dockerfile missing one CLI, an env_file with an inline value,
# a docker-socket mount, a read-only notes mount).
set -u

here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/.." && pwd)"
check="$here/check-loopd-image.sh"
real_dockerfile="$repo/docker/loopd/Dockerfile"
real_compose="$repo/docker-compose.yml"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
fail=0

run_case() { # <name> <dockerfile> <compose> <want-rc> <fail-line|- >
  local name="$1" df="$2" cf="$3" want="$4" wantline="$5" out rc
  out="$(bash "$check" "$df" "$cf" 2>&1)"
  rc=$?
  if [ "$rc" -ne "$want" ]; then
    echo "FAIL $name: exit $rc, want $want"
    fail=1
    return
  fi
  if [ "$wantline" = "-" ]; then
    if printf '%s\n' "$out" | grep -q FAIL; then
      echo "FAIL $name: unexpected FAIL line:"
      printf '%s\n' "$out"
      fail=1
    else
      echo "ok $name"
    fi
    return
  fi
  if ! printf '%s\n' "$out" | grep FAIL | grep -q "$wantline"; then
    echo "FAIL $name: $wantline not reported FAIL:"
    printf '%s\n' "$out"
    fail=1
  else
    echo "ok $name"
  fi
}

# --- the real files pass all four checks --------------------------------
run_case "real files pass" "$real_dockerfile" "$real_compose" 0 "-"

# --- TestDockerfileInstallsFourClis --------------------------------------
# Drop the jarvis-kanban build line: the four-CLIs check must fail.
grep -v 'jarvis-kanban' "$real_dockerfile" > "$tmp/df-no-kanban"
run_case "dockerfile missing jarvis-kanban" "$tmp/df-no-kanban" \
  "$real_compose" 1 "TestDockerfileInstallsFourClis"

# --- TestComposeHasEnvFileByNameOnly -------------------------------------
# Inline a KEY=value item into the loopd block's env_file list.
awk '
  /^  loopd:$/ {f=1}
  f && !ins && /^      - \/home\/agent\/.config\/jarvis\/agent.env$/ {
    print "      - PLANE_API_KEY=sk-fixture-not-a-real-secret"; ins=1; next
  }
  f && /^  [a-z]/ && !/^  loopd:$/ {f=0}
  {print}' "$real_compose" > "$tmp/cf-inline-value"
run_case "env_file with inline value" "$real_dockerfile" \
  "$tmp/cf-inline-value" 1 "TestComposeHasEnvFileByNameOnly"

# --- TestComposeDoesNotMountDockerSock -----------------------------------
# Add a docker-socket mount to the loopd block's volumes.
awk '
  /^  loopd:$/ {f=1}
  f && !ins && /^    volumes:$/ {
    print; print "      - /var/run/docker.sock:/var/run/docker.sock"; ins=1; next
  }
  f && /^  [a-z]/ && !/^  loopd:$/ {f=0}
  {print}' "$real_compose" > "$tmp/cf-dockersock"
run_case "docker socket mounted" "$real_dockerfile" \
  "$tmp/cf-dockersock" 1 "TestComposeDoesNotMountDockerSock"

# --- TestComposeNotesMountReadWrite --------------------------------------
# Make the notes mount read-only.
sed 's|/opt/jarvis/notes$|/opt/jarvis/notes:ro|' "$real_compose" > "$tmp/cf-notes-ro"
if ! grep -q '/opt/jarvis/notes:ro' "$tmp/cf-notes-ro"; then
  echo "FAIL fixture: notes mount not found to make read-only"
  fail=1
else
  run_case "notes mount read-only" "$real_dockerfile" \
    "$tmp/cf-notes-ro" 1 "TestComposeNotesMountReadWrite"
fi

exit "$fail"
