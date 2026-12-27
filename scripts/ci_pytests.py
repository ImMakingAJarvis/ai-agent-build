#!/usr/bin/env python3
"""Run the repo's Python test files on a bare CI runner.

The repo carries ~60 Python files (services, CLIs, benchmarks) and 20 test
files, and until 2026-12-22 nothing in CI ran any of them: go-ci.yml gates
the Go module and reel-ci.yml gates reel/**, so a Python change merged on
"the tests passed locally" or not at all. See the evidence in
.github/workflows/python-ci.yml.

Not every test can run on a fresh ubuntu-latest runner. There is no
requirements.txt and no venv in this repo, so a test that imports numpy,
httpx, fastapi, edge_tts or aiohttp dies at import with ModuleNotFoundError.
Rather than maintain a hand-curated "these need deps" list — which rots the
day someone adds an import, and rots *silent* (the test stops running and
nobody notices) — this runner discovers the test files, runs each one, and
classifies the outcome:

  pass    exit 0
  skip    the run died on ModuleNotFoundError for a module that is NOT part
          of the repo (a third-party dep the runner does not have)
  FAIL    anything else — a real assertion failure, a crash, a timeout, or a
          missing *local* module (that one is our bug, not a missing dep)

Only FAIL makes the exit code non-zero, so the gate is green on a bare
runner while still running the suites that need no third-party deps for
real (9 of 20 passed on a bare python:3.12 container, verified
2026-12-22). Skips are printed in full so a run reports what it did
*not* cover.

Usage: python3 scripts/ci_pytests.py [--verbose]
"""

import os
import subprocess
import sys

# Test files are discovered from the git index so the gate covers exactly
# what is committed, not scratch files left in a working tree.
TEST_PATTERNS = ("test_",)
TEST_SUFFIXES = ("_test.py",)
PER_TEST_TIMEOUT = 180  # seconds; a hung test should fail the gate, not stall it


def discover(repo_root):
    """Return the tracked test files, sorted, as paths relative to repo_root."""
    out = subprocess.run(
        ["git", "ls-files", "*.py"],
        cwd=repo_root, capture_output=True, text=True, check=True,
    ).stdout.splitlines()
    found = []
    for rel in out:
        base = os.path.basename(rel)
        if base.startswith(TEST_PATTERNS) or base.endswith(TEST_SUFFIXES):
            found.append(rel)
    return sorted(found)


def missing_module(stderr):
    """Return the module named by a ModuleNotFoundError, or None."""
    marker = "ModuleNotFoundError: No module named '"
    for line in stderr.splitlines():
        line = line.strip()
        if line.startswith(marker):
            name = line[len(marker):]
            if name.endswith("'"):
                return name[: -1]
    return None


def is_local(repo_root, test_rel, name):
    """True when `name` is a module that should live next to the test.

    A missing local module is a real failure: the test file and the module it
    imports are both in the repo, so this is a rename or a deleted file, not a
    dependency the runner happens to lack.
    """
    top = name.split(".")[0]
    test_dir = os.path.dirname(os.path.join(repo_root, test_rel))
    for start in (test_dir, repo_root):
        if os.path.isfile(os.path.join(start, top + ".py")):
            return True
        if os.path.isdir(os.path.join(start, top)):
            return True
    return False


def main():
    verbose = "--verbose" in sys.argv
    repo_root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

    tests = discover(repo_root)
    if not tests:
        print("ci_pytests: no test files discovered — refusing to report green")
        return 1

    passed, skipped, failed = [], [], []
    for rel in tests:
        try:
            proc = subprocess.run(
                [sys.executable, rel],
                cwd=repo_root, capture_output=True, text=True,
                timeout=PER_TEST_TIMEOUT,
            )
        except subprocess.TimeoutExpired:
            failed.append((rel, f"timed out after {PER_TEST_TIMEOUT}s"))
            print(f"FAIL {rel} (timed out after {PER_TEST_TIMEOUT}s)")
            continue

        if proc.returncode == 0:
            passed.append(rel)
            print(f"pass {rel}")
            if verbose and proc.stdout:
                print(proc.stdout)
            continue

        mod = missing_module(proc.stderr)
        if mod and not is_local(repo_root, rel, mod):
            skipped.append((rel, mod))
            print(f"skip {rel} (missing third-party dep: {mod})")
            continue

        reason = mod and f"missing local module: {mod}" or f"exit {proc.returncode}"
        failed.append((rel, reason))
        print(f"FAIL {rel} ({reason})")
        tail = (proc.stderr or proc.stdout).strip().splitlines()[-15:]
        for line in tail:
            print(f"     | {line}")

    print()
    print(f"ci_pytests: {len(passed)} passed, {len(skipped)} skipped "
          f"(missing deps), {len(failed)} failed  [of {len(tests)} files]")
    for rel, mod in skipped:
        print(f"  skipped: {rel} — needs {mod}")
    if failed:
        print("FAILURES:")
        for rel, reason in failed:
            print(f"  {rel}: {reason}")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())