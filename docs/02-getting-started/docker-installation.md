# Docker Installation

Running Universal Recovery Engine (URE) in Docker provides reproducible builds, isolated execution sandboxes, and clean sidecar deployment alongside application containers.

## 1. Multi-Stage Zero-CGO `Dockerfile` Pattern

Because `ure` compiles statically with `CGO_ENABLED=0`, the final runtime image requires minimal surface area (e.g., `gcr.io/distroless/static-debian12:nonroot` or `alpine:3.21`):

```dockerfile
# syntax=docker/dockerfile:1
FROM golang:1.24-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ure ./cmd/ure

FROM alpine:3.21
RUN addgroup -S ure && adduser -S -G ure ure \
    && mkdir -p /data/.ure /workspace \
    && chown -R ure:ure /data /workspace
COPY --from=builder /out/ure /usr/local/bin/ure
USER ure
WORKDIR /workspace
ENV URE_STORAGE=/data/.ure
EXPOSE 8420
ENTRYPOINT ["ure"]
CMD ["serve", "--addr", "127.0.0.1:8420"]
```

If using the repository's root `Dockerfile`, build directly:

```bash
docker build -t ure:0.1.0 .
docker run --rm ure:0.1.0 version
```

## 2. Running CLI Commands Against a Bind-Mounted Workspace

Mount both the workspace and storage directory on the **same Docker volume/mount** whenever possible so staging swaps avoid cross-device copies (`EXDEV`):

```bash
docker run --rm \
  -v "$(pwd):/workspace" \
  -e URE_STORAGE=/workspace/.ure \
  ure:0.1.0 init

docker run --rm \
  -v "$(pwd):/workspace" \
  -e URE_STORAGE=/workspace/.ure \
  ure:0.1.0 status --json
```

## 3. Running `ure serve` via Docker Compose

> **Security Warning**: Binding `ure serve` to `0.0.0.0:8420` inside a container exposes it on the container network. Keep the published host port strictly pinned to `127.0.0.1:8420:8420`, supply a strong `URE_API_TOKEN`, and terminate TLS at a reverse proxy or supply `--tls-cert` / `--tls-key` for multi-host access.

```yaml
services:
  ure:
    image: ure:0.1.0
    restart: unless-stopped
    environment:
      URE_STORAGE: /workspace/.ure
      URE_API_TOKEN: "${URE_API_TOKEN:?set strong 32+ byte token}"
    command:
      - serve
      - --addr
      - 0.0.0.0:8420
      - --token-env
      - URE_API_TOKEN
    volumes:
      - app_state:/workspace
    ports:
      - "127.0.0.1:8420:8420"
    healthcheck:
      test: ["CMD", "wget", "-qO-", "http://127.0.0.1:8420/v1/healthz"]
      interval: 15s
      timeout: 3s
      retries: 3

volumes:
  app_state:
```

> **Note**: If using a `distroless` image without `wget`/`curl`, configure health probes from an external orchestrator (Kubernetes `httpGet` on `/v1/healthz`) instead of shell `CMD`.

## 4. Container Permissions & Volume Ownership

When bind-mounting host directories on Linux, match the container UID/GID (`--user "$(id -u):$(id -g)"`) so restored files preserve expected host ownership.

## Related Documents

- [Docker Integration Guide](../06-integrations/docker.md)
- [Docker Deployment Example](../12-examples/docker-deployment.md)
- [Production Deployment](../09-operations/production-deployment.md)
