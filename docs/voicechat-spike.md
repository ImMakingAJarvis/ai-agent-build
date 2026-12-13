# VoiceChat spike (vc-1, 2026-12-12)

Card vc-1 of the VoiceChat call-engine plan. No production change.

**Verdict: NO-GO for now (not proven).** The server builds, loads and runs
on the 4090 in 14.6 GB, but in the test it never heard the input: the
output was digital silence and the user transcript was the same constant
for three different inputs. No tool call was observed. vc-2 / vc-5 stay
parked until this is resolved (see "What to try next").

## 1. License

`LICENSE` in the HF repo `nvidia/NVIDIA-NemotronLabs-VoiceChat-11B` and the
card (`license: openmdw-1.1`, ungated): **OpenMDW-1.1**. It grants
permission "to deal in the Model Materials without restriction", with no
field-of-use or non-commercial clause; obligations are to keep the licence
and notices if you redistribute, and patent-suit termination. Personal use
is allowed. The model is not gated. (NeMo-Speech.cpp itself carries its own
`LICENSE`/`NOTICE` in the repo; not audited here.)

## 2. Serving path

Tried (a) NeMo-Speech.cpp (`nemo-speech serve`), profile `q4_k_m`. Findings:

- `convert_model.py` offers only `q4_k_m` (default), `nvfp4` and `bf16`.
  There is **no Q8 LLM profile** (perception is Q8_0 in all). NVFP4 needs a
  Blackwell GPU; bf16 puts the 9B backbone at ~18 GB plus ~4 GB of
  perception/codec/TTS, which does not fit 24 GB with KV. So Q4_K_M is the
  only profile that fits a 4090.
- Converted bundle (`models/voicechat-q4km`, 11.1 GB on disk): LLM 6.5 GB,
  llm_aux 2.3 GB, codec 0.8 GB (f32), perception 0.7 GB, EarTTS 0.7 GB.
  Conversion took ~6 min on CPU, needed the HF snapshot of VoiceChat-11B
  plus `nvidia/NVIDIA-Nemotron-Nano-9B-v2` (tokenizer/base) pulled
  automatically.
- (b) TensorRT-Model-Connect FP8, (c) the NVFP4 community checkpoint and
  (d) bf16 offload were **not tried** (a loaded but deaf, see below).

Protocol (docs/api.md, docs/s2s/clients.md in NeMo-Speech.cpp):

- WebSocket `/v1/realtime` (alias `/realtime`), readiness
  `GET /v1/realtime/health`, `GET /v1/models` lists `nemotron-voicechat`.
- Server sends `session.created`; client sends `session.update`
  (`audio.input.format` = `{"type":"audio/pcm","rate":16000..48000}`,
  `audio.output.format` = `pcm16` — output is always 24 kHz mono PCM16,
  80 ms `response.output_audio.delta` packets, base64), `instructions`,
  `tools`. Input is binary LE PCM16 frames or base64
  `input_audio_buffer.append`. Full duplex: the server emits audio
  continuously (silence when it has nothing to say) and advances in 160 ms
  steps, so it must be fed audio (or silence) in real time. End with
  `session.close` → `session.end` stats.
- Events: `input_audio_buffer.speech_started/stopped`,
  `conversation.item.input_audio_transcription.*`,
  `response.output_audio_transcript.*`, `response.done`, `error`.
- Tools: OpenAI Realtime shape in `session.update.tools`
  (`name`, `description`, `parameters` JSON schema, optional
  `ack_messages`). A call arrives as
  `response.function_call_arguments.done` (`call_id`, `name`, JSON
  `arguments`); reply on the same socket with `conversation.item.create`
  `{item:{type:"function_call_output", call_id, output}}`.
- Auth: `--api-key`, TLS flags; default bind is loopback.

## 3. Test run

Build (throwaway, nothing installed on the host):

```bash
git clone https://github.com/NVIDIA/NeMo-Speech.cpp src && (cd src && git submodule update --init --recursive)
docker run --rm -v $PWD/src:/work -v $PWD/build.sh:/build.sh:ro \
  nvcr.io/nvidia/cuda:13.0.0-devel-ubuntu24.04 bash /build.sh
```

