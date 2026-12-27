# The planner engine: tandem.cpp (a llama.cpp fork) serving DeepSeek-V4.1-Flash
# with its experts streamed from RAM and NVMe (specs/engine-tandem-planner.md).
#
# Built here from the pinned commit, not copied from the host: the host's glibc
# (2.43) is newer than any CUDA base image's. The fork's prebuilt binaries and
# tandem-run.py (it downloads models) are not used. Build it with the brain up:
#
#   docker compose --profile planner build planner-engine
FROM nvidia/cuda:13.1.0-devel-ubuntu24.04 AS build
ARG TANDEM_COMMIT=b22c7816ae031456c0d6879bf46075822ae67af5
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates cmake git \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /src
# A commit id names its content, so fetching exactly it is the pin.
RUN git init -q . \
 && git remote add origin https://github.com/ewhacc/tandem.cpp \
 && git fetch -q --depth 1 origin "$TANDEM_COMMIT" \
 && git checkout -q FETCH_HEAD \
 && test "$(git rev-parse HEAD)" = "$TANDEM_COMMIT"
RUN cmake -B build -DGGML_CUDA=ON -DCMAKE_CUDA_ARCHITECTURES=89 -DCMAKE_BUILD_TYPE=Release \
      -DLLAMA_CURL=OFF -DLLAMA_USE_PREBUILT_UI=OFF -DBUILD_SHARED_LIBS=OFF \
 && cmake --build build -j 10 --target llama-server tandem-server

FROM nvidia/cuda:13.1.0-runtime-ubuntu24.04
RUN apt-get update \
 && apt-get install -y --no-install-recommends curl libgomp1 \
 && rm -rf /var/lib/apt/lists/*
COPY --from=build /src/build/bin/tandem-server /usr/local/bin/tandem-server
COPY docker/planner-engine/entrypoint.sh /usr/local/bin/entrypoint.sh
USER 1001:1001
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
