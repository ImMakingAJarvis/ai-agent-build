#!/usr/bin/env bash
# Proves bench_runtime.sh's collection and JSON shape with the 'fake' driver
# (no model; throwaway job store). Runs S1 and S3.
set -euo pipefail
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

export BENCH_PROM=http://127.0.0.1:9 # unreachable on purpose: gpu numbers must degrade to null
export BENCH_POLL=0.2 BENCH_CHAT_INTERVAL=1 BENCH_CHECK_TIMEOUT=5 # the slow-test fixture would take 60 s

for sc in S1 S3; do
  bash "$here/bench_runtime.sh" fake "$sc" "$tmp/$sc.json" >/dev/null
  python3 -I - "$tmp/$sc.json" "$sc" <<'EOF'
import json, sys
d = json.load(open(sys.argv[1]))
sc = sys.argv[2]
assert d["driver"] == "fake" and d["scenario"] == sc and d["fake"] is True
assert set(d["sampling"]) >= {"temperature", "seed", "model_file"}
r = d["run"]
assert r["jobs_total"] == 6 and isinstance(r["wall_s"], (int, float))
assert set(r["gpu"]) >= {"util_avg_pct", "vram_peak_mb", "idle_while_unfinished_s"}
assert set(r["tokens"]) >= {"prompt", "generated"}
assert len(d["jobs"]) == 6
for j in d["jobs"]:
    assert set(j) >= {"id", "status", "check_passed", "wall_s", "kwh"}, j
    assert j["status"] == "done", j          # marked done without a model
    assert j["check_passed"] is False, j     # nothing was fixed, so the check must fail
    assert isinstance(j["wall_s"], (int, float))
if sc == "S3":
    assert d["chat"], "S3 must record chat messages"
    assert all("reply_s" in c and "sent_offset_s" in c for c in d["chat"])
else:
    assert d["chat"] is None
EOF
done
# crush driver with a stub binary: runs in the job's workspace, one job at a time, S3 refused
cat >"$tmp/crush-stub" <<'STUB'
#!/usr/bin/env bash
[ "${1:-}" != --version ] || { echo "crush version stub"; exit 0; }
pwd >>"$STUB_LOG"
STUB
chmod +x "$tmp/crush-stub"
export STUB_LOG=$tmp/stub.log BENCH_CRUSH_BIN=$tmp/crush-stub BENCH_CRUSH_MODEL=strata/stub BENCH_ENGINE_URL=http://127.0.0.1:9 BENCH_ENGINE_KEY=x
bash "$here/bench_runtime.sh" crush S2 "$tmp/crush.json" >/dev/null
python3 -I - "$tmp/crush.json" "$STUB_LOG" <<'EOF'
import json, sys
d = json.load(open(sys.argv[1]))
assert d["driver"] == "crush" and d["harness"]["name"] == "crush" and d["harness"]["model"] == "strata/stub"
assert d["run"]["jobs_total"] == 6 and d["run"]["jobs_passed"] == 0 and d["run"]["contaminated_by"] is not None
assert all(j["status"] == "done" for j in d["jobs"])
assert len(open(sys.argv[2]).read().split()) == 6  # the stub ran once per job
EOF
! bash "$here/bench_runtime.sh" crush S3 "$tmp/crush3.json" >/dev/null 2>&1 || { echo "S3 must be refused for crush"; exit 1; }
echo "bench_runtime_test: ok"
