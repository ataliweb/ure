# Docker Installation

Running Universal Recovery Engine (URE) in Docker provides reproducible builds, isolated execution sandboxes, and clean sidecar deployment alongside application containers.

## 1. Multi-Stage Zero-CGO `Dockerfile` Pattern

Because `ure` compiles statically with `CGO_ENABLED=0`, the final runtime image requires minimal surface area (e.g., `gcr.io/distroless/static-debian12:nonroot` or `alpine:3.21`):

```dockerfile
# syntax=docker/dockerfile:1
FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ure ./cmd/ure

FROM alpine:3.21
RUN addgroup -S -g 10001 ure && adduser -S -D -H -u 10001 -G ure ure \
    && mkdir -p /data/.ure \
    && chown -R ure:ure /data
COPY --from=builder /out/ure /usr/local/bin/ure
USER ure
WORKDIR /data
ENV URE_STORAGE=/data/.ure HOME=/data
VOLUME ["/data"]
EXPOSE 8420
ENTRYPOINT ["ure"]
CMD ["serve", "--init", "--addr", "0.0.0.0:8420"]
```

If using the repository's root `Dockerfile`, build directly:

```bash
docker build -t ure:0.1.0 .
docker run --rm ure:0.1.0 version

# Without arguments the image creates a missing workspace in /data and serves the API.
# Set URE_PASSPHRASE as well to have the new workspace encrypted (aes-256-gcm).
# Publish the port on the host loopback only.
docker run -d -p 127.0.0.1:8420:8420 -v ure_data:/data -e URE_API_TOKEN ure:0.1.0
```

## 2. Running CLI Commands Against a Bind-Mounted Workspace

The container runs as UID `10001`, which normally cannot write to a directory of your host user. Run it with your own UID and GID, so that restored files also keep the ownership you expect:

```bash
docker run --rm --user "$(id -u):$(id -g)" \
  -v "$(pwd):/workspace" \
  -e URE_STORAGE=/workspace/.ure \
  ure:0.1.0 init

docker run --rm --user "$(id -u):$(id -g)" \
  -v "$(pwd):/workspace" \
  -e URE_STORAGE=/workspace/.ure \
  ure:0.1.0 status --json
```

The storage directory does not have to be on the same mount as the data: URE copies every restored file next to its target and renames it there.

## 3. Running `ure serve` via Docker Compose

> **Security Warning**: Binding `ure serve` to `0.0.0.0:8420` inside a container exposes it on the container network. Keep the published host port strictly pinned to `127.0.0.1:8420:8420`, supply a strong `URE_API_TOKEN`, and terminate TLS at a reverse proxy or supply `--tls-cert` / `--tls-key` for multi-host access.

```yaml
services:
  ure:
    image: ure:0.1.0
    restart: unless-stopped
    environment:
      URE_STORAGE: /data/.ure
      URE_API_TOKEN: "${URE_API_TOKEN:?set strong 32+ byte token}"
    command:
      - serve
      - --init
      - --addr
      - 0.0.0.0:8420
      - --token-env
      - URE_API_TOKEN
    volumes:
      - app_state:/data # the only path in the image that UID 10001 can write to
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

Docker gives a new named volume the ownership of the directory it is mounted on. In the image only `/data` belongs to UID `10001`; a named volume at any other path belongs to root, and `ure` fails with a permission error. Mount named volumes at `/data`, or change their owner once:

```bash
docker run --rm --user 0 --entrypoint chown -v my_volume:/mnt ure:0.1.0 -R 10001:10001 /mnt
```

For bind mounts use `--user` as shown in section 2.

## Related Documents

- [Docker Integration Guide](../06-integrations/docker.md)
- [Docker Deployment Example](../12-examples/docker-deployment.md)
- [Production Deployment](../09-operations/production-deployment.md)
