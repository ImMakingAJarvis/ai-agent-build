#!/usr/bin/env python3
"""Render a batch of Wan 2.2 image-to-video clips.

The planning and result-writing helpers deliberately have no torch or
diffusers imports, so they can be tested on a host without the model stack.
"""

import argparse
import json
import os
import re
import subprocess
import sys
import traceback
from pathlib import Path

WIDTH = 1280
HEIGHT = 704
FPS = 24
FRAMES = 121
CLIP_ID = re.compile(r"^[A-Za-z0-9_-]+$")
MODEL_DIRNAME = "Wan2.2-TI2V-5B-Diffusers"


def _output_path(out_dir, clip_id):
    return Path(out_dir) / f"{clip_id}.mp4"


def _nonempty_file(path):
    return path.is_file() and path.stat().st_size > 0


def plan_clips(request, out_dir):
    """Return clips that still need rendering, in their request order.

    Every clip is validated, including clips whose output already exists.
    Existing non-empty MP4s are skipped; invalid ids and missing images are
    reported before any model or CUDA work is attempted.
    """
    clips = request.get("clips", [])
    if not isinstance(clips, list):
        raise ValueError("request clips must be a list")

    pending = []
    for clip in clips:
        clip_id = clip.get("id")
        if not isinstance(clip_id, str) or not CLIP_ID.fullmatch(clip_id):
            raise ValueError(f"invalid clip id {clip_id!r}; expected ^[A-Za-z0-9_-]+$")
        image = clip.get("image")
        if not image or not Path(image).exists():
            raise ValueError(f"image does not exist: {image}")
        if not _nonempty_file(_output_path(out_dir, clip_id)):
            pending.append(clip)
    return pending


def write_result(path, clips):
    """Write the batch result without importing the rendering dependencies."""
    destination = Path(path)
    destination.parent.mkdir(parents=True, exist_ok=True)
    destination.write_text(json.dumps({"clips": clips}, indent=2) + "\n")


def _seconds(path):
    completed = subprocess.run(
        [
            "ffprobe", "-v", "error", "-show_entries", "format=duration",
            "-of", "csv=p=0", str(path),
        ],
        check=True,
        capture_output=True,
        text=True,
    )
    return float(completed.stdout.strip())


def _result(clip, output, skipped):
    return {
        "id": clip["id"],
        "file": output.name,
        "seconds": _seconds(output),
        "skipped": skipped,
    }


def _select_sdpa(pipe):
    """Select SDPA on both Wan denoisers, never flash-attention.

    Newer diffusers releases expose set_attn_implementation on the
    transformer. Wan's custom attention processors instead expose an
    _attention_backend field, which is set directly to SDPA.
    """
    for name in ("transformer", "transformer_2"):
        module = getattr(pipe, name, None)
        if module is None:
            continue
        blocks = getattr(module, "blocks", None)
        if blocks is None:
            blocks = getattr(module, "transformer_blocks", ())
        selected = False
        for block in blocks:
            for attention_name in ("attn1", "attn2"):
                attention = getattr(block, attention_name, None)
                processor = getattr(attention, "processor", None)
                if processor is not None and hasattr(processor, "_attention_backend"):
                    processor._attention_backend = "sdpa"
                    selected = True
        if not selected:
            setter = getattr(module, "set_attn_implementation", None)
            if setter is None:
                raise RuntimeError(f"{name} does not expose an SDPA attention selector")
            setter("sdpa")


def _render_batch(request, out_dir, models):
    pending = plan_clips(request, out_dir)
    results = []
    if not pending:
        for clip in request.get("clips", []):
            results.append(_result(clip, _output_path(out_dir, clip["id"]), True))
        return results

    # This must precede the diffusers import: the weights are local-only.
    os.environ["HF_HUB_OFFLINE"] = "1"
    import torch
    from PIL import Image
    from diffusers import WanImageToVideoPipeline
    from diffusers.utils import export_to_video

    pipe = WanImageToVideoPipeline.from_pretrained(
        os.path.join(str(models), MODEL_DIRNAME),
        torch_dtype=torch.bfloat16,
        local_files_only=True,
    )
    _select_sdpa(pipe)
    # One offload setup for the whole batch, not one per clip.
    pipe.enable_model_cpu_offload()

    for clip in request.get("clips", []):
        output = _output_path(out_dir, clip["id"])
        if _nonempty_file(output):
            results.append(_result(clip, output, True))
            continue

        with Image.open(clip["image"]) as source:
            image = source.convert("RGB").resize(
                (WIDTH, HEIGHT), Image.Resampling.LANCZOS
            )
        generator = torch.Generator(device="cuda").manual_seed(clip["seed"])
        generated = pipe(
            image=image,
            prompt=clip["prompt"],
            height=HEIGHT,
            width=WIDTH,
            num_frames=FRAMES,
            generator=generator,
            output_type="np",
        )
        # Export immediately: an interrupted batch retains earlier MP4s.
        export_to_video(generated.frames[0], str(output), fps=FPS)
        results.append(_result(clip, output, False))
    return results


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--request", required=True)
    parser.add_argument("--out", required=True)
    parser.add_argument("--result", required=True)
    parser.add_argument("--models", default="/mnt/data2t/models")
    args = parser.parse_args(argv)

    with open(args.request) as handle:
        request = json.load(handle)
    out_dir = Path(args.out)
    out_dir.mkdir(parents=True, exist_ok=True)
    clips = _render_batch(request, out_dir, args.models)
    write_result(args.result, clips)
    return 0


if __name__ == "__main__":
    try:
        status = main()
    except Exception:
        traceback.print_exc()
        status = 1
    sys.exit(status)
