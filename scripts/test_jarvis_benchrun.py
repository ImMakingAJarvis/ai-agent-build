"""jarvis-benchrun against a fake jarvis-swap: no GPU, no brain."""
import contextlib
import importlib.machinery
import importlib.util
import io
import json
import os
import tempfile
import unittest
from pathlib import Path

FAKE_SWAP = """#!/usr/bin/env bash
echo "$1" >> "$FAKE_LOG"
if [ "$1" = out ]; then echo '{"for":["gpu-bench"]}' > "$SWAP_WINDOW_STATE"; fi
if [ "$1" = in ]; then rm -f "$SWAP_WINDOW_STATE"; fi
"""
FAKE_DISCORD = """#!/usr/bin/env bash
echo "$*" >> "$DISCORD_LOG"
"""

def metrics_run(label, checks):
    """Shell that writes the metrics `headline` picks out of $RUN_DIR, under
    the label prefix bench-lib.sh uses, plus a metric it should ignore."""
    lines = [f"{label}.coding.checks_passed", f"{label}.read", f"{label}.write"]
    out = []
    for name in lines:
        value = checks if name.endswith("checks_passed") else 101.5
        out.append(json.dumps({"name": name, "value": value, "unit": "u"}))
    out.append(json.dumps({"name": f"{label}.ttft", "value": 1.25, "unit": "s"}))
    body = "; ".join(f"echo '{line}'" for line in out)
    return "{ " + body + "; } > \"$RUN_DIR/metrics.jsonl\""


class BenchrunTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        (root / "bin").mkdir()
        (root / "repo/bench/recipes").mkdir(parents=True)
        for name, body in (("jarvis-swap", FAKE_SWAP), ("jarvis-discord", FAKE_DISCORD)):
            (root / "bin" / name).write_text(body)
            (root / "bin" / name).chmod(0o755)
        self.root, self.log = root, root / "swap.calls"
        self.dlog = root / "discord.calls"
        old = dict(os.environ)
        self.addCleanup(lambda: (os.environ.clear(), os.environ.update(old)))
        os.environ.update(
            PATH=f"{root / 'bin'}:{old['PATH']}", FAKE_LOG=str(self.log),
            BENCHRUN_DATA=str(root / "data"), BENCHRUN_REPO=str(root / "repo"),
            BENCHRUN_HOLD_FILE=str(root / "hold"), BENCHRUN_POLL_S="0.1",
            DISCORD_LOG=str(self.dlog),
            SWAP_WINDOW_STATE=str(root / "window.json"))
        path = str(Path(__file__).with_name("jarvis-benchrun"))
        loader = importlib.machinery.SourceFileLoader("benchrun", path)
        spec = importlib.util.spec_from_loader("benchrun", loader)
        self.b = importlib.util.module_from_spec(spec)
        loader.exec_module(self.b)

    def recipe(self, name, script, **extra):
        r = {"cmd": ["sh", "-c", script], **extra}
        (self.root / "repo/bench/recipes" / f"{name}.json").write_text(json.dumps(r))

    def calls(self):
        return self.log.read_text().split() if self.log.exists() else []

    def runs(self):
        db = self.b.connect()
        return [dict(r) for r in db.execute("SELECT * FROM runs ORDER BY id")]

    def test_one_window_for_all_runs_and_numbers_stored(self):
        self.recipe("a", 'echo \'{"name":"write","value":5,"unit":"tok/s"}\' > "$RUN_DIR/metrics.jsonl"')
        self.recipe("bad", "exit 3")
        self.b.main(["submit", "a", "bad"])
        self.b.main(["serve", "--once"])
        self.assertEqual(self.calls(), ["out", "in"])
        self.assertEqual([r["status"] for r in self.runs()], ["done", "failed"])
        value = self.b.connect().execute("SELECT value FROM metrics").fetchone()[0]
        self.assertEqual(value, 5)
        self.assertFalse((self.root / "hold").exists())

    def test_recipes_cannot_shrink_the_context(self):
        self.recipe("a", 'test "$CONTEXTS" = "131072 262144"', env={"CONTEXTS": "32768"})
        self.b.main(["submit", "a"])
        self.b.main(["serve", "--once"])
        self.assertEqual(self.runs()[0]["status"], "done")

    def test_failed_preflight_leaves_the_brain_alone(self):
        self.recipe("a", "true", preflight=["false"])
        self.b.main(["submit", "a"])
        self.b.main(["serve", "--once"])
        self.assertEqual(self.calls(), [])
        self.assertEqual(self.runs()[0]["status"], "failed")

    def test_someone_elses_window_is_left_alone(self):
        self.recipe("a", "true")
        (self.root / "window.json").write_text('{"for":["game"]}')
        self.b.main(["submit", "a"])
        self.b.main(["serve", "--once"])
        self.assertEqual(self.calls(), [])
        self.assertEqual(self.runs()[0]["status"], "queued")

    def test_preempted_run_is_requeued_and_window_not_closed(self):
        self.recipe("a", 'echo \'{"for":["game"]}\' > "$SWAP_WINDOW_STATE"; sleep 30')
        self.b.main(["submit", "a"])
        self.b.main(["serve", "--once"])
        self.assertEqual(self.calls(), ["out"])
        self.assertEqual(self.runs()[0]["status"], "queued")

    def test_timeout(self):
        self.recipe("a", "sleep 30", timeout_minutes=0.01)
        self.b.main(["submit", "a"])
        self.b.main(["serve", "--once"])
        self.assertIn("timed out", self.runs()[0]["error"])
        self.assertEqual(self.calls(), ["out", "in"])

    def test_restart_mid_run_brings_the_brain_back(self):
        self.recipe("a", "true")
        self.b.main(["submit", "a"])
        self.b.connect().execute("UPDATE runs SET status='running'")
        (self.root / "window.json").write_text('{"for":["gpu-bench"]}')
        self.b.main(["serve", "--once"])
        self.assertEqual(self.calls(), ["in"])
        self.assertEqual(self.runs()[0]["status"], "failed")

    def test_result_json_written_on_finish(self):
        self.recipe("a", 'echo \'{"name":"write","value":5,"unit":"tok/s"}\' > "$RUN_DIR/metrics.jsonl"')
        self.recipe("bad", "exit 3")
        self.b.main(["submit", "a", "bad"])
        self.b.main(["serve", "--once"])
        runs = self.root / "data" / "runs"
        done = json.loads((runs / "00001-a" / "result.json").read_text())
        failed = json.loads((runs / "00002-bad" / "result.json").read_text())
        self.assertEqual(done["id"], 1)
        self.assertEqual(done["recipe"], "a")
        self.assertEqual(done["status"], "done")
        self.assertEqual(done["error"], "")
        self.assertEqual(done["metrics"], [{"name": "write", "value": 5, "unit": "tok/s"}])
        # finished_at is RFC3339 with an offset.
        self.assertRegex(done["finished_at"],
                         r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}([+-]\d{2}:\d{2}|Z)$")
        self.assertEqual(failed["status"], "failed")
        self.assertIn("exit 3", failed["error"])
        self.assertEqual(failed["metrics"], [])
        # The dashboard reads only result.json; the temp file must be gone.
        self.assertFalse((runs / "00001-a" / "result.json.tmp").exists())

    def test_dashboard_view_stays_live_during_a_window(self):
        """While a run is in flight queue.json is refreshed and says running,
        a cancel for a queued run takes effect, and a submit waits."""
        data = self.root / "data"
        # Run a waits for the cancel of b to reach queue.json, so a snapshot
        # that is not refreshed mid-window fails the run.
        self.recipe("a", f"""
            mkdir -p {data}/requests
            echo '{{"action":"submit","recipes":["c"]}}' > {data}/requests/1.json
            echo '{{"action":"cancel","id":2}}' > {data}/requests/2.json
            for i in $(seq 100); do
              if grep -q cancelled {data}/queue.json && grep -q running {data}/queue.json
              then test -f {data}/requests/1.json; exit $?; fi
              sleep 0.1
            done
            exit 9""")
        self.recipe("b", "true")
        self.recipe("c", "true")
        self.b.main(["submit", "a", "b"])
        self.b.main(["serve", "--once"])
        self.assertEqual([(r["recipe"], r["status"], r["error"]) for r in self.runs()],
                         [("a", "done", None), ("b", "cancelled", None)])
        self.assertEqual(self.calls(), ["out", "in"])
    def test_done_line_carries_the_coding_score_and_throughput(self):
        self.recipe("a", metrics_run("strata", 42))
        self.recipe("nope", "exit 1")
        self.b.main(["submit", "a", "nope"])
        self.b.main(["serve", "--once"])
        sent = self.dlog.read_text().splitlines()
        done = [line for line in sent if ": done" in line][0]
        for want in ("strata.coding.checks_passed=42", "strata.read=101.5",
                     "strata.write=101.5"):
            self.assertIn(want, done)
        self.assertNotIn("ttft", done)          # not a headline metric
        self.assertNotIn("coding.checks_passed",
                         [line for line in sent if "nope" in line][0])  # a failed run has none

    def test_compare_prints_one_table_with_dash_for_missing(self):
        self.recipe("a", metrics_run("strata", 42))
        self.recipe("b", "echo '{\"name\":\"b.read\",\"value\":88,\"unit\":\"tok/s\"}' "
                         "> \"$RUN_DIR/metrics.jsonl\"")
        self.b.main(["submit", "a", "b"])
        self.b.main(["serve", "--once"])
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.b.main(["compare"])
        rows = {line.split()[0]: line.split() for line in out.getvalue().splitlines()[1:]}
        self.assertEqual(sorted(rows), ["b.read", "strata.coding.checks_passed",
                                        "strata.read", "strata.write"])
        cols = out.getvalue().splitlines()
        self.assertEqual(cols[0].split(), ["metric", "a", "b"])
        self.assertEqual(rows["b.read"][1:], ["-", "88"])
        self.assertEqual(rows["strata.read"][1:], ["101.5", "-"])
        # one column, in the order asked for
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.b.main(["compare", "b", "a"])
        self.assertEqual(out.getvalue().splitlines()[0].split(), ["metric", "b", "a"])

    def test_compare_without_a_done_run_says_so(self):
        self.recipe("a", "exit 1")
        self.b.main(["submit", "a"])
        self.b.main(["serve", "--once"])
        self.assertEqual(self.runs()[0]["status"], "failed")
        with self.assertRaises(SystemExit):
            self.b.main(["compare"])

    def test_unknown_recipe_queues_nothing(self):
        self.recipe("a", "true")
        with self.assertRaises(SystemExit):
            self.b.main(["submit", "a", "nope"])
        self.assertEqual(self.runs(), [])


if __name__ == "__main__":
    unittest.main()
