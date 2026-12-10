# Builds the event-loop runtime (card ELR-7). The build stage is the shared
# Go build from docker/jarvis-go/Dockerfile, extended to build both
# cmd/loopd and cmd/loopctl, and — since card ELR-133 (M4.9d) — the four
# jarvis CLIs a loop task calls (jarvis-board, jarvis-discord,
# jarvis-kanban; jarvis-notes is the Python script scripts/jarvis-notes,
# copied, not built). The final stage stays on the Go image instead of
# debian:trixie-slim and adds git and the gh CLI: later cards run builds
# and tests inside this container. bash, jq and python3 (ELR-133) carry
# the hook scripts and jarvis-notes.
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/loopd ./cmd/loopd \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/loopctl ./cmd/loopctl \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/jarvis-board ./cmd/jarvis-board \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/jarvis-discord ./cmd/jarvis-discord \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/jarvis-kanban ./cmd/jarvis-kanban

FROM golang:1.26
# git and gh: the runtime runs git, builds and tests inside the container.
# bash, jq, python3 (card ELR-133, M4.9d): the hook scripts and the
# jarvis-notes Python script run inside the container.
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates git gh bash jq python3 \
 && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/loopd /usr/local/bin/loopd
COPY --from=build /out/loopctl /usr/local/bin/loopctl
COPY --from=build /out/jarvis-board /usr/local/bin/jarvis-board
COPY --from=build /out/jarvis-discord /usr/local/bin/jarvis-discord
COPY --from=build /out/jarvis-kanban /usr/local/bin/jarvis-kanban
# jarvis-notes is a Python script, not a cmd/ binary (card ELR-133).
COPY scripts/jarvis-notes /usr/local/bin/jarvis-notes
RUN chmod +x /usr/local/bin/jarvis-notes
# The runtime instruction files (card ELR-130 / L1.11 gate fix): the
# review loop loads runtime/instructions/review.md from the daemon's
# workdir (/opt/jarvis), so the image must carry it.
COPY runtime/instructions /opt/jarvis/runtime/instructions/
# The repo's hook scripts (card ELR-133), copied to /opt/jarvis/scripts.
# /opt/jarvis is the workdir, so `bash scripts/<hook>.sh` and the hooks'
# own relative notes/ paths resolve against the mounted notes dir.
COPY scripts/*-hook.sh /opt/jarvis/scripts/
WORKDIR /opt/jarvis
# uid/gid of the 'agent' user on the host: mounted host dirs are agent-owned.
USER 1001:1001
ENTRYPOINT ["loopd"]
