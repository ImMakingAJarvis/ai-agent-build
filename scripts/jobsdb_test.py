#!/usr/bin/env python3
"""Tests for scripts/jobsdb.py — the Python read path for the job queue.

    python3 -m unittest scripts.jobsdb_test -v

Covers the files backend (against scripts/testdata/jobs-fixture), the
contract row shape, the mode-resolution order, backend selection and
the psycopg DSN role enforcement. The live psycopg path is skipped
unless $JARVIS_JOBS_DSN is set.
"""

import json
import os
import shutil
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import jobsdb  # noqa: E402

FIXTURE = Path(__file__).resolve().parent / "testdata" / "jobs-fixture"
ROW_KEYS = jobsdb.ROW_KEYS


class _EnvCase(unittest.TestCase):
    """Env snapshot/restore + cache reset around every test."""

    def setUp(self):
        self._saved = {k: os.environ.get(k) for k in
                       ("JARVIS_DATA_DIR", "JARVIS_JOBS_BACKEND",
                        "JARVIS_JOBS_DSN")}
        jobsdb._reset_caches()

    def tearDown(self):
        for k, v in self._saved.items():
            if v is None:
                os.environ.pop(k, None)
            else:
                os.environ[k] = v
        jobsdb._reset_caches()

    def use_fixture(self):
        os.environ["JARVIS_DATA_DIR"] = str(FIXTURE)
        os.environ.pop("JARVIS_JOBS_BACKEND", None)
        jobsdb._reset_caches()


class TestFilesPath(_EnvCase):
    def test_list_rows_sorted_with_full_key_set(self):
        self.use_fixture()
        rows = jobsdb.list_jobs()
        self.assertEqual([r["id"] for r in rows],
                         ["selftest-done", "selftest-photo", "selftest-ready"])
        for r in rows:
            self.assertEqual(list(r.keys()), list(ROW_KEYS))

    def test_list_rows_are_lite(self):
        self.use_fixture()
        for r in jobsdb.list_jobs():
            self.assertNotIn("instructions", r["spec"])
        self.assertIn("instructions", jobsdb.get_job("selftest-ready")["spec"])

    def test_state_filter(self):
        self.use_fixture()
        self.assertEqual([r["id"] for r in jobsdb.list_jobs(state="ready")],
                         ["selftest-photo", "selftest-ready"])
        self.assertEqual([r["id"] for r in jobsdb.list_jobs(state="done")],
                         ["selftest-done"])
        self.assertEqual(jobsdb.list_jobs(state="nonexistent"), [])

    def test_pool_filter_is_client_side(self):
        self.use_fixture()
        self.assertEqual(len(jobsdb.list_jobs(pool="default")), 3)
        self.assertEqual(jobsdb.list_jobs(pool="brain"), [])

    def test_row_fields(self):
        self.use_fixture()
        by_id = {r["id"]: r for r in jobsdb.list_jobs()}
        ready = by_id["selftest-ready"]
        self.assertEqual(ready["status"], "ready")
        self.assertEqual(ready["priority"], 5)
        self.assertEqual(ready["pool"], "default")
        self.assertEqual(ready["affinity"], "box")
        self.assertEqual(ready["not_before"], "")
        self.assertEqual(ready["created_at"], "2026-12-14T22:42:56.539864845Z")
        photo = by_id["selftest-photo"]
        self.assertEqual(photo["affinity"], "photo")
        self.assertEqual(photo["not_before"], "2026-12-15T00:00:00Z")
        done = by_id["selftest-done"]
        self.assertEqual(done["priority"], 100)
        for r in by_id.values():
            self.assertTrue(r["updated_at"].endswith("Z"), r["updated_at"])

    def test_job_without_state_is_skipped(self):
        # The store's Get errors on a missing state.json: list skips it,
        # get_job raises JobNotFound (mirrors agentjob.Store).
        self.use_fixture()
        ids = [r["id"] for r in jobsdb.list_jobs()]
        self.assertNotIn("selftest-nostate", ids)
        with self.assertRaises(jobsdb.JobNotFound):
            jobsdb.get_job("selftest-nostate")

    def test_get_unknown_raises_not_found(self):
        self.use_fixture()
        with self.assertRaises(jobsdb.JobNotFound):
            jobsdb.get_job("no-such-job")

    def test_missing_jobs_dir_raises_not_empty(self):
        with tempfile.TemporaryDirectory() as tmp:
            os.environ["JARVIS_DATA_DIR"] = tmp
            os.environ.pop("JARVIS_JOBS_BACKEND", None)
            jobsdb._reset_caches()
            with self.assertRaises(jobsdb.JobsDBError):
                jobsdb.list_jobs()

    def test_broken_json_raises(self):
        with tempfile.TemporaryDirectory() as tmp:
            os.environ["JARVIS_DATA_DIR"] = tmp
            os.environ.pop("JARVIS_JOBS_BACKEND", None)
            (Path(tmp) / "jobs" / "broken").mkdir(parents=True)
            (Path(tmp) / "jobs" / "broken" / "job.json").write_text("{oops")
            (Path(tmp) / "jobs" / "broken" / "state.json").write_text(
                '{"status": "ready"}')
            jobsdb._reset_caches()
            with self.assertRaises(jobsdb.JobsDBError):
                jobsdb.list_jobs()


