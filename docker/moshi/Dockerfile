# Moshi — Kyutai's full-duplex speech-to-speech conversational model
# (the default voice-call engine, docs/voice-call.md, specs/moshi.md).
#
# 7B-parameter temporal transformer + the Mimi streaming audio codec
# (24 kHz in/out, 80 ms frames, ~160 ms theoretical latency). bf16 wants
# ~16-18 GB of VRAM, so the container only runs inside a voice swap
# window (the brain is stopped first by `jarvis-swap out --voice`): the
# compose service is profile-gated ("voice") and never starts on its own.
#
# moshi 0.2.13 from PyPI — the same release as the kyutai-labs/moshi repo
# HEAD of 2026-11-29. torch comes from the cu126 wheel index ON PURPOSE:
# a plain `pip install moshi` pulls the CPU build of torch and the 4090
# goes unused. (The cu124 index tops out at torch 2.6.0; 2.7.1 is cu126.
# moshi pins torch <2.10,>=2.2.0, so 2.7.1+cu126 satisfies it.) The
# torch wheel is self-contained (bundles its nvidia-* runtimes), so the
# 12.4.1 base image only provides python 3.10 + the CUDA userland —
# the host driver (595.x) is well ahead of cu126's minimum. Python 3.10
# (ubuntu 22.04) is inside moshi's supported range (>=3.10,<3.15).
#
# The model (~15 GB) and the web UI (dist.tgz, ~MBs) download from Hugging
# Face on first start into the /opt/jarvis-moshi/hf volume (compose); the
# first window pays for the download, later ones only for the load.
#
# Protocol (the /api/chat WebSocket): the server first sends b"\x00";
# then binary frames both ways — b"\x01" + raw opus packets (24 kHz mono,
# encoded with sphn, the same codec path as Moshi's own clients) and,
# server → client only, b"\x02" + UTF-8 (Moshi's inner-monologue text
# tokens). One conversation at a time (a server-side lock).
FROM nvidia/cuda:12.4.1-cudnn-runtime-ubuntu22.04

RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl python3 python3-pip \
 && rm -rf /var/lib/apt/lists/*

# No --break-system-packages: ubuntu 22.04's pip (22.0.x) predates the
# flag (PEP 668) and 22.04 is not externally managed anyway.
RUN pip3 install --no-cache-dir \
      torch==2.7.1 --index-url https://download.pytorch.org/whl/cu126 \
 && pip3 install --no-cache-dir moshi==0.2.13

WORKDIR /app
# HF_REPO selects the voice (kyutai/moshiko-pytorch-bf16 = Moshiko, the
# default, male; kyutai/moshika-pytorch-bf16 = Moshika, female). --static
# unset: the server fetches kyutai/moshi-artifacts' dist.tgz (the built
# web client, in-browser echo cancellation) into the HF cache.
ENTRYPOINT ["bash", "-c", "exec python3 -m moshi.server --host 0.0.0.0 --port 8998 --hf-repo ${HF_REPO:-kyutai/moshiko-pytorch-bf16}"]
