"""jarvis-modelfetch against a fake Hugging Face on localhost."""
import hashlib
import http.server
import importlib.machinery
import importlib.util
import json
import os
import tempfile
import threading
import time
import unittest
from pathlib import Path

BODY = bytes(range(256)) * 4096  # 1 MiB


class FakeHF(http.server.BaseHTTPRequestHandler):
    files, ranges, cut, slow = {}, [], 0, 0

    def log_message(self, *a):
        pass

    def do_GET(self):
        cls = type(self)
        if self.path.startswith("/api/models/org/repo"):
            out = json.dumps({"sha": "rev1", "siblings": [
                {"rfilename": n, "lfs": {"size": len(b), "sha256": sha}} for n, (b, sha) in cls.files.items()]}).encode()
            self.send_response(200)
            self.end_headers()
            self.wfile.write(out)
            return
        name = self.path.removeprefix("/org/repo/resolve/rev1/")
        if name not in cls.files:
            self.send_error(404)
            return
        body = cls.files[name][0]
        rng = self.headers.get("Range")
        cls.ranges.append(rng)
        at = int(rng[6:-1]) if rng else 0
        self.send_response(206 if rng else 200)
        self.end_headers()
        end = len(body)
        if cls.cut:
            end, cls.cut = at + cls.cut, 0
        for i in range(at, end, 65536):
            try:
                self.wfile.write(body[i:min(end, i + 65536)])
            except OSError:
                return  # cancelled
            time.sleep(cls.slow)


class ModelfetchTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        FakeHF.files, FakeHF.ranges, FakeHF.cut, FakeHF.slow = {}, [], 0, 0
        srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), FakeHF)
        threading.Thread(target=srv.serve_forever, args=(0.02,), daemon=True).start()
        self.addCleanup(srv.server_close)
        self.addCleanup(srv.shutdown)
        old = dict(os.environ)
        self.addCleanup(lambda: (os.environ.clear(), os.environ.update(old)))
        os.environ.update(
            MODELFETCH_DATA=str(self.root / "data"), MODELFETCH_STORE=str(self.root / "store"),
            MODELFETCH_SCAN=str(self.root / "old"), MODELFETCH_KEEP_FREE_GB="0",
            MODELFETCH_HF_URL=f"http://127.0.0.1:{srv.server_port}", MODELFETCH_POLL_S="0.02")
        loader = importlib.machinery.SourceFileLoader(
            "modelfetch", str(Path(__file__).with_name("jarvis-modelfetch")))
        self.m = importlib.util.module_from_spec(importlib.util.spec_from_loader("modelfetch", loader))
        loader.exec_module(self.m)
        self.lib = self.root / "store/library/org/repo"

    def add_file(self, name, body=BODY, sha=None):
        FakeHF.files[name] = (body, sha or hashlib.sha256(body).hexdigest())

    def request(self, **req):
        d = self.root / "data/requests"
        d.mkdir(parents=True, exist_ok=True)
        (d / f"{time.time_ns()}.json").write_text(json.dumps(req))

    def download(self, *files):
        self.request(action="download", repo="org/repo", files=list(files))
        self.m.serve(True)
        return self.published()["downloads"][0]

    def published(self):
        return json.loads((self.root / "data/library.json").read_text())

    def test_download_lands_checked_and_is_recorded(self):
        self.add_file("BF16/m-00001-of-00002.gguf")
        self.add_file("BF16/m-00002-of-00002.gguf", BODY * 2)
        d = self.download("BF16/m-00001-of-00002.gguf", "BF16/m-00002-of-00002.gguf")
        self.assertEqual((d["state"], d["error"]), ("done", ""))
        self.assertEqual(d["done_bytes"], d["total_bytes"])
        self.assertEqual((self.lib / "BF16/m-00002-of-00002.gguf").read_bytes(), BODY * 2)
        # One model, not two files, with where it is and where it came from.
        models = self.published()["models"]
        self.assertEqual(len(models), 1)
        self.assertEqual((models[0]["files"], models[0]["size"]), (2, len(BODY) * 3))
        self.assertEqual(models[0]["path"], str(self.lib / "BF16/m-00001-of-00002.gguf"))
        self.assertEqual(models[0]["repo"], "org/repo")

    def test_dropped_connection_resumes(self):
        self.add_file("m.gguf")
        FakeHF.cut = 300000
        self.assertEqual(self.download("m.gguf")["state"], "done")
        self.assertEqual(FakeHF.ranges, [None, "bytes=300000-"])

    def test_restart_resumes_from_the_partial_file(self):
        self.add_file("m.gguf")
        self.lib.mkdir(parents=True)
        (self.lib / "m.gguf.part").write_bytes(BODY[:500000])
        self.request(action="download", repo="org/repo", files=["m.gguf"])
        f = self.m.Fetcher()
        f.ingest()
        f.downloads[0]["state"] = "downloading"  # as a killed service leaves it
        f.save()
        self.m.serve(True)
        self.assertEqual(self.published()["downloads"][0]["state"], "done")
        self.assertEqual(FakeHF.ranges, ["bytes=500000-"])

    def test_wrong_checksum_leaves_no_model(self):
        self.add_file("m.gguf", sha="0" * 64)
        d = self.download("m.gguf")
        self.assertEqual(d["state"], "failed")
        self.assertIn("wrong checksum", d["error"])
        self.assertEqual([p.name for p in self.lib.iterdir()], [])

    def test_full_drive_is_refused_before_downloading(self):
        self.add_file("m.gguf")
        self.m.KEEP_FREE = 10 ** 18
        d = self.download("m.gguf")
        self.assertIn("not enough room", d["error"])
        self.assertEqual(FakeHF.ranges, [])

    def test_cancel_stops_and_removes_the_partial_file(self):
        self.add_file("m.gguf", BODY * 8)
        FakeHF.slow, self.m.CHUNK = 0.02, 65536
        self.request(action="download", repo="org/repo", files=["m.gguf"])
        f = self.m.Fetcher()
        f.tick()
        while not (self.lib / "m.gguf.part").exists():
            time.sleep(0.01)
        self.request(action="cancel", id=1)
        f.tick()
        f.thread.join(10)
        f.tick()
        self.assertEqual(self.published()["downloads"][0]["state"], "cancelled")
        self.assertEqual(list(self.lib.iterdir()), [])

    def test_bad_requests_are_refused(self):
        for repo, files in (("../etc", ["m.gguf"]), ("org/repo/x", ["m.gguf"]), ("org/..", ["m.gguf"]),
                            ("org/repo", ["../../m.gguf"]), ("org/repo", ["/m.gguf"]),
                            ("org/repo", ["m.bin"]), ("org/repo", []), ("org/repo", "m.gguf")):
            self.request(action="download", repo=repo, files=files)
        (self.root / "data/requests/0.json").write_text("{nope")
        (self.root / "data/requests/1.json").write_text("[]")
        self.m.serve(True)
        self.assertEqual(self.published()["downloads"], [])
        self.assertEqual(len(list((self.root / "data/requests/rejected").glob("*.reason"))), 10)

    def test_unknown_file_fails(self):
        self.assertIn("has no file", self.download("nope.gguf")["error"])

    def test_scan_lists_models_that_were_already_there(self):
        d = self.root / "old/brain"
        d.mkdir(parents=True)
        (d / "a.gguf").write_bytes(b"12")
        (d / "link.gguf").symlink_to(d / "a.gguf")
        (d / "gone.gguf").symlink_to(d / "missing")
        (d / "b.safetensors").write_bytes(b"123")
        (d / "notes.txt").write_text("x")
        self.m.serve(True)
        got = {m["size"]: m["repo"] for m in self.published()["models"]}
        self.assertEqual(got, {2: "", 3: ""})


if __name__ == "__main__":
    unittest.main()
