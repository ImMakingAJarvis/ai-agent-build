#!/usr/bin/env python3
"""CPU-only tests for the Wan batch planner (no torch or diffusers needed)."""

import tempfile
import unittest
from pathlib import Path

import wan_animate


class WanAnimateTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.out = self.root / "out"
        self.out.mkdir()
        self.images = self.root / "images"
        self.images.mkdir()
        for clip_id in ("01", "02", "03"):
            (self.images / f"{clip_id}.png").write_bytes(b"image")

    def clip(self, clip_id, image=None):
        return {
            "id": clip_id,
            "image": str(image or self.images / f"{clip_id}.png"),
            "prompt": "a gentle camera move",
            "seed": 42,
        }

    def test_existing_output_is_skipped_and_order_is_preserved(self):
        (self.out / "02.mp4").write_bytes(b"existing video")
        request = {"clips": [self.clip("01"), self.clip("02"), self.clip("03")]}
        planned = wan_animate.plan_clips(request, self.out)
        self.assertEqual([clip["id"] for clip in planned], ["01", "03"])

    def test_parent_traversal_id_is_rejected(self):
        request = {"clips": [self.clip("../02")]}
        with self.assertRaisesRegex(ValueError, "invalid clip id"):
            wan_animate.plan_clips(request, self.out)

    def test_missing_image_error_names_the_image(self):
        missing = self.images / "missing.png"
        request = {"clips": [self.clip("01", missing)]}
        with self.assertRaisesRegex(ValueError, "missing.png"):
            wan_animate.plan_clips(request, self.out)


if __name__ == "__main__":
    unittest.main()
