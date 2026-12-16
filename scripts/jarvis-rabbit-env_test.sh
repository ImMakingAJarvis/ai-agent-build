#!/usr/bin/env bash
# Tests for scripts/jarvis-rabbit-env. Run: bash scripts/jarvis-rabbit-env_test.sh
#
# Nothing here touches the real broker or the real secret store: every run gets
# a throwaway JARVIS_CONF, a throwaway JARVIS_SECRETS_DIR, and either a fake
# rabbitmqctl on PATH (native path) or a fake docker in front of it (the
# container path the box actually uses).
here="$(cd "$(dirname "$0")" && pwd)"
script="$here/jarvis-rabbit-env"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT

pass=0; failn=0
ok()  { echo "PASS $1"; pass=$((pass+1)); }
nok() { echo "FAIL $1"; failn=$((failn+1)); }

PW='T3st-Url_Safe.1~'

# --- fakes -------------------------------------------------------------------

# A stateful rabbitmqctl: appends every invocation to $argvlog, keeps the user
# list in $rmqtest_users so the idempotent path can be exercised.
mkdir -p "$tmp/bin"
cat > "$tmp/bin/rabbitmqctl" <<'FAKE'
#!/usr/bin/env bash
echo "ARGV: $*" >> "$argvlog"
case "$*" in
  *list_users*)    printf 'user\ttags\n'; [ -f "$rmqtest_users" ] && cat "$rmqtest_users"; exit 0 ;;
  # the real add_user takes only <username> [<password>] and dies with a
  # usage error echoing every arg (including the password) on extras
  add_user*)       [ "$#" -gt 3 ] && { printf 'Usage: rabbitmqctl add_user <username> [<password>] %s\n' "$*" >&2; exit 1; }
                   echo "$2" >> "$rmqtest_users"; exit 0 ;;
  set_user_tags*)  exit 0 ;;
  set_permissions*) exit 0 ;;
  *) echo "fake: unhandled: $*" >&2; exit 1 ;;
esac
FAKE
chmod +x "$tmp/bin/rabbitmqctl"

# A fake docker that logs the HOST-side argv (what `ps` shows on this box) and
# then runs the command as the container would, with rabbitmqctl reachable.
mkdir -p "$tmp/dockerbin"
cat > "$tmp/dockerbin/docker" <<'FAKE'
#!/usr/bin/env bash
printf 'HOST-ARGV:' >> "$argvlog"
for a in "$@"; do printf ' [%s]' "$a" >> "$argvlog"; done
printf '\n' >> "$argvlog"
shift
[ "$1" = "-i" ] && shift
shift
exec env PATH="$fakebin:$PATH" "$@"
FAKE
chmod +x "$tmp/dockerbin/docker"

# fresh — a clean conf dir, secret store, stand-in deploy tree and (empty)
# broker user list, so every test starts on a cold broker. Sets the globals
# run() reads. JARVIS_DEPLOY_TREE always points inside $tmp: the script must
# never touch the real /home/agent/deploy/ai-agent-build from a test.
conf=; secrets=; argvlog=; rmqtest_users=; tree=
fresh() {
	conf="$tmp/conf-$RANDOM"; secrets="$tmp/sec-$RANDOM"
	argvlog="$tmp/argv-$RANDOM.log"; tree="$tmp/tree-$RANDOM"
	mkdir -p "$conf" "$secrets" "$tree"
	rmqtest_users="$tmp/users.log"; rm -f "$rmqtest_users"; : > "$argvlog"
	printf '%s' "$PW" | JARVIS_SECRETS_DIR="$secrets" jarvis-secrets add rabbitmq-jarvis >/dev/null
}

# run — the script under test, on the container path (a fake docker) unless
# native=yes is set, which puts a fake rabbitmqctl on PATH instead.
run() {
	if [ "${native:-no}" = yes ]; then
		env PATH="$tmp/bin:$PATH" argvlog="$argvlog" rmqtest_users="$rmqtest_users" \
		    JARVIS_CONF="$conf" JARVIS_SECRETS_DIR="$secrets" JARVIS_DEPLOY_TREE="$tree" bash "$script"
	else
		env PATH="$tmp/dockerbin:$PATH" fakebin="$tmp/bin" argvlog="$argvlog" rmqtest_users="$rmqtest_users" \
		    JARVIS_CONF="$conf" JARVIS_SECRETS_DIR="$secrets" JARVIS_DEPLOY_TREE="$tree" bash "$script"
	fi
}

