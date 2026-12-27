#!/usr/bin/env bash
# engine_cutover_mistral with docker, curl and friends faked: --adopt hands the
# running Mistral container to compose, --restore starts Qwen4 through compose,
# and neither touches the brain when compose cannot start the replacement.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
mkdir -p "$T/bin" "$T/stack"; echo key > "$T/key"
fails=0
check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; fails=$((fails+1)); fi; }

cat > "$T/bin/docker" <<'F'
#!/usr/bin/env bash
echo "docker $*" >> "$T/calls"
fam=$(cat "$T/fam"); owner=$(cat "$T/owner")
nano=ghcr.io/niko1221/strata:0.2.37-cuda13 qwen=ghcr.io/niko1221/strata:0.2.29-cuda13
case "$*" in
  compose*config*--images*) echo "$nano" ;;
  compose*qwen4.yml*config*) [[ -f "$T/broken" ]] && exit 1; echo '{"services":{"engine":{"environment":{"FAMILY":"qwen4-35b-a3b"}}}}' ;;
  compose*config*) [[ -f "$T/broken" ]] && exit 1; echo '{"services":{"engine":{"environment":{"FAMILY":"nemochonk"}}}}' ;;
  compose*qwen4.yml*up*) [[ -f "$T/noup" ]] && exit 1; echo qwen4-35b-a3b > "$T/fam"; echo engine > "$T/owner" ;;
  compose*up*) [[ -f "$T/noup" ]] && exit 1; echo nemochonk > "$T/fam"; echo engine > "$T/owner" ;;
  inspect*Labels*) echo "$owner" ;;
  inspect*Config.Image*) [[ $fam == nemochonk ]] && echo $nano || echo $qwen ;;
  inspect*Config.Env*) echo "FAMILY=$fam"; [[ $fam == nemochonk ]] && echo MODEL=Compact || echo MODEL=UD-IQ4_XS ;;
  "run --rm"*) echo 0.1.88-linux-x86_64-cuda-cuda13 ;;
esac
F
cat > "$T/bin/curl" <<'F'
#!/usr/bin/env bash
case "$*" in
  *http_code*) printf 200 ;;
  */v1/models*) [[ $(cat "$T/fam") == nemochonk ]] && echo '{"data":[{"id":"nemochonk-compact"}]}' || echo '{"data":[{"id":"qwen4-35b-a3b-ud-iq4_xs"}]}' ;;
  */v1/messages*) echo '{"content":[{"type":"text","text":"ok"}]}' ;;
esac
F
cat > "$T/bin/stat" <<'F'
#!/usr/bin/env bash
f="${@: -1}"; sed -n "s/^  \"$(basename "$f"):\([0-9]*\)\"$/\1/p" "$SCRIPT"
F
cat > "$T/bin/sudo" <<'F'
#!/usr/bin/env bash
# sudo -n systemctl start|stop jarvis-watchdog
[[ $1 == -n && $2 == systemctl ]] || exit 1
[[ $3 == start && -f "$T/nostart" ]] && exit 1
echo "$3" > "$T/watchdog"
F
cat > "$T/bin/jarvis-discord" <<'F'
#!/usr/bin/env bash
echo "$*" >> "$T/discord"
F
# Plain systemctl asks for a password: the script must not use it.
printf '#!/bin/sh\nexit 1\n' > "$T/bin/systemctl"
for c in ss nvidia-smi sleep; do printf '#!/bin/sh\nexit 0\n' > "$T/bin/$c"; done
printf '#!/bin/sh\necho "  window       none"; echo "  maintenance  no maintenance window"\n' > "$T/bin/jarvis-swap"
chmod +x "$T"/bin/*

# The packs live on the box: point the script's copy at empty stand-ins.
mkdir -p "$T/packs/tokenizer"
SCRIPT="$T/script"
sed "s|^PACKS=.*|PACKS=\"$T/packs\"|; s|avail_gb >= 40|avail_gb >= 0|" "$here/engine_cutover_mistral" > "$SCRIPT"
for f in Compact DMTP5 Vision; do : > "$T/packs/NemoChonk-Nano-95B-A7B-$f.strata"; done
for f in tekken.json tokenizer.json chat_template.jinja tokenizer_config.json; do : > "$T/packs/tokenizer/$f"; done

run() { # run FAMILY OWNER args...
  echo "$1" > "$T/fam"; echo "$2" > "$T/owner"; : > "$T/calls"; : > "$T/discord"; echo start > "$T/watchdog"; shift 2
  env -u JARVIS_JOB_ID T="$T" SCRIPT="$SCRIPT" PATH="$T/bin:$PATH" ENGINE_KEY_FILE="$T/key" \
    ENGINE_CUTOVER_LOG="$T/log" JARVIS_STACK_DIR="$T/stack" JARVIS_RABBIT_ENV="$T/none" \
    bash "$SCRIPT" "$@" > "$T/out" 2>&1
}
removed() { grep -q '^docker rm' "$T/calls"; }

run nemochonk "" --adopt; rc=$?
check "adopt succeeds" "[[ $rc == 0 ]]"
check "adopt removes the old container, then starts it with compose" "[[ \$(grep -nE '^docker rm|compose.* up ' '$T/calls' | sed 's/.*docker \([a-z]*\).*/\1/' | xargs) == 'rm compose' ]]"
check "adopt never uses a plain docker run -d" "! grep -q '^docker run -d' '$T/calls'"
check "adopt ends on Mistral, owned by compose" "[[ \$(cat '$T/fam')/\$(cat '$T/owner') == nemochonk/engine ]]"

check "adopt turns the watchdog back on" "[[ \$(cat '$T/watchdog') == start ]]"

touch "$T/nostart"
run nemochonk "" --adopt; rc=$?
check "a watchdog that stays off is reported" "[[ $rc == 0 && \$(cat '$T/watchdog') == stop ]] && grep -q 'watchdog is OFF' '$T/discord'"
rm "$T/nostart"

touch "$T/noup"
run nemochonk engine --restore; rc=$?
check "a failed restore still turns the watchdog back on" "[[ $rc == 1 && \$(cat '$T/watchdog') == start ]] && removed"
rm "$T/noup"

run nemochonk engine --adopt; rc=$?
check "adopt is a no-op when compose owns it" "[[ $rc == 0 ]] && ! removed"

touch "$T/broken"
run nemochonk "" --adopt; rc=$?
check "adopt leaves the brain up when compose is not ready" "[[ $rc == 1 ]] && ! removed"
run nemochonk engine --restore; rc=$?
check "restore leaves the brain up when compose is not ready" "[[ $rc == 1 ]] && ! removed"
rm "$T/broken"

run nemochonk engine --restore; rc=$?
check "restore ends on Qwen4, owned by compose" "[[ $rc == 0 && \$(cat '$T/fam')/\$(cat '$T/owner') == qwen4-35b-a3b/engine ]]"
run qwen4-35b-a3b engine --restore; rc=$?
check "restore is a no-op on Qwen4" "[[ $rc == 0 ]] && ! removed"
run qwen4-35b-a3b engine --adopt; rc=$?
check "adopt leaves a compose-owned Qwen4 brain alone" "[[ $rc == 0 ]] && ! removed"
run qwen4-35b-a3b "" job-1; rc=$?
check "the full swap still goes Qwen4 -> Mistral" "[[ $rc == 0 && \$(cat '$T/fam')/\$(cat '$T/owner') == nemochonk/engine ]]"

(( fails == 0 )) || { cat "$T/out"; exit 1; }
