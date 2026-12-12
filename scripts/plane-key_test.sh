#!/usr/bin/env bash
# plane-key_test.sh — table test for scripts/plane-key.
# Run: bash scripts/plane-key_test.sh   (exit 0 = all pass)
#
# Hermetic: no network, no real key file. The --check cases run against a
# local fake Plane that 401s any X-Api-Key that is not exactly the trimmed
# key — so a raw-contents read (blanks + key) fails the test.
set -u
sk="$(cd "$(dirname "$0")" && pwd)/plane-key"
fail=0

TMP="$(mktemp -d)"
SRV_PID=""
cleanup() {
  [[ -n "$SRV_PID" ]] && kill "$SRV_PID" 2>/dev/null
  rm -rf "$TMP"
}
trap cleanup EXIT

run() { # run <file> — capture $GOT / $RC for print mode
  GOT="$(bash "$sk" "$1" 2>"$TMP/stderr")"; RC=$?
}

expect_print() { # expect_print <want> <file> <desc>
  run "$2"
  if [[ "$GOT" != "$1" || "$RC" != "0" ]]; then
    echo "FAIL (want rc=0 out='$1', got rc=$RC out='$GOT')  $3"
    fail=1
  else
    echo "ok  $3"
  fi
}

expect_rc() { # expect_rc <want-rc> <file> <desc>
  run "$2"
  if [[ "$RC" != "$1" ]]; then
    echo "FAIL (want rc=$1, got rc=$RC out='$GOT')  $3"
    fail=1
  else
    echo "ok  $3"
  fi
}

KEY="plane_api_testkey_testkey_testkey_testkey0"   # 42 chars, like a real one

# --- extraction cases --------------------------------------------------------
f="$TMP/blanks"
printf '\n\n\n\n\n%s\n' "$KEY" > "$f"
expect_print "$KEY" "$f" "5 leading blank lines + key"

f="$TMP/trailing"
printf '\n\n\n\n\n%s  \r\n' "$KEY" > "$f"
expect_print "$KEY" "$f" "trailing spaces + CR trimmed"

f="$TMP/tail-blanks"
printf '\n\n\n\n\n%s\n\n\n' "$KEY" > "$f"
expect_print "$KEY" "$f" "blank lines after the key"

f="$TMP/no-final-newline"
printf '\n\n\n\n\n%s' "$KEY" > "$f"
expect_print "$KEY" "$f" "key without final newline"

f="$TMP/multi"
printf 'first-line\nsecond-line\n' > "$f"
expect_print "second-line" "$f" "last non-empty line wins"

f="$TMP/empty"
: > "$f"
expect_rc 1 "$f" "empty file exits 1"

f="$TMP/only-blanks"
printf '\n\n   \n' > "$f"
expect_rc 1 "$f" "only-blank-lines file exits 1"

expect_rc 2 "$TMP/does-not-exist" "missing file exits 2"

# --- --check against a fake Plane -------------------------------------------
cat > "$TMP/server.py" <<'PY'
import http.server
import json
import sys

key = sys.argv[1]

class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        ok = (self.path == "/api/v1/users/me/"
              and self.headers.get("X-Api-Key") == key)
        if ok:
            body = json.dumps({"email": "plane-test@example.com"}).encode()
            code = 200
        else:
            body = b'{"detail":"invalid api key"}'
            code = 401
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass

srv = http.server.HTTPServer(("127.0.0.1", 0), H)
print(srv.server_address[1], flush=True)
srv.serve_forever()
PY

python3 "$TMP/server.py" "$KEY" >"$TMP/port" 2>"$TMP/srv.log" &
SRV_PID=$!
for _ in $(seq 1 50); do
  [[ -s "$TMP/port" ]] && break
  sleep 0.1
done
port="$(cat "$TMP/port" 2>/dev/null || true)"
if [[ -z "$port" ]]; then
  echo "FAIL fake Plane did not start: $(cat "$TMP/srv.log" 2>/dev/null)"
  exit 1
fi

f="$TMP/blanks"
GOT="$(PLANE_URL="http://127.0.0.1:$port" PLANE_ENV_FILE="$TMP/no-env" \
  bash "$sk" --check "$f" 2>&1)"; RC=$?
if [[ "$RC" != "0" || "$GOT" != "OK 200 (as plane-test@example.com)" ]]; then
  echo "FAIL --check (want rc=0 out='OK 200 (as plane-test@example.com)', got rc=$RC out='$GOT')"
  fail=1
else
  echo "ok  --check 200 against fake Plane (trimmed key accepted, raw contents would 401)"
fi

GOT="$(PLANE_URL="http://127.0.0.1:$port" PLANE_ENV_FILE="$TMP/no-env" \
  bash "$sk" --check "$TMP/empty" 2>&1)"; RC=$?
if [[ "$RC" != "1" ]]; then
  echo "FAIL --check on empty key file (want rc=1, got rc=$RC out='$GOT')"
  fail=1
else
  echo "ok  --check on empty key file exits 1"
fi

kill "$SRV_PID" 2>/dev/null
SRV_PID=""

# --- --check with no PLANE_URL anywhere --------------------------------------
GOT="$(PLANE_URL= PLANE_ENV_FILE="$TMP/no-env" bash "$sk" --check "$f" 2>&1)"; RC=$?
if [[ "$RC" != "3" ]]; then
  echo "FAIL --check without PLANE_URL (want rc=3, got rc=$RC out='$GOT')"
  fail=1
else
  echo "ok  --check without PLANE_URL exits 3"
fi

if [[ "$fail" == "0" ]]; then
  echo "plane-key_test: all pass"
else
  echo "plane-key_test: FAILURES"
fi
exit "$fail"
