#!/usr/bin/env bash
# check-mockups.sh — structural check of the runtime page mock-ups.
# Usage: check-mockups.sh [mockup-dir]   (default docs/runtime/mockups)
set -u
dir="${1:-$(dirname "$0")/../docs/runtime/mockups}"
fail=0
bad() { echo "FAIL: $*" >&2; fail=1; }

for f in overview.html waiting.html mock.css; do
	[ -f "$dir/$f" ] || bad "missing $f"
done
[ "$fail" = 0 ] || exit 1

# No external URL and no script src in any mock-up file.
if grep -nEi 'https?://|//[a-z0-9.-]+\.[a-z]{2,}/|<script[^>]*src=|<script' "$dir"/overview.html "$dir"/waiting.html "$dir"/mock.css; then
	bad "external URL or script found"
fi

for id in slot waiting next models alerts; do
	grep -q "<section id=\"$id\"" "$dir/overview.html" || bad "overview.html lacks section $id"
done
for id in operation approval model child user; do
	grep -q "<section id=\"$id\"" "$dir/waiting.html" || bad "waiting.html lacks reason group $id"
done
grep -q '<time datetime=' "$dir/overview.html" || bad "overview.html has no <time datetime>"
grep -q '<time datetime=' "$dir/waiting.html" || bad "waiting.html has no <time datetime>"

[ "$fail" = 0 ] && echo "mockups ok"
exit "$fail"
