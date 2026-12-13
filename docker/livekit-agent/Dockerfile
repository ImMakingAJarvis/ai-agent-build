# LiveKit voice agent (card livekit-4 of the LiveKit voice plan).
# livekit-agents pinned to the newest 1.6.x (1.6.10): the AgentSession /
# Agent / function_tool / turn_handling API this script uses is that
# version's; a 1.7+ bump changes the turn-detection API (the
# turn-detector plugin is deprecated there in favour of
# livekit.agents.inference.TurnDetector).
# httpx is named explicitly: the two function tools POST to
# jarvis-voice's /tools/{name} endpoints with it.
FROM python:3.12-slim
WORKDIR /opt/livekit-agent
# The agent script + the persona prompt files it reads at startup
# (scripts/voice_prompts/, shared with scripts/voice_service.py).
COPY scripts/livekit_agent.py scripts/
COPY scripts/voice_prompts/ scripts/voice_prompts/
RUN pip install --no-cache-dir \
    "livekit-agents[openai,silero,turn-detector]==1.6.10" httpx
# Turn-detector weights (multilingual + english ONNX + languages.json from
# the livekit/turn-detector HF repo) downloaded at build time into a fixed
# HF_HOME; the silero VAD onnx ships inside livekit-plugins-silero. The
# runtime user (1001) reads them with local_files_only=True, so the cache
# is chowned to it — the turn detector must never hit the network.
ENV HF_HOME=/opt/livekit-agent/models
RUN python3 scripts/livekit_agent.py download-files \
 && chown -R 1001:1001 /opt/livekit-agent/models
USER 1001:1001
# No ENTRYPOINT: docker-compose.yml passes the full command
# ("python3 scripts/livekit_agent.py start"), matching docker/voice.