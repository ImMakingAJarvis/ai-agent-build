# VoiceChat — NVIDIA NemotronLabs VoiceChat 11B, a full-duplex
# speech-to-speech model with tool calling (the "voicechat" voice-call
# engine, VOICE_CALL_ENGINE=voicechat; specs/voicechat.md).
#
# Served by NVIDIA/NeMo-Speech.cpp (`nemo-speech serve`, ggml + CUDA), the
# path the vc-1 spike built and ran on the 4090 (vc-1 spike):
# the q4_k_m profile is the only one that fits 24 GB (bundle 11.1 GB, 14.6 GB
# VRAM loaded). Like moshi it only runs inside a voice swap window — the
# compose service is profile-gated ("voice") and never starts on its own.
#
# The image holds the binary only. Weights live in the host volume
# /opt/jarvis-voicechat/hf (mounted at /root/.cache/huggingface): the HF
# download AND the converted bundle ($HF_HOME/voicechat-q4km). Prefetch
# outside a window — see specs/voicechat.md, "Deploy".
#
# Build stage: CUDA 13 devel, arch 89 (Ada, the 4090), as in the spike.
FROM nvcr.io/nvidia/cuda:13.0.0-devel-ubuntu24.04 AS build
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates git g++-13 cmake ninja-build \
      libsentencepiece-dev libssl-dev \
 && rm -rf /var/lib/apt/lists/*
ARG NEMO_SPEECH_REF=main
RUN git clone https://github.com/NVIDIA/NeMo-Speech.cpp /src \
 && cd /src && git checkout "${NEMO_SPEECH_REF}" \
 && git submodule update --init --recursive
RUN cd /src && CXX=g++-13 cmake -G Ninja -S . -B build-vc \
      -DCMAKE_BUILD_TYPE=Release -DGGML_CUDA=ON -DCMAKE_CUDA_ARCHITECTURES=89 \
      -DNEMO_SPEECH_GGML_PATCHED=ON -DNEMO_SPEECH_BUILD_HTTP=ON \
      -DNEMO_SPEECH_BUILD_S2S=ON -DNEMO_SPEECH_BUILD_SPEECHLM=ON \
      -DNEMO_SPEECH_BUILD_GRPC=OFF \
 && cmake --build build-vc -j"$(nproc)"

FROM nvcr.io/nvidia/cuda:13.0.0-runtime-ubuntu24.04
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl libsentencepiece0 libssl3t64 libgomp1 \
 && rm -rf /var/lib/apt/lists/*
COPY --from=build /src/build-vc/bin/ /opt/nemo-speech/bin/
COPY docker/voicechat/entrypoint.sh /entrypoint.sh
ENV PATH=/opt/nemo-speech/bin:$PATH
WORKDIR /app
# Protocol: WebSocket /v1/realtime, readiness GET /v1/realtime/health.
ENTRYPOINT ["bash", "/entrypoint.sh"]
