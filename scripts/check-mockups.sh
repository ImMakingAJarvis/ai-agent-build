#!/usr/bin/env bash
# check-mockups.sh — structural check of the runtime page mock-ups.
# Usage: check-mockups.sh [mockup-dir]   (default docs/runtime/mockups)
set -u
dir="${1:-$(dirname "$0")/../docs/runtime/mockups}"
fail=0
bad() { echo "FAIL: $*" >&2; fail=1; }

pages="overview.html waiting.html connections.html plugins.html task.html models.html config.html secrets.html history.html login.html chat.html"

for f in $pages mock.css; do
	[ -f "$dir/$f" ] || bad "missing $f"
done
[ "$fail" = 0 ] || exit 1

# No external URL and no script src in any mock-up file.
files=()
for f in $pages; do files+=("$dir/$f"); done
files+=("$dir/mock.css")
if grep -nEi 'https?://|//[a-z0-9.-]+\.[a-z]{2,}/|<script[^>]*src=|<script' "${files[@]}"; then
	bad "external URL or script found"
fi

# Required sections per page, and every page carries a <time datetime=...>.
check_page() {
	f="$1"; shift
	for id in "$@"; do
		grep -q "<section id=\"$id\"" "$dir/$f" || bad "$f lacks section $id"
	done
	grep -q '<time datetime=' "$dir/$f" || bad "$f has no <time datetime>"
}
check_page overview.html slot waiting next models alerts
check_page waiting.html operation approval model child user
check_page connections.html topology edges
check_page plugins.html plugins
check_page task.html job conversation ops approvals
check_page models.html models warm memory
check_page config.html config
check_page secrets.html secrets add
check_page history.html history
check_page login.html login
check_page chat.html messages tasks input

[ "$fail" = 0 ] && echo "mockups ok"
exit "$fail"