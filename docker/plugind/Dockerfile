# Builds plugind, the shared plugin host (plg-5,
# docs/work-board/plugins-plan.md). The build stage is the jarvis-go shape:
# one Go stage, CGO off, a static binary.
#
# CPU-only on purpose, like every other plumbing service here: a plugin
# publishes, enqueues and reads settings — none of it runs a model, and the
# plan forbids a model call from a plugin. So no nvidia runtime, no device
# requests, no NVIDIA_VISIBLE_DEVICES in the compose block.
#
# The runtime stage is debian:trixie-slim with ca-certificates only: the
# binary talks to rabbitmq, redis and the Discord API over TLS and needs no
# shell tooling. The container runs as the host's 'agent' uid/gid (1001) so
# the mounted data dir and settings.json are writable by it.
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/plugind ./cmd/plugind

FROM debian:trixie-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates \
 && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/plugind /usr/local/bin/plugind
# uid/gid of the 'agent' user on the host: mounted host dirs are agent-owned.
USER 1001:1001
ENTRYPOINT ["/usr/local/bin/plugind"]