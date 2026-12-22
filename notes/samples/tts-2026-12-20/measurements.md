# TTS measurements 2026-12-20 (voice-tts-verify round 6)

Context: satellite assist_satellite...09897c back online (since 12-20 09:33 UTC).
Controlled broadcast "One, two, three, four, five." moved tts.kokoro (not piper,
not google_translate) => satellite pipeline now speaks via Kokoro. Piper OUT of loop.

Sentence: "One, two, three, four, five."
- tts.kokoro:          1.666 s  (5 word bursts, 80-1320ms speech, complete)
- tts.google_translate: 4.416 s  (matches 11-16 baseline 4.42s)
- natural band: ~3.5-4.5 s  => kokoro 2.65x too fast on enumeration

Sentence: "The quick brown fox jumps over the lazy dog near the riverbank."
- tts.kokoro:          3.675 s
- tts.google_translate: 4.944 s  (1.35x — milder on flowing text)

Files: kokoro-count/gt-count/kokoro-long/gt-long.mp3 (via HA tts_get_url, cache:false).
Method: curl tts_get_url -> download tts_proxy mp3 -> ffprobe duration;
envelope analysis (8kHz RMS, 25% threshold) proved 5 bursts in the count clip.
No speed knob found on kokoro-wyoming container (no CLI args, no env; compose is bare).