`build.sh` = apt (g++-13, ninja, cmake, libsentencepiece-dev, libssl-dev)
then `cmake -G Ninja -S /work -B /work/build-vc -DGGML_CUDA=ON
-DCMAKE_CUDA_ARCHITECTURES=89 -DNEMO_SPEECH_GGML_PATCHED=ON
-DNEMO_SPEECH_BUILD_HTTP=ON -DNEMO_SPEECH_BUILD_S2S=ON
-DNEMO_SPEECH_BUILD_SPEECHLM=ON -DNEMO_SPEECH_BUILD_GRPC=OFF` (about 4 min).
(The repo's own `docker/Dockerfile --target runtime` build failed to start
on this host; the manual build above is what ran.)

Convert (host venv, `pip install -r requirements.txt`):
`python convert_model.py nvidia/NVIDIA-NemotronLabs-VoiceChat-11B --outfile models/voicechat-q4km`.

Serve (inside the voice window, container on the CUDA 13 devel image,
`apt-get install libsentencepiece0 libssl3` at start):

```bash
nemo-speech serve --s2s-model-dir /models --s2s-max-streams 1 --host 0.0.0.0 --port 8080
```

Window: `VOICE_CALL_ENGINE=brain jarvis-swap out --voice --force`. Notes
for whoever repeats this:

- `VOICE_CALL_ENGINE=brain` does **not** mean "nothing else starts": it
  starts the `engine-voice` compose service (the 27B call engine). It was
  stopped by hand right after the window opened, before the spike server
  started. `moshi` would start Moshi instead. A spike-friendly option
  (a window that starts nothing) does not exist yet.
- Without `--force`, `out --voice` refuses with "no local round is
  running — manual run"; with a local round in flight it refuses until
  that round ends (it waited ~3 min for ELR-79 here).
- `jarvis-swap in` takes no `--force`. After `in`: brain `/health` 200.

Measured:

| | |
|---|---|
| VRAM idle→loaded (weights + KV, one stream) | 944 MiB → 14.5 GiB; peak during sessions **14.6 GiB** (≈13.7 GiB for the server) |
| Load time (cached files) | health 200 after ~15 s |
| GPU load while streaming | ~20-33 % util, container ~21 % of one CPU core: well inside real time (RTF estimated ≲ 0.3; the server was paced to 1.0 by the feed, not measured as a pure RTF) |
| First audio | first output packet 0.1 s after `session.updated` — but it is silence |
| Tool call `send_to_brain(text)` | **not observed** |

The failure: with `tool_call`, `turn_taking` (both from the HF repo; the
user channel = ch0) and a 16 kHz copy, at 16/24 kHz, binary frames, with
and without custom instructions/tools, the output audio was exactly 0.0
for the whole session and the only transcript event, emitted at
`session.close`, was the constant `"What?"`. The first try fed the
stereo file (mixed agent+user) via the reference client with the same
result. The server reported 332 inference steps for 53 s of audio, so the
pipeline runs; its output just does not react to the audio.

## 4. Go / no-go

No-go on this evidence. Not a licence or VRAM problem: VRAM is fine
(14.6 GB, ~9 GB headroom). What to try next, in this order:

1. Confirm whether it is our build/conversion (CUDA 13 + sm_89 +
   `NEMO_SPEECH_GGML_PATCHED`, Q4_K_M LLM) rather than the model: run the
   official `docker/Dockerfile` build once it works here, or the CPU
   build, on the same input; check the NeMo-Speech.cpp issues for a 4090
   report; look at PR #21's test for an expected transcript on a known
   WAV.
2. Try the `dabsLabs` NVFP4 checkpoint and TensorRT-Model-Connect FP8
   (not tried). A 4090 has FP8 but no FP4 tensor cores.
3. Only if one of those transcribes the sample correctly, re-run the
   `send_to_brain` tool test and unpark vc-2 / vc-5.

Artifacts (not in the repo): `/mnt/ssd1t/vc-spike` (`src/`, `models/`,
`run/probe.py` = the timing client, `run/start.sh`, `run/serve.sh`).
