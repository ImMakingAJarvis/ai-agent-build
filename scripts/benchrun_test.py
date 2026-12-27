"""Tests for benchrun spool ingestion and snapshots."""
import importlib.machinery
import importlib.util
import json
import os
import tempfile
import time
import unittest
from pathlib import Path


class SpoolAndSnapshotsTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        (root / "bin").mkdir()
        (root / "repo/bench/recipes").mkdir(parents=True)

        # Fake scripts
        for name in ("jarvis-swap", "jarvis-discord"):
            (root / "bin" / name).write_text("#!/bin/sh\n")
            (root / "bin" / name).chmod(0o755)

        self.root, self.log = root, root / "swap.calls"
        old = dict(os.environ)
        self.addCleanup(lambda: (os.environ.clear(), os.environ.update(old)))

        os.environ.update(
            PATH=f"{root / 'bin'}:{old['PATH']}",
            FAKE_LOG=str(self.log),
            BENCHRUN_DATA=str(root / "data"),
            BENCHRUN_REPO=str(root / "repo"),
            BENCHRUN_HOLD_FILE=str(root / "hold"),
            BENCHRUN_POLL_S="0.1",
            SWAP_WINDOW_STATE=str(root / "window.json")
        )

        path = str(Path(__file__).with_name("jarvis-benchrun"))
        loader = importlib.machinery.SourceFileLoader("benchrun", path)
        spec = importlib.util.spec_from_loader("benchrun", loader)
        self.b = importlib.util.module_from_spec(spec)
        loader.exec_module(self.b)

        # Create a demo recipe
        self.recipe("demo", "true", description="demo recipe", timeout_minutes=300)
        self.data_dir = root / "data"
        self.requests_dir = self.data_dir / "requests"
        self.rejected_dir = self.requests_dir / "rejected"
        self.requests_dir.mkdir(parents=True, exist_ok=True)
        self.rejected_dir.mkdir(parents=True, exist_ok=True)

    def recipe(self, name, script, **extra):
        r = {"cmd": ["sh", "-c", script], **extra}
        (self.root / "repo/bench/recipes" / f"{name}.json").write_text(json.dumps(r))

    def test_a_server_left_behind_is_killed(self):
        """run_cmd ends what the command left running in the background."""
        pidfile = self.root / "pid"
        why = self.b.run_cmd(["sh", "-c", f"sleep 300 & echo $! > {pidfile}"],
                             dict(os.environ), self.root / "run.log", 30, False)
        self.assertIsNone(why)
        pid = int(pidfile.read_text())
        for _ in range(50):
            try:
                state = Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[0]
            except FileNotFoundError:
                return
            if state == "Z":
                return
            time.sleep(0.1)
        self.fail(f"pid {pid} is still running")

    def test_valid_submit_becomes_queued(self):
        """A valid submit request becomes a queued row and the file is gone."""
        req = {"action": "submit", "recipes": ["demo"], "priority": 0}
        (self.requests_dir / "test1.json").write_text(json.dumps(req))

        db = self.b.connect()
        self.b.ingest_requests(db)

        runs = self.b.runs() if hasattr(self.b, 'runs') else [dict(r) for r in db.execute("SELECT * FROM runs")]
        self.assertEqual(len(runs), 1)
        self.assertEqual(runs[0]["recipe"], "demo")
        self.assertEqual(runs[0]["status"], "queued")

        # File should be gone
        self.assertFalse((self.requests_dir / "test1.json").exists())

    def test_unknown_recipe_rejected(self):
        """An unknown recipe goes to rejected/ with a .reason and inserts nothing."""
        req = {"action": "submit", "recipes": ["nonexistent"], "priority": 0}
        (self.requests_dir / "test2.json").write_text(json.dumps(req))

        db = self.b.connect()
        self.b.ingest_requests(db)

        # No rows inserted
        runs = [dict(r) for r in db.execute("SELECT * FROM runs")]
        self.assertEqual(len(runs), 0)

        # File moved to rejected with reason
        self.assertFalse((self.requests_dir / "test2.json").exists())
        self.assertTrue((self.rejected_dir / "test2.json").exists())
        self.assertTrue((self.rejected_dir / "test2.json.reason").exists())
        reason = (self.rejected_dir / "test2.json.reason").read_text()
        self.assertIn("nonexistent", reason)

    def test_bad_json_rejected(self):
        """Bad JSON goes to rejected/."""
        (self.requests_dir / "test3.json").write_text("{invalid json}")

        db = self.b.connect()
        self.b.ingest_requests(db)

        # File moved to rejected
        self.assertFalse((self.requests_dir / "test3.json").exists())
        self.assertTrue((self.rejected_dir / "test3.json").exists())
        reason = (self.rejected_dir / "test3.json.reason").read_text()
        self.assertTrue(len(reason) > 0)

    def test_mixed_submit_all_or_nothing(self):
        """A 2-recipe submit with one bad recipe inserts nothing."""
        req = {"action": "submit", "recipes": ["demo", "nonexistent"], "priority": 0}
        (self.requests_dir / "test4.json").write_text(json.dumps(req))

        db = self.b.connect()
        self.b.ingest_requests(db)

        # No rows inserted (all or nothing)
        runs = [dict(r) for r in db.execute("SELECT * FROM runs")]
        self.assertEqual(len(runs), 0)

        # File rejected
        self.assertTrue((self.rejected_dir / "test4.json").exists())

    def test_duplicate_queued_not_inserted_twice(self):
        """A duplicate queued recipe is not inserted twice."""
        req = {"action": "submit", "recipes": ["demo"], "priority": 0}
        (self.requests_dir / "test5a.json").write_text(json.dumps(req))
        (self.requests_dir / "test5b.json").write_text(json.dumps(req))

        db = self.b.connect()
        self.b.ingest_requests(db)

        # Only one row inserted (second one skipped as duplicate)
        runs = [dict(r) for r in db.execute("SELECT * FROM runs WHERE recipe='demo' AND status='queued'")]
        self.assertEqual(len(runs), 1)

    def test_cancel_flips_queued_row(self):
        """Cancel flips a queued row to cancelled."""
        # First queue a run
        req = {"action": "submit", "recipes": ["demo"], "priority": 0}
        (self.requests_dir / "test6.json").write_text(json.dumps(req))

        db = self.b.connect()
        self.b.ingest_requests(db)

        # Now cancel it
        run_id = db.execute("SELECT id FROM runs LIMIT 1").fetchone()[0]
        cancel_req = {"action": "cancel", "id": run_id}
        (self.requests_dir / "test6_cancel.json").write_text(json.dumps(cancel_req))

        self.b.ingest_requests(db)

        # Row should be cancelled
        run = db.execute("SELECT * FROM runs WHERE id=?", (run_id,)).fetchone()
        self.assertEqual(run["status"], "cancelled")

    def test_cancel_ignores_running_row(self):
        """Cancel ignores a running row."""
        # Insert a running row directly
        db = self.b.connect()
        db.execute(
            "INSERT INTO runs (recipe, priority, status, queued_at, started_at) VALUES (?,?,?,?,?)",
            ("demo", 0, "running", time.time(), time.time())
        )
        run_id = db.execute("SELECT last_insert_rowid()").fetchone()[0]

        # Try to cancel it
        cancel_req = {"action": "cancel", "id": run_id}
        (self.requests_dir / "test7_cancel.json").write_text(json.dumps(cancel_req))

        self.b.ingest_requests(db)

        # Row should still be running
        run = db.execute("SELECT * FROM runs WHERE id=?", (run_id,)).fetchone()
        self.assertEqual(run["status"], "running")

    def test_recipes_json_snapshot(self):
        """recipes.json contains the expected fields and is valid JSON."""
        db = self.b.connect()
        self.b.write_recipes_snapshot(db)

        recipes_file = self.data_dir / "recipes.json"
        self.assertTrue(recipes_file.exists())

        recipes = json.loads(recipes_file.read_text())
        self.assertIsInstance(recipes, list)
        self.assertTrue(len(recipes) > 0)

        # Check structure
        recipe = recipes[0]
        self.assertIn("name", recipe)
        self.assertIn("description", recipe)
        self.assertIn("timeout_minutes", recipe)
        self.assertEqual(recipe["name"], "demo")

    def test_queue_json_snapshot(self):
        """queue.json contains the expected fields and is valid JSON."""
        # Queue a run
        req = {"action": "submit", "recipes": ["demo"], "priority": 0}
        (self.requests_dir / "test8.json").write_text(json.dumps(req))

        db = self.b.connect()
        self.b.ingest_requests(db)
        self.b.write_queue_snapshot(db)

        queue_file = self.data_dir / "queue.json"
        self.assertTrue(queue_file.exists())

        queue = json.loads(queue_file.read_text())
        self.assertIn("updated", queue)
        self.assertIn("service", queue)
        self.assertIn("runs", queue)
        self.assertIsInstance(queue["runs"], list)
        self.assertEqual(queue["service"], "up")

        # Check structure
        run = queue["runs"][0]
        self.assertIn("id", run)
        self.assertIn("recipe", run)
        self.assertIn("status", run)


if __name__ == "__main__":
    unittest.main()