#!/usr/bin/env bash
# check-loopd-image — static checks for the loopd image and its compose
# service (card ELR-133, M4.9d): the Dockerfile installs the four jarvis
# CLIs a loop task calls (jarvis-notes, jarvis-board, jarvis-discord,
# jarvis-kanban) plus bash and jq, and the compose service keeps its
# credentials out of the file and the image (env_file by name only, no
# docker socket, the notes mount writable).
#
#   scripts/check-loopd-image.sh [DOCKERFILE] [COMPOSE_FILE]
#
# Defaults to docker/loopd/Dockerfile and docker-compose.yml at the repo
# root. Prints one line per check, `ok` or `FAIL`, and exits 1 when any
# check fails.
set -u

here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/.." && pwd)"
dockerfile="${1:-$repo/docker/loopd/Dockerfile}"
compose="${2:-$repo/docker-compose.yml}"

fail=0
report() { # <check> <rc>
  if [ "$2" -eq 0 ]; then
    printf '%-42s ok\n' "$1"
  else
    printf '%-42s FAIL\n' "$1"
    fail=1
  fi
}

# loopd_block prints the loopd service block of the compose file: from
# the `  loopd:` line to the next services-level key (indent 0-2, not a
# comment).
loopd_block() {
  awk '
    /^  loopd:$/ {f=1; next}
    f {
      line=$0
      sub(/^[ \t]+/, "", line)
      if (line ~ /^#/ || line == "") { print; next }
      indent = length($0) - length(line)
      if (indent <= 2) f=0
      if (f) print
    }' "$compose"
}

# TestDockerfileInstallsFourClis: the Dockerfile builds the three cmd/
# CLIs, copies the jarvis-notes Python script, and apt-installs bash and
# jq (the hooks need both).
TestDockerfileInstallsFourClis() {
  grep -q -- '-o /out/jarvis-board ./cmd/jarvis-board' "$dockerfile" &&
  grep -q -- '-o /out/jarvis-discord ./cmd/jarvis-discord' "$dockerfile" &&
  grep -q -- '-o /out/jarvis-kanban ./cmd/jarvis-kanban' "$dockerfile" &&
  grep -q 'scripts/jarvis-notes' "$dockerfile" &&
  grep -Eq 'apt-get install.*\bbash\b' "$dockerfile" &&
  grep -Eq 'apt-get install.*\bjq\b' "$dockerfile"
}

# TestComposeHasEnvFileByNameOnly: the loopd service has an env_file and
# no list entry in its block carries an inline `KEY=value` (an env_file
# item or an environment list item with an `=` would put a secret-looking
# value into the compose file).
TestComposeHasEnvFileByNameOnly() {
  loopd_block | grep -q '^[[:space:]]*env_file:' &&
  ! loopd_block | grep -q '^[[:space:]]*-[[:space:]]*[^[:space:]=]*='
}

# TestComposeDoesNotMountDockerSock: the loopd block never widens to the
# docker socket.
TestComposeDoesNotMountDockerSock() {
  ! loopd_block | grep -q 'docker\.sock'
}

# TestComposeNotesMountReadWrite: the loopd block maps the repo's notes
# dir into the container and the mapping is not read-only.
TestComposeNotesMountReadWrite() {
  loopd_block | grep -E '^[[:space:]]*-[[:space:]]*[^[:space:]]*notes[^[:space:]]*:' | grep -vq ':ro'
}

TestDockerfileInstallsFourClis; report "TestDockerfileInstallsFourClis" $?
TestComposeHasEnvFileByNameOnly; report "TestComposeHasEnvFileByNameOnly" $?
TestComposeDoesNotMountDockerSock; report "TestComposeDoesNotMountDockerSock" $?
TestComposeNotesMountReadWrite; report "TestComposeNotesMountReadWrite" $?

exit "$fail"
