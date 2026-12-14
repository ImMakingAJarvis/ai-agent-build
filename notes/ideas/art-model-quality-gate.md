# art-model-quality-gate — what "good enough" means for Z-Image-Turbo output

**Date:** 2026-12-12 · **Job:** think-art-model-quality-gate (THINK)

## What I found

### The pipeline today

User request → **photomind** (brain expands a casual request into a detailed
prompt — `internal/photomind`) → **art service** (Z-Image-Turbo, 6B DiT,
8–9 turbo steps, 1024×1024, sequential CPU offload; `scripts/art_service.py`)
→ PNG in `/var/lib/jarvis/art/out/` → image-gen-worker copies it to the
request's out dir → jarvis-photo DMs it to Discord.

The only "quality check" that exists is `!photocheck` — and it is a
**prompt-level** check, not an image-level one. photomind's `Check()` drafts a
prompt, generates, then asks the brain to critique *the prompt itself*
("you cannot see it, so you judge the prompt") and optionally regenerates with
an improved prompt. The generated image is never looked at. The VLM that could
look (`image.describe`, Qwen3-VL-2B on the GPU's spare ~3.7 GB) exists and is
running, but nothing in the photo path calls it.

### The sample

48 images on disk (2026-10-28 → 2026-12-10). Programmatic stats on the last 15:

| signal | range | what it means |
|---|---|---|
| size | all 1024×1024 | consistent (no size regressions) |
| file size | 0.46–1.9 MB | no near-zero files (no blank PNGs shipped) |
| mean RGB | (36,35,38)–(204,208,200) | no all-black or all-white outputs |
| std (contrast) | 33.5–75.6 | all have real content, none degenerate |
| edge energy | 0.7–8.1 | one flat-ish image (0.7, the minimalist avatar — by design) |
| flat 8×8 blocks | 0–36 of 64 | high counts = large plain backgrounds, not failures |

**Conclusion: the mechanical failure modes (blank, corrupt, degenerate, wrong
size) are not happening.** The art service either produces a real image or
errors (timeout, OOM, 409). The 48 images all have content.

### What *is* the real failure surface

Since the pipeline reliably produces non-degenerate images, "good enough" is
about **semantic quality**, and the observable failures are:

1. **Prompt mismatch** — the image doesn't show what was asked for (wrong
   subject, wrong style, missing key elements). The most common complaint
   class for any text-to-image model, and the one `!photocheck` tries (but
   can't verify) to fix.
2. **Anatomy / structural artifacts** — extra fingers, melted faces,
   incoherent objects. Z-Image-Turbo is a turbo-distilled model (8 steps,
   guidance-free): it trades detail and structural fidelity for speed
   (~20 s/image). This is the known quality ceiling.
3. **Text in image** — documented as bad ("no in-scene text, the model
   renders it badly" — docs/art-model.md). Not a gate concern: the pipeline
   already avoids it.
4. **Style drift** — the same prompt with different seeds gives very
   different results (the lighthouse batch: 5 generations, all different).
   Not a failure per se, but a source of "that's not what I wanted."

### What the VLM can and can't do here

The benchmark (docs/benchmarks/image-describe-vlm-benchmark.md) shows
Qwen3-VL-2B describes art-service output plausibly in ~0.3–1.0 s/image on
the GPU (spare VRAM, no swap window needed). It got exact OCR on text cards
and plausible free-form captions on photos. But:

- It describes, it doesn't judge. There's no "is this good?" output today.
- A 2B VLM's own visual understanding has a ceiling — it may not reliably
  catch subtle anatomy errors.
- It runs *alongside* the brain (no window cost), so the marginal cost of
  calling it is ~1 s + the lease overhead.

## Options

### Option A — Programmatic gate in image-gen-worker (cheap, catches the mechanical)

Add a ~20-line check after generation: file exists, >100 KB, dimensions match
the request, std > 15 (not flat), mean not near 0 or 255. On fail: error the
Result (the retry/dead-letter path already exists). On pass: attach the stats
to the Result metadata.

- **Cost:** ~30 lines of Go, no new service, runs in the worker's process.
- **Catches:** blank, corrupt, degenerate, wrong-size outputs.
- **Doesn't catch:** prompt mismatch, anatomy, style. (None of those are
  happening in the current sample, but they're the real complaints.)
- **Effort:** S.

### Option B — VLM quality check as a post-generation step (the real gate)

After generation, jarvis-photo (or image-gen-worker) submits `image.describe`
on the output, gets the caption, and asks the brain to compare caption vs
original request. If the caption misses key elements, flag the Result
(`quality: "prompt_mismatch"`) but still deliver — the user decides.

- **Cost:** ~1 s VLM + ~2 s brain critique, no swap window (VLM runs alongside).
- **Catches:** prompt mismatch — the most common real complaint.
- **Doesn't catch:** anatomy (the VLM caption won't say "the hands are
  wrong" unless it's very good).
- **Effort:** M. Needs a new prompt in the VLM worker (or a separate
  "quality" prompt), plus wiring in jarvis-photo or the worker.
- **Risk:** false positives — the VLM's description may differ from the
  prompt in wording without the image being wrong.

### Option C — Extend `!photocheck` to look at the image (close the loop)

Today photomind's `Check()` critiques the prompt. Extend it: after
generation, submit `image.describe` on the output, feed the caption back to
the brain, and let it decide whether to regenerate. This makes `!photocheck`
what its name implies — a check on the *photo*, not just the prompt.

- **Cost:** same as B, but only for users who invoke `!photocheck` (opt-in).
- **Catches:** prompt mismatch, with a regeneration path.
- **Effort:** M. photomind already has the two-pass structure; add the VLM
  call between passes.
- **Note:** the `!photo` / `!photoassist` paths stay as-is (fast, no check);
  `!photocheck` becomes the quality-assured path.

### Option D — Batch quality audit (not a gate, a measurement)

Run `image.describe` on all 48 existing images, compare captions to their
prompts, and report a quality baseline. Not a runtime gate — a one-time
measurement to know where quality stands and whether B/C would actually catch
anything.

- **Cost:** 48 × ~1 s VLM = ~1 minute, no window. Can run now.
- **Value:** tells us if the VLM's captions are good enough to judge
  mismatch before building the gate.
- **Effort:** S (a script + a submit loop).

## Recommendation

**Start with D, then build C.** Here's the reasoning:

1. **D first** (cheap, now): run the VLM on the existing 48 images, compare
   captions to prompts. This tells us whether the VLM is good enough to
   judge quality — if the captions are vague or wrong, B and C are built on
   sand. One minute of VLM time, zero risk.

2. **C second** (the real gate): extend `!photocheck` to actually look at the
   generated image via `image.describe`, then let the brain decide
   regenerate-or-deliver. This is the highest-value change: it closes the
   loop that `!photocheck` already promises but doesn't deliver, and it uses
   existing infrastructure (photomind's two-pass structure, the VLM worker,
   the describe capability). The `!photo` fast path stays fast; users who
   want quality assurance use `!photocheck`.

3. **A is worth doing too** (trivial, defensive): a 30-line mechanical check
   in image-gen-worker is cheap insurance against a future regression (e.g. a
   model swap that produces blank outputs). Do it whenever convenient, but it
   won't catch the complaints Nathan would actually have.

**What "good enough" means for this model:** Z-Image-Turbo at 8 steps is a
speed-optimized model — it will not produce studio-quality images. "Good
enough" is: the image shows the right subject in roughly the right style,
with no catastrophic artifacts (melted faces, extra limbs, garbled text).
The prompt-mismatch check (C) catches the most common real failure. Anatomy
check is out of reach for a 2B VLM and probably not worth the complexity.
The mechanical gate (A) is a safety net, not the main event.

**What I did NOT find:** no existing quality scoring, no user complaints
about specific image failures in the notes (Nathan's feedback was about the
*pipeline* — swap windows, localhost links, priority — not about image
quality per se). This may be a "solve it before it's asked" investment, or
it may be that the current quality is already acceptable to him. Option D
would tell us.