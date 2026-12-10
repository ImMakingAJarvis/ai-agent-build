#!/usr/bin/env bash
# Tests for check-mockups.sh. Run: bash scripts/check-mockups_test.sh
here="$(cd "$(dirname "$0")" && pwd)"
check="$here/check-mockups.sh"
real="$here/../docs/runtime/mockups"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
pass=0; failn=0
ok()  { echo "PASS $1"; pass=$((pass+1)); }
nok() { echo "FAIL $1"; failn=$((failn+1)); }
fresh() { rm -rf "$tmp/m"; cp -r "$real" "$tmp/m"; }

TestBothFilesExist() {
	fresh; bash "$check" "$tmp/m" >/dev/null 2>&1 || return 1
	rm "$tmp/m/waiting.html"; bash "$check" "$tmp/m" >/dev/null 2>&1 && return 1
	fresh; rm "$tmp/m/overview.html"; bash "$check" "$tmp/m" >/dev/null 2>&1 && return 1
	return 0
}
TestNoExternalUrlsOrScriptSrc() {
	fresh; echo '<link href="https://example.com/x.css">' >> "$tmp/m/overview.html"
	bash "$check" "$tmp/m" >/dev/null 2>&1 && return 1
	fresh; echo '<script src="a.js"></script>' >> "$tmp/m/waiting.html"
	bash "$check" "$tmp/m" >/dev/null 2>&1 && return 1
	return 0
}
TestOverviewHasFiveSections() {
	for id in slot waiting next models alerts; do
		fresh; sed -i "s/<section id=\"$id\"/<section id=\"x$id\"/" "$tmp/m/overview.html"
		bash "$check" "$tmp/m" >/dev/null 2>&1 && return 1
	done
	return 0
}
TestWaitingHasFiveReasonGroups() {
	for id in operation approval model child user; do
		fresh; sed -i "s/<section id=\"$id\"/<section id=\"x$id\"/" "$tmp/m/waiting.html"
		bash "$check" "$tmp/m" >/dev/null 2>&1 && return 1
	done
	return 0
}

for t in TestBothFilesExist TestNoExternalUrlsOrScriptSrc TestOverviewHasFiveSections TestWaitingHasFiveReasonGroups; do
	if $t; then ok $t; else nok $t; fi
done
echo "$pass passed, $failn failed"
[ "$failn" = 0 ]
