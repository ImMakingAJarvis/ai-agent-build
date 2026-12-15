#!/usr/bin/env python3
"""Static checks for the LiveKit browser page (scripts/livekit.html).

The livekit-client UMD bundle exposes its API as `window.LivekitClient`.
The page once read `window.LiveKitCloud`, which is always undefined, so
"Talk to Jarvis" always showed "failed to load from the CDN" even though the
script loaded fine. These checks keep the global name and a pinned version.

    python3 -m unittest scripts.test_livekit_page
"""

import os
import re
import unittest

PAGE = os.path.join(os.path.dirname(os.path.abspath(__file__)), "livekit.html")


class LiveKitPageTest(unittest.TestCase):
    def setUp(self):
        with open(PAGE, encoding="utf-8") as f:
            self.html = f.read()

    def test_reads_livekitclient_global(self):
        self.assertIn("window.LivekitClient", self.html)
        self.assertNotIn("window.LiveKitCloud", self.html)

    def test_cdn_version_is_pinned(self):
        m = re.search(r'src="https://cdn\.jsdelivr\.net/npm/livekit-client(@[^/"]+)?/', self.html)
        self.assertIsNotNone(m, "livekit-client script tag not found")
        self.assertTrue(m.group(1), "pin livekit-client to a version (@x.y.z)")

    def test_connect_failure_links_the_proxy_origin(self):
        # A wss:// handshake against an untrusted cert gives no prompt, only
        # "Load failed"; the error must offer a clickable https link to the
        # proxy origin so the owner can accept the cert there.
        self.assertIn('"https://" + new URL(wsUrl).host + "/"', self.html)
        self.assertIn('a.target = "_blank"', self.html)
        self.assertNotIn("innerHTML = msg", self.html)

    def test_talk_opens_the_voice_window_first(self):
        # Talk swaps the brain out (engine "brain" -> engine-voice), waits for
        # state "active", keeps the session alive, and Hang up ends it.
        html = self.html
        self.assertIn('"/voice/session/start"', html)
        self.assertIn('engine: "brain"', html)
        self.assertIn('s.state === "active"', html)
        self.assertIn('"/voice/session/touch"', html)
        self.assertIn('"/voice/session/end"', html)
        self.assertLess(html.index("await openVoiceWindow()"),
                        html.index('fetch("/livekit/token'))


if __name__ == "__main__":
    unittest.main()
