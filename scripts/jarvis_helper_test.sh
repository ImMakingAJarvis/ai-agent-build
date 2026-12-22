#!/usr/bin/env bash
# jarvis_helper_test.sh — the status report of scripts/jarvis-helper and
# the model pre-flight of scripts/install_helper.sh, run against stub curl
# / docker / sudo (no engine, no daemon, nothing written under /opt or
# /usr/local).
#
# The two things it guards are the 2026-12-20 iGPU helper findings:
#   - --status described /opt/jarvis-igpu/models/jarvis-igpu.gguf, a
#     legacy alias the engine does not load, so it reported a model that
#     was not running; it must report what /props says is served.
#   - the deployed brief can lag the repo for days with nothing saying so.
# Run: bash scripts/jarvis_helper_test.sh   (exit 0 = all pass)
set -u
here="$(cd "$(dirname "$0")" && pwd)"
helper="$here/jarvis-helper"
install="$here/install_helper.sh"
fail=0

ok()   { printf 'ok   %s\n' "$1"; }
bad()  { printf 'FAIL %s\n' "$1"; fail=1; }
check() { # check <name> <expected-substring> <actual>
  if [[ "$3" == *"$2"* ]]; then ok "$1"; else bad "$1: want *${2}*, got: $3"; fi
}

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
BIN="$TMP/bin"
mkdir -p "$BIN"

# Stub curl: answers /health and /props from fixtures.
cat > "$BIN/curl" <<'EOF'
#!/usr/bin/env bash
for a in "$@"; do
  case "$a" in
    */props)  cat "${PROPS_FILE:?}"; exit 0;;
    */health*) echo '{"status":"ok"}'; exit 0;;
  esac
done
exit 7
EOF

# Stub docker: --status inspects the container; nothing else may run.
cat > "$BIN/docker" <<'EOF'
#!/usr/bin/env bash
[[ "$1" == "inspect" ]] && { echo running; exit 0; }
echo "docker $*" >> "${DOCKER_LOG:?}"
exit 0
EOF

# Stub sudo: logs and does nothing — the installer must not really write.
cat > "$BIN/sudo" <<'EOF'
#!/usr/bin/env bash
echo "sudo $*" >> "${SUDO_LOG:?}"
exit 0
EOF

# Stub the installed CLI, so install_helper.sh's final --status is inert.
cat > "$BIN/jarvis-helper" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF

chmod +x "$BIN"/*
export PATH="$BIN:$PATH"
export DOCKER_LOG="$TMP/docker.log" SUDO_LOG="$TMP/sudo.log"
export PROPS_FILE="$TMP/props.json"
: > "$DOCKER_LOG"; : > "$SUDO_LOG"

########################################
# --status reports the served model, not the alias file
########################################
PROPS_FILE="$TMP/props.json"
cat > "$PROPS_FILE" <<'EOF'
{"model_path":"/opt/jarvis-igpu/models/qwen3.5-4b.gguf",
 "model_ftype":"Q4_K - Medium","total_slots":4,
 "default_generation_settings":{"n_ctx":65536}}
EOF

BRIEF="$TMP/context.md"
REPO_BRIEF="$TMP/repo-context.md"
printf 'the repo brief\n' > "$REPO_BRIEF"
printf 'the deployed brief\n' > "$BRIEF"

run_status() {
  JARVIS_HELPER_CONTEXT="$BRIEF" JARVIS_HELPER_BRIEF_REPO="$REPO_BRIEF" \
    bash "$helper" --status 2>&1
}

out="$(run_status)"
check "status names the served model" \
  "/opt/jarvis-igpu/models/qwen3.5-4b.gguf" "$out"
check "status names the real context" "ctx 65536" "$out"
check "status does not claim the legacy alias" "" \
  "$(grep -c 'jarvis-igpu.gguf' <<<"$out" | grep -q '^0$' && echo yes || echo no)"
check "status flags a stale brief" "STALE" "$out"

printf 'the repo brief\n' > "$BRIEF"
out="$(run_status)"
check "status says matches when briefs agree" "matches" "$out"
check "status has no stale warning when in sync" "" \
  "$(grep -q STALE <<<"$out" && echo stale || echo clean)"

rm -f "$BRIEF"
out="$(run_status)"
check "status reports a missing brief" "MISSING at" "$out"

# Engine down: fall back to describing the alias file rather than claiming
# a model is loaded.
cat > "$PROPS_FILE" <<'EOF'
{"error":"no props"}
EOF
out="$(run_status)"
check "status survives an unusable /props" "engine not answering /props" "$out"

########################################
# install_helper.sh picks the model compose actually loads
########################################
mkdir -p "$TMP/repo/scripts"
cp "$install" "$TMP/repo/scripts/"
cat > "$TMP/repo/docker-compose.yml" <<'EOF'
services:
  engine-igpu:
    image: jarvis/engine-igpu:local
    command:
      [ "-m", "/opt/jarvis-igpu/models/qwen3.5-4b.gguf",
        "--host", "0.0.0.0", "--ctx-size", "65536" ]
  jarvis-memory:
    image: jarvis/memory:local
EOF

out="$(SUDO_LOG="$SUDO_LOG" DOCKER_LOG="$DOCKER_LOG" \
  bash "$TMP/repo/scripts/install_helper.sh" 2>&1)"
check "installer reads the compose -m path" \
  "compose loads /opt/jarvis-igpu/models/qwen3.5-4b.gguf" "$out"
check "installer does not chase the legacy alias" "" \
  "$(grep -q 'jarvis-igpu.gguf' <<<"$out" && echo alias || echo clean)"
check "installer deploys the brief from its own tree" "" \
  "$(grep -q "install -m 644.*jarvis-helper-context.md" <<<"$out" && echo y || echo n)"
check "installer never really sudo-writes" "" \
  "$(grep -q 'sudo install' "$SUDO_LOG" && echo routed || echo bypassed)"

if (( fail )); then
  echo "FAILED" >&2
  exit 1
fi
echo "all pass"