# --- tests ------------------------------------------------------------------

TestSyntaxAndExecutable() {
	bash -n "$script" || return 1
	[ -x "$script" ] || return 1
	grep -q 'set -euo pipefail' "$script" || return 1
	return 0
}

TestMissingSecretDiesAndWritesNothing() {
	fresh; rm -rf "$secrets"
	run >/dev/null 2>&1 && return 1
	[ -z "$(ls -A "$conf")" ] || return 1
	return 0
}

TestEmptySecretDies() {
	fresh; rm -rf "$secrets"; mkdir -p "$secrets"
	: | JARVIS_SECRETS_DIR="$secrets" jarvis-secrets add rabbitmq-jarvis >/dev/null 2>&1
	run >/dev/null 2>&1 && return 1
	return 0
}

TestUrlUnsafePasswordDiesAndWritesNothing() {
	fresh; rm -rf "$secrets"; mkdir -p "$secrets"
	printf 'bad@pw' | JARVIS_SECRETS_DIR="$secrets" jarvis-secrets add rabbitmq-jarvis >/dev/null
	run >/dev/null 2>&1 && return 1
	[ -z "$(ls -A "$conf")" ] || return 1
	return 0
}

TestColdBrokerCreatesUserWithDefinitionsPermissions() {
	fresh; run >/dev/null 2>&1 || return 1
	grep -q 'add_user jarvis' "$argvlog" || return 1
	# the regexes definitions.json's permissions block gave jarvis on /
	grep -qxF 'ARGV: set_permissions -p / jarvis .* .* .*' "$argvlog" || return 1
	# …and the administrator tag, set in a SEPARATE call: add_user takes only
	# <username> [<password>], and a tag passed as a 3rd arg makes the real
	# rabbitmqctl fail with a usage error that echoes the password (fixed
	# 2026-12-15 after a live failure on jarvis-rabbitmq).
	grep -qxF "ARGV: add_user jarvis $PW" "$argvlog" || return 1
	grep -qxF "ARGV: set_user_tags jarvis administrator" "$argvlog" || return 1
	grep -q 'already existed' <<<"$(run 2>&1)" || return 1
	return 0
}

TestEnvFilesAre0600WithTheRightHosts() {
	fresh; run >/dev/null 2>&1 || return 1
	[ "$(stat -c '%a' "$conf/rabbitmq.env")" = 600 ] || return 1
	[ "$(stat -c '%a' "$conf/rabbitmq-host.env")" = 600 ] || return 1
	grep -qx "RABBITMQ_URL=amqp://jarvis:$PW@rabbitmq:5672/" "$conf/rabbitmq.env" || return 1
	grep -qx "RABBITMQ_URL=amqp://jarvis:$PW@127.0.0.1:5672/" "$conf/rabbitmq-host.env" || return 1
	[ "$(wc -l < "$conf/rabbitmq.env")" = 1 ] || return 1
	return 0
}

TestRerunIsIdempotent() {
	fresh; run >/dev/null 2>&1 || return 1
	n1=$(grep -c 'add_user' "$argvlog")
	run >/dev/null 2>&1 || return 1
	[ "$(grep -c 'add_user' "$argvlog")" = "$n1" ] || return 1          # no second add_user
	[ "$(grep -c 'list_users' "$argvlog")" -gt 2 ] || return 1          # it did re-check
	run >/dev/null 2>&1 || return 1
	[ "$(grep -c 'add_user' "$argvlog")" = "$n1" ] || return 1          # still no second one
	[ "$(stat -c '%a' "$conf/rabbitmq.env")" = 600 ] || return 1        # and it rewrote them 0600
	[ "$(stat -c '%a' "$conf/rabbitmq-host.env")" = 600 ] || return 1
	return 0
}

