#!/usr/bin/env python3
"""Standard-library tests for the MOSS batch planning helpers."""

import json
import tempfile
import unittest
from pathlib import Path

import moss_speak


class MossSpeakPlanTests(unittest.TestCase):
    def test_design_skips_existing_candidate_and_uses_candidate_seeds(self):
        with tempfile.TemporaryDirectory() as directory:
            Path(directory, "voice-2.wav").write_bytes(b"existing audio")
            request = {
                "mode": "design",
                "text": "Hello there.",
                "instruction": "Warm, calm narration.",
                "count": 3,
            }
            jobs = moss_speak.plan_jobs(request, directory)
            self.assertEqual(
                [job[1] for job in jobs], ["voice-1.wav", "voice-3.wav"]
            )
            self.assertEqual([job[0] for job in jobs], ["voice-1", "voice-3"])
            self.assertEqual([job[3] for job in jobs], [1001, 1003])

    def test_speak_preserves_line_order_and_skips_existing_wav(self):
        with tempfile.TemporaryDirectory() as directory:
            Path(directory, "second.wav").write_bytes(b"existing audio")
            request = {
                "mode": "speak",
                "voice_wav": "reference.wav",
                "lines": [
                    {"id": "first", "text": "First line."},
                    {"id": "second", "text": "Second line."},
                    {"id": "third", "text": "Third line."},
                ],
            }
            jobs = moss_speak.plan_jobs(request, directory)
            self.assertEqual(
                [job[1] for job in jobs], ["first.wav", "third.wav"]
            )
            self.assertEqual([job[0] for job in jobs], ["first", "third"])

            Path(directory, "second.wav").unlink()
            jobs = moss_speak.plan_jobs(request, directory)
            self.assertEqual(
                [job[1] for job in jobs],
                ["first.wav", "second.wav", "third.wav"],
            )

    def test_zero_byte_output_is_not_skipped(self):
        with tempfile.TemporaryDirectory() as directory:
            Path(directory, "voice-1.wav").touch()
            request = {
                "mode": "design",
                "text": "Hello",
                "instruction": "Neutral",
                "count": 1,
            }
            self.assertEqual(len(moss_speak.plan_jobs(request, directory)), 1)

    def test_rejects_unknown_mode_and_missing_clone_reference(self):
        with self.assertRaises(ValueError):
            moss_speak.plan_jobs({"mode": "clone"}, ".")
        with self.assertRaises(ValueError):
            moss_speak.plan_jobs(
                {"mode": "speak", "lines": [{"id": "one", "text": "Hello"}]},
                ".",
            )

    def test_write_result_shape(self):
        with tempfile.TemporaryDirectory() as directory:
            result = Path(directory, "nested", "result.json")
            moss_speak.write_result(
                result,
                "design",
                [{"id": "voice-1", "file": "voice-1.wav", "seconds": 1.5, "skipped": False}],
            )
            document = json.loads(result.read_text(encoding="utf-8"))
            self.assertEqual(document["mode"], "design")
            self.assertEqual(document["files"][0]["file"], "voice-1.wav")


if __name__ == "__main__":
    unittest.main()
