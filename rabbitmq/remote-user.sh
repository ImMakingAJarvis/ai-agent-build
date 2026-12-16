#!/usr/bin/env bash
# rabbitmq/remote-user.sh — provision one least-privilege RabbitMQ user
# for a remote capworker node (EVB-37, plan §3.9).
#
# Usage (two modes; the first argument is the identity in both):
#
#   REMOTE_USER_PASSWORD=... rabbitmq/remote-user.sh <node> <cap1> [cap2 ...]
#       Capability mode (the original interface): creates the user
#       remote-<node> with the grants derived from the capability names.
#
#   REMOTE_USER_PASSWORD=... rabbitmq/remote-user.sh <username> \
#       <configure-regex> <write-regex> <read-regex>
#       Regex mode: creates the user <username> exactly as named and
#       applies the three permission regexes verbatim (configure, write,
#       read — the order rabbitmqctl set_permissions takes). The caller
#       owns the least-privilege decision; nothing is derived or
#       escaped. All three regexes must be given together.
#
# The mode is detected from the arguments: a capability name is a word
# of [a-z0-9.-] and never contains regex metacharacters, so any argument
# containing one selects regex mode. One or two regex-looking arguments
# are an error (all three are required).
#
# <cap> is a capability name: a single word (echo) or a dotted path
# (image.generate) — the same names every submitter validates.
#
# <node> is the node's id: the user is remote-<node> and the worker's
# location/device becomes remote:<node> — it must match the node's
# capworker-remote.yaml `node:` field.
#
# Password: REMOTE_USER_PASSWORD (environment). It is piped to
# rabbitmqctl on stdin — never passed as an argument value, never
# generated, never printed. A new user requires it; for an existing
# user it rotates the password when set and leaves it untouched when
# unset (a re-run without the variable must not lock the node out).
# The script never deletes users.
#
# Idempotent: set_permissions is always applied, so re-running converges
# on the supplied (capability mode) or derived regexes.
#
# The capability-mode user gets what the remote capworker's declaration
# and publish paths require, and nothing beyond it:
#   configure  tasks, events, jarvis.dlx, dead, cap.<its caps>, flow.*
#              (the worker re-declares the shared topology at every
#              start — the exchanges, the dead queue, its own cap queue
#              — and re-declares the reply queue before publishing a
#              Result)
#   write      amq.default — the Result reply publishes through the
#              default exchange (routing key = the flow queue's name),
#              and basic.publish on it checks write on the default
#              exchange itself, not just on the queue;
#              tasks — the retry republish rides it (routing key
#              <capqueue>.default), so this also reaches any other
#              routing key on it: the remote node is trusted
#              infrastructure, not an untrusted client, and it is the
#              price of the shared publish path;
#              events (heartbeats); dead (the shared
#              declaration re-binds dead -> jarvis.dlx on every worker
#              start, and RabbitMQ counts a queue-to-exchange bind as a
#              write on the queue — the worker still cannot read or
#              consume dead, only re-declare the binding);
#              jarvis.dlx (declaring a cap queue with
#              x-dead-letter-exchange needs write on the DLX);
#              flow.* (the reply path re-declares and re-binds the
#              reply queue before publishing the Result);
#              cap.<its caps> (binding its own queues to tasks)
#   read       cap.<its caps> (its own work queues), flow.* (declaring
#              a queue that does not exist yet — the reply path
#              re-declares a missing reply queue so an early Result is
#              held on the broker — checks read on the queue, and the
#              consequence is that it can consume flow queues too:
#              trusted infrastructure), tasks and jarvis.dlx (binding a
#              queue to an exchange needs read on the exchange)
# Deliberately NOT granted: read/consume on dead (the dead-letter
# evidence stays on the box), any admin tag.
#
# TLS: this script only manages the user. Off-LAN links need the broker's
# ssl listener on 5671 (rabbitmq.conf: listeners.ssl.tcp = 5671 + certs) and
# the node config switched to amqps:// with tls.ca_file pointing at the CA
# both nodes share. Inside the LAN, plain amqp:// on 5672 stays fine.