# The password must never reach this box's process list. rabbitmqctl itself
# takes the password positionally, so it does appear in the *container-side*
# argv (an ARGV line here) — that is rabbitmqctl's interface, not ours; what
# matters is that no HOST-ARGV line carries it.
TestPasswordNeverInHostArgv() {
	fresh; run >/dev/null 2>&1 || return 1
	grep -q 'add_user' "$argvlog" || return 1                            # the create path ran
	grep '^HOST-ARGV:' "$argvlog" | grep -qF -- "$PW" && return 1
	# and no leftover temp file in the conf dir (the three outputs: the two
	# URL files and rabbitmq-pass.env)
	[ "$(ls -A "$conf" | wc -l)" = 3 ] || return 1
	return 0
}

# The compose interpolation variable: rabbitmq-pass.env in the conf dir, and
# a merged `.env` in the deploy tree (other keys preserved, one RABBITMQ_PASS
# line, both 0600). A missing deploy tree is not an error.
TestPassEnvFileAndDeployTreeEnv() {
	fresh; run >/dev/null 2>&1 || return 1
	[ "$(stat -c '%a' "$conf/rabbitmq-pass.env")" = 600 ] || return 1
	grep -qx "RABBITMQ_PASS=$PW" "$conf/rabbitmq-pass.env" || return 1
	[ "$(wc -l < "$conf/rabbitmq-pass.env")" = 1 ] || return 1
	[ "$(stat -c '%a' "$tree/.env")" = 600 ] || return 1
	grep -qx "RABBITMQ_PASS=$PW" "$tree/.env" || return 1
	# merge, not clobber: a pre-existing other key survives, and a second run
	# does not duplicate the RABBITMQ_PASS line
	printf 'SOME_LOCAL_VAR=keep-me\nRABBITMQ_PASS=old\n' > "$tree/.env"
	run >/dev/null 2>&1 || return 1
	grep -qx 'SOME_LOCAL_VAR=keep-me' "$tree/.env" || return 1
	[ "$(grep -c '^RABBITMQ_PASS=' "$tree/.env")" = 1 ] || return 1
	grep -qx "RABBITMQ_PASS=$PW" "$tree/.env" || return 1
	[ "$(stat -c '%a' "$tree/.env")" = 600 ] || return 1
	# and no leftover temp file in the tree
	[ "$(ls -A "$tree" | wc -l)" = 1 ] || return 1
	# a missing deploy tree is fine — the conf-dir files are still written
	tree="$tmp/tree-gone-$RANDOM"
	run >/dev/null 2>&1 || return 1
	[ "$(stat -c '%a' "$conf/rabbitmq-pass.env")" = 600 ] || return 1
	return 0
}

TestBrokerDownStillWritesFiles() {
	fresh
	mkdir -p "$tmp/deadbin"
	printf '#!/bin/sh\nexit 1\n' > "$tmp/deadbin/docker"; chmod +x "$tmp/deadbin/docker"
	env PATH="$tmp/deadbin:$PATH" JARVIS_CONF="$conf" JARVIS_SECRETS_DIR="$secrets" \
	    bash "$script" >/dev/null 2>&1 && return 1
	[ "$(stat -c '%a' "$conf/rabbitmq.env")" = 600 ] || return 1
	[ "$(stat -c '%a' "$conf/rabbitmq-host.env")" = 600 ] || return 1
	return 0
}

TestNativePathAlsoWorks() {
	fresh; native=yes run >/dev/null 2>&1 || return 1
	grep -q 'add_user jarvis' "$argvlog" || return 1
	[ "$(stat -c '%a' "$conf/rabbitmq-host.env")" = 600 ] || return 1
	return 0
}

for t in TestSyntaxAndExecutable \
         TestMissingSecretDiesAndWritesNothing \
         TestEmptySecretDies \
         TestUrlUnsafePasswordDiesAndWritesNothing \
         TestColdBrokerCreatesUserWithDefinitionsPermissions \
         TestEnvFilesAre0600WithTheRightHosts \
         TestPassEnvFileAndDeployTreeEnv \
         TestRerunIsIdempotent \
         TestPasswordNeverInHostArgv \
         TestBrokerDownStillWritesFiles \
         TestNativePathAlsoWorks; do
	if $t; then ok $t; else nok $t; fi
done
echo "$pass passed, $failn failed"
[ "$failn" = 0 ]