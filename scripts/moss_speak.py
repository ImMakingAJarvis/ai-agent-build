#!/usr/bin/env python3
"""Generate a MOSS voice-design or voice-cloning batch in one process.

The request and output handling are deliberately independent of torch so a
retry can inspect or plan a batch without importing the model libraries.
"""

import argparse
import json
import os
import sys
import traceback
from pathlib import Path

# Local checkpoints are required; never let transformers try the network.
os.environ["HF_HUB_OFFLINE"] = "1"


_MODEL_NAMES = {
    "voice": ("MOSS-VoiceGenerator", "MOSS-Voice-Generator", "moss-voice-generator"),
    "tts": ("MOSS-TTS-8B", "MOSS-TTS", "moss-tts-8b"),
    "codec": ("MOSS-Audio-Tokenizer", "moss-audio-tokenizer"),
}


def validate_request(request):
    """Validate the JSON request shape, returning the request unchanged."""
    if not isinstance(request, dict):
        raise ValueError("request must be a JSON object")
    mode = request.get("mode")
    if mode not in ("design", "speak"):
        raise ValueError("mode must be 'design' or 'speak'")

    if mode == "design":
        if not isinstance(request.get("text"), str) or not request["text"]:
            raise ValueError("design requires non-empty text")
        if not isinstance(request.get("instruction"), str):
            raise ValueError("design requires an instruction string")
        count = request.get("count")
        if isinstance(count, bool) or not isinstance(count, int) or count < 1:
            raise ValueError("design requires a positive integer count")
        return request

    voice_wav = request.get("voice_wav")
    if not isinstance(voice_wav, str) or not voice_wav:
        raise ValueError("speak requires a non-empty voice_wav")
    lines = request.get("lines")
    if not isinstance(lines, list):
        raise ValueError("speak requires a lines list")
    for line in lines:
        if not isinstance(line, dict):
            raise ValueError("each line must be an object")
        if not isinstance(line.get("id"), str) or not line["id"]:
            raise ValueError("each line requires a non-empty id")
        if not isinstance(line.get("text"), str):
            raise ValueError("each line requires a text string")
    return request


def _all_jobs(request, out_dir):
    """Return every planned job, including jobs whose output already exists."""
    validate_request(request)
    out_dir = Path(out_dir)
    if request["mode"] == "design":
        jobs = []
        for n in range(1, request["count"] + 1):
            name = f"voice-{n}"
            jobs.append((name, f"{name}.wav", request["text"], 1000 + n))
        return jobs

    jobs = []
    for line in request["lines"]:
        jobs.append((line["id"], f"{line['id']}.wav", line["text"], 0))
    return jobs


def _existing_output(out_dir, filename):
    path = Path(out_dir) / filename
    return path.is_file() and path.stat().st_size > 0


def plan_jobs(request, out_dir):
    """Return (id, filename, text, seed) tuples for outputs still to run.

    A non-empty existing WAV is skipped; a zero-byte file is retried.
    """
    out_dir = Path(out_dir)
    return [
        job for job in _all_jobs(request, out_dir)
        if not _existing_output(out_dir, job[1])
    ]


def _model_path(models_root, kind):
    root = Path(models_root)
    for name in _MODEL_NAMES[kind]:
        candidate = root / name
        if candidate.exists():
            return str(candidate)
    # Keep the canonical name in the error if no local checkpoint is present.
    return str(root / _MODEL_NAMES[kind][0])


def load_models(models_root):
    """Load MOSS models and processors, importing heavy libraries lazily."""
    os.environ["HF_HUB_OFFLINE"] = "1"
    import torch
    from transformers import AutoModel, AutoProcessor

    device = "cuda" if torch.cuda.is_available() else "cpu"

    def load_model(path):
        return AutoModel.from_pretrained(
            path,
            trust_remote_code=True,
            torch_dtype=torch.bfloat16,
            attn_implementation="sdpa",
        ).to(device)

    voice_path = _model_path(models_root, "voice")
    tts_path = _model_path(models_root, "tts")
    codec_path = _model_path(models_root, "codec")

    voice_model = load_model(voice_path)
    voice_model.eval()
    voice_processor = AutoProcessor.from_pretrained(
        voice_path, trust_remote_code=True, normalize_inputs=True
    )

    tts_model = load_model(tts_path)
    tts_model.eval()
    tts_processor = AutoProcessor.from_pretrained(
        tts_path, trust_remote_code=True
    )

    codec_model = load_model(codec_path)
    codec_model.eval()
    # Both generation paths use the same MOSS audio codec.
    voice_processor.audio_tokenizer = codec_model
    tts_processor.audio_tokenizer = codec_model

    return {
        "device": device,
        "torch": torch,
        "voice_model": voice_model,
        "voice_processor": voice_processor,
        "tts_model": tts_model,
        "tts_processor": tts_processor,
        "codec": codec_model,
    }