set -euo pipefail

die() { echo "$@" >&2; exit 2; }

[ $# -ge 2 ] || die "usage: remote-user.sh <node> <cap1> [cap2 ...]
       remote-user.sh <username> <configure-regex> <write-regex> <read-regex>"

ID=$1
shift

# A permission regex contains at least one character outside the
# capability-name alphabet [a-z0-9.-]; a capability name never does.
# That is what separates the two modes.
looks_like_regex() {
  case $1 in
    *[!a-z0-9.-]*) return 0 ;;
    *) return 1 ;;
  esac
}

ANY_RE=no
for a in "$@"; do
  if looks_like_regex "$a"; then ANY_RE=yes; fi
done

if [ "$ANY_RE" = yes ]; then
  [ $# -eq 3 ] || die "permission-regex mode takes exactly three regexes (configure write read), got $#"
  MODE=regex
else
  MODE=cap
fi

VHOST=/

# rabbitmqctl: natively when installed, otherwise the jarvis-rabbitmq
# container (this box's broker). -i so the password can be piped on
# stdin into add_user / change_password.
if command -v rabbitmqctl >/dev/null 2>&1; then
  rmq() { rabbitmqctl "$@"; }
else
  rmq() { docker exec -i jarvis-rabbitmq rabbitmqctl "$@"; }
fi

if [ "$MODE" = regex ]; then
  USER=$ID
  RE_CONFIGURE=$1
  RE_WRITE=$2
  RE_READ=$3
  case $USER in
    '' | *[[:space:]]*) die "username must be non-empty and contain no whitespace: $USER" ;;
  esac
else
  NODE=$ID
  case $NODE in
    *[!a-z0-9-]* | '') die "node id must match [a-z0-9-]+: $NODE" ;;
  esac
  for c in "$@"; do
    case $c in
      # a dotted path of lowercase alphanumeric segments (echo, image.generate)
      *[!a-z0-9.-]* | '' | .* | *. | *..*)
        die "capability must be a dotted path of lowercase alphanumeric segments (echo, image.generate): $c"
        ;;
    esac
  done

  USER=remote-${NODE}
  # capability alternation: echo|transcribe (dots escaped — they would
  # otherwise be regex wildcards in the permission patterns)
  caps_alt=""
  for c in "$@"; do
    if [ -n "$caps_alt" ]; then
      caps_alt+="|"
    fi
    caps_alt+=${c//./\\.}
  done

  RE_CONFIGURE="^(tasks|events|jarvis\.dlx|dead|flow\..+|cap\.(${caps_alt}))\$"
  RE_WRITE="^(amq\.default|tasks|events|dead|jarvis\.dlx|flow\..+|cap\.(${caps_alt}))\$"
  RE_READ="^(cap\.(${caps_alt})|flow\..+|tasks|jarvis\.dlx)\$"
fi

PASSWORD=${REMOTE_USER_PASSWORD:-}

users_json=$(rmq list_users -p "$VHOST" --formatter json)
EXISTS=no
case $users_json in
  *'"'$USER'"'*) EXISTS=yes ;;
esac

if [ "$EXISTS" = yes ]; then
  # Rotate only when a password was supplied; without one the existing
  # password stays and the run still converges the permissions.
  if [ -n "$PASSWORD" ]; then
    printf '%s\n' "$PASSWORD" | rmq change_password "$USER" >/dev/null
  fi
else
  [ -n "$PASSWORD" ] || die "REMOTE_USER_PASSWORD must be set to create $USER (the script never generates or prints secrets)"
  printf '%s\n' "$PASSWORD" | rmq add_user "$USER" >/dev/null
fi

# rabbitmqctl set_permissions takes CONF, WRITE, READ (in that order).
rmq set_permissions -p "$VHOST" "$USER" "$RE_CONFIGURE" "$RE_WRITE" "$RE_READ" >/dev/null

# Print the identity and the grants — never the password.
echo "user      $USER"
echo "vhost     $VHOST"
echo "configure $RE_CONFIGURE"
echo "write     $RE_WRITE"
echo "read      $RE_READ"