class TestAffinity(_EnvCase):
    def test_tag_precedence(self):
        spec = lambda tags: {"tags": tags}
        self.assertEqual(jobsdb._affinity_from_spec(spec(["photo"])), "photo")
        self.assertEqual(
            jobsdb._affinity_from_spec(spec(["igpu-direct", "photo"])), "photo")
        self.assertEqual(
            jobsdb._affinity_from_spec(spec(["igpu-direct"])), "igpu")
        self.assertEqual(
            jobsdb._affinity_from_spec(spec(["review-fix"])), "review")
        self.assertEqual(jobsdb._affinity_from_spec(spec(["review"])), "review")
        self.assertEqual(jobsdb._affinity_from_spec(spec([])), "box")
        self.assertEqual(jobsdb._affinity_from_spec(spec(None)), "box")


class TestModeResolution(_EnvCase):
    def test_default_is_files(self):
        with tempfile.TemporaryDirectory() as tmp:
            os.environ["JARVIS_DATA_DIR"] = tmp
            os.environ.pop("JARVIS_JOBS_BACKEND", None)
            jobsdb._reset_caches()
            self.assertEqual(jobsdb.backend_mode(), "files")

    def test_env_wins_over_file(self):
        self.use_fixture()  # fixture file says "files"
        os.environ["JARVIS_JOBS_BACKEND"] = "dbonly"
        jobsdb._reset_caches()
        self.assertEqual(jobsdb.backend_mode(), "dbonly")

    def test_file_used_when_env_invalid(self):
        self.use_fixture()
        os.environ["JARVIS_JOBS_BACKEND"] = "nonsense"
        jobsdb._reset_caches()
        self.assertEqual(jobsdb.backend_mode(), "files")

    def test_mode_is_cached_per_process(self):
        self.use_fixture()
        self.assertEqual(jobsdb.backend_mode(), "files")
        # A change under the cached process must not re-resolve: the
        # mode check happens once, per process.
        os.environ["JARVIS_JOBS_BACKEND"] = "dbonly"
        self.assertEqual(jobsdb.backend_mode(), "files")

    def test_select_backend_files_when_mode_files(self):
        self.use_fixture()
        self.assertEqual(jobsdb.select_backend(), "files")

    def test_select_backend_cli_when_binary_present(self):
        self.use_fixture()
        os.environ["JARVIS_JOBS_BACKEND"] = "db"
        jobsdb._reset_caches()
        with mock.patch.object(jobsdb.shutil, "which", return_value="/bin/jj"):
            self.assertEqual(jobsdb.select_backend(), "cli")

    def test_select_backend_pg_without_binary(self):
        self.use_fixture()
        os.environ["JARVIS_JOBS_BACKEND"] = "dbonly"
        jobsdb._reset_caches()
        with mock.patch.object(jobsdb.shutil, "which", return_value=None):
            self.assertEqual(jobsdb.select_backend(), "pg")

    def test_pg_without_dsn_raises_not_empty(self):
        os.environ["JARVIS_JOBS_BACKEND"] = "db"
        os.environ.pop("JARVIS_JOBS_DSN", None)
        jobsdb._reset_caches()
        with mock.patch.object(jobsdb.shutil, "which", return_value=None):
            self.assertEqual(jobsdb.select_backend(), "pg")
            with self.assertRaises(jobsdb.JobsDBError):
                jobsdb.list_jobs()