def _audio_seconds(path):
    """Return WAV duration using soundfile, with a stdlib wave fallback."""
    try:
        import soundfile as sf
    except ImportError:
        sf = None
    if sf is not None:
        try:
            with sf.SoundFile(str(path)) as audio:
                return float(audio.frames) / float(audio.samplerate)
        except Exception:
            # Some WAV encodings are not understood by soundfile; wave can
            # still measure their PCM frame count.
            pass

    import wave
    with wave.open(str(path), "rb") as audio:
        return float(audio.getnframes()) / float(audio.getframerate())


def _save_audio(path, audio, sample_rate):
    """Save a MOSS audio tensor as a WAV file."""
    import torchaudio

    if hasattr(audio, "unsqueeze"):
        audio = audio.unsqueeze(0)
    torchaudio.save(str(path), audio, sample_rate)


def _generate_one(models, request, job, out_dir):
    """Generate one planned job and save it below out_dir."""
    torch = models["torch"]
    job_id, filename, text, seed = job
    torch.manual_seed(seed)
    if torch.cuda.is_available():
        torch.cuda.manual_seed_all(seed)

    if request["mode"] == "design":
        model = models["voice_model"]
        processor = models["voice_processor"]
        message = processor.build_user_message(
            text=text, instruction=request["instruction"]
        )
        generate_kwargs = {}
    else:
        model = models["tts_model"]
        processor = models["tts_processor"]
        message = processor.build_user_message(
            text=text, reference=[request["voice_wav"]]
        )
        generate_kwargs = {"max_new_tokens": 4096}

    batch = processor([[message]], mode="generation")
    device = models["device"]
    input_ids = batch["input_ids"].to(device)
    attention_mask = batch["attention_mask"].to(device)
    with torch.no_grad():
        outputs = model.generate(
            input_ids=input_ids,
            attention_mask=attention_mask,
            **generate_kwargs,
        )
    messages = list(processor.decode(outputs))
    if not messages:
        raise RuntimeError(f"MOSS returned no audio for {job_id}")
    audio = messages[0].audio_codes_list[0]
    sample_rate = processor.model_config.sampling_rate
    _save_audio(Path(out_dir) / filename, audio, sample_rate)


def write_result(result_path, mode, files):
    """Write the batch result JSON, creating its parent directory if needed."""
    result_path = Path(result_path)
    result_path.parent.mkdir(parents=True, exist_ok=True)
    document = {"mode": mode, "files": list(files)}
    with result_path.open("w", encoding="utf-8") as handle:
        json.dump(document, handle, indent=2)
        handle.write("\n")


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--request", required=True)
    parser.add_argument("--out", required=True)
    parser.add_argument("--result", required=True)
    parser.add_argument("--models", required=True)
    args = parser.parse_args(argv)

    try:
        with open(args.request, encoding="utf-8") as handle:
            request = json.load(handle)
        validate_request(request)
        out_dir = Path(args.out)
        out_dir.mkdir(parents=True, exist_ok=True)

        all_jobs = _all_jobs(request, out_dir)
        pending = plan_jobs(request, out_dir)
        previously_existing = {
            job[1] for job in all_jobs if _existing_output(out_dir, job[1])
        }

        if pending:
            models = load_models(args.models)
            for job in pending:
                _generate_one(models, request, job, out_dir)

        files = []
        for job in all_jobs:
            path = out_dir / job[1]
            if not _existing_output(out_dir, job[1]):
                raise RuntimeError(f"missing or empty output: {path}")
            files.append({
                "id": job[0],
                "file": job[1],
                "seconds": _audio_seconds(path),
                "skipped": job[1] in previously_existing,
            })
        write_result(args.result, request["mode"], files)
        return 0
    except Exception:
        traceback.print_exc()
        return 1


if __name__ == "__main__":
    sys.exit(main())