class TestCliBackend(_EnvCase):
    """The CLI backend shells out; mock subprocess.run to pin its shape."""

    def _run_cli(self, stdout, returncode=0, stderr=""):
        os.environ["JARVIS_JOBS_BACKEND"] = "db"
        jobsdb._reset_caches()
        fake = mock.Mock(returncode=returncode, stdout=stdout, stderr=stderr)
        which = mock.patch.object(jobsdb.shutil, "which", return_value="/bin/jj")
        run = mock.patch.object(jobsdb.subprocess, "run", return_value=fake)
        which.start()
        self.addCleanup(which.stop)
        mock_run = run.start()
        self.addCleanup(run.stop)
        return jobsdb, mock_run

    @staticmethod
    def _row(id_):
        return {"id": id_, "spec": {}, "state": {}, "status": "ready",
                "priority": 0, "pool": "default", "affinity": "box",
                "not_before": "", "created_at": "", "updated_at": ""}

    def test_list_passes_state_and_parses(self):
        rows = [self._row("x"), self._row("y")]
        jobsdb, run = self._run_cli(json.dumps(rows))
        out = jobsdb.list_jobs(state="ready")
        self.assertEqual(out, rows)
        cmd = run.call_args[0][0]
        self.assertEqual(cmd[:2], ["jarvis-jobs", "list"])
        self.assertIn("-json", cmd)
        self.assertIn("ready", cmd)

    def test_list_without_state(self):
        jobsdb, run = self._run_cli("[]")
        self.assertEqual(jobsdb.list_jobs(), [])
        self.assertEqual(run.call_args[0][0][-1], "-json")

    def test_show_not_found_raises_job_not_found(self):
        jobsdb, run = self._run_cli("", returncode=1,
                                    stderr="jarvis-jobs: job zz: not found")
        with self.assertRaises(jobsdb.JobNotFound):
            jobsdb.get_job("zz")

    def test_other_failure_raises_jobsdb_error(self):
        jobsdb, run = self._run_cli("", returncode=2, stderr="boom")
        with self.assertRaises(jobsdb.JobsDBError):
            jobsdb.get_job("zz")

    def test_non_json_output_raises(self):
        jobsdb, run = self._run_cli("not json")
        with self.assertRaises(jobsdb.JobsDBError):
            jobsdb.list_jobs()


class TestPgConninfo(_EnvCase):
    """DSN role enforcement and TLS forcing — pure parsing, no psycopg."""

    def test_defaults_to_reader_role(self):
        os.environ["JARVIS_JOBS_DSN"] = "host=pg.internal dbname=jarvis"
        ci = jobsdb._pg_conninfo()
        self.assertIn("user=jarvis_reader", ci)
        self.assertIn("sslmode=verify-full", ci)

    def test_reader_role_in_uri_is_kept(self):
        os.environ["JARVIS_JOBS_DSN"] = \
            "postgres://jarvis_reader@pg.internal:5432/jarvis?sslmode=disable"
        ci = jobsdb._pg_conninfo()
        self.assertIn("user=jarvis_reader", ci)
        self.assertIn("sslmode=disable", ci)  # explicit wins over default

    def test_superuser_refused(self):
        os.environ["JARVIS_JOBS_DSN"] = "postgres://postgres@pg.internal/jarvis"
        with self.assertRaises(jobsdb.JobsDBError) as ctx:
            jobsdb._pg_conninfo()
        self.assertIn("jarvis_reader", str(ctx.exception))

    def test_owner_refused(self):
        os.environ["JARVIS_JOBS_DSN"] = \
            "postgres://jarvis_owner@pg.internal/jarvis"
        with self.assertRaises(jobsdb.JobsDBError):
            jobsdb._pg_conninfo()

    def test_missing_dsn_raises(self):
        os.environ.pop("JARVIS_JOBS_DSN", None)
        with self.assertRaises(jobsdb.JobsDBError):
            jobsdb._pg_conninfo()

    def test_parse_uri_and_keyword_forms(self):
        d = jobsdb._parse_dsn(
            "postgres://jarvis_reader@pg.internal:5433/mydb?sslmode=verify-full")
        self.assertEqual(d["host"], "pg.internal")
        self.assertEqual(d["port"], "5433")
        self.assertEqual(d["dbname"], "mydb")
        self.assertEqual(d["user"], "jarvis_reader")
        k = jobsdb._parse_dsn("host=pg.internal port=5432 user=jarvis_reader")
        self.assertEqual(k["user"], "jarvis_reader")


class TestSelftestEntryPoint(_EnvCase):
    def test_selftest_exits_zero(self):
        # The selftest swaps JARVIS_DATA_DIR itself and restores it.
        rc = jobsdb._selftest()
        self.assertEqual(rc, 0)


@unittest.skipUnless(os.environ.get("JARVIS_JOBS_DSN"),
                     "JARVIS_JOBS_DSN not set")
class TestPgLive(_EnvCase):
    """Live psycopg path — only runs with a real DSN in the env."""

    def test_rows_match_contract(self):
        rows = jobsdb.list_jobs()
        for r in rows:
            self.assertEqual(list(r.keys()), list(ROW_KEYS))
        if rows:
            jobsdb.get_job(rows[0]["id"])

    def test_unknown_id_raises(self):
        with self.assertRaises(jobsdb.JobNotFound):
            jobsdb.get_job("definitely-not-a-job-id")


if __name__ == "__main__":
    unittest.main()