# syntax=docker/dockerfile:1.7

# ---------------------------------------------------------------------------
# Stage 1: Static Zero-CGO Build
# ---------------------------------------------------------------------------
FROM golang:1.26-alpine AS builder

# BuildKit sets these to the platform of the image; a default value here would override it.
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=0.1.0
ARG COMMIT=dev
ARG BUILD_DATE=unknown

RUN apk add --no-cache ca-certificates git tzdata

WORKDIR /src

COPY go.mod go.sum* ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY pkg/ ./pkg/

RUN CGO_ENABLED=0 GOOS="${TARGETOS}" GOARCH="${TARGETARCH}" \
    go build -trimpath \
    -ldflags="-s -w -X 'github.com/universal-recovery-engine/ure/internal/version.Version=${VERSION}' -X 'github.com/universal-recovery-engine/ure/internal/version.Commit=${COMMIT}' -X 'github.com/universal-recovery-engine/ure/internal/version.BuildDate=${BUILD_DATE}'" \
    -o /out/ure ./cmd/ure

RUN mkdir -p /out/data/.ure && chmod 0700 /out/data/.ure

# ---------------------------------------------------------------------------
# Stage 2: Minimal Hardened Non-Root Runtime
# ---------------------------------------------------------------------------
FROM alpine:3.21 AS runtime

LABEL org.opencontainers.image.title="Universal Recovery Engine (URE)" \
      org.opencontainers.image.description="Deterministic state capture, Merkle-CDC deduplication, crash-safe WAIJ atomic recovery, distributed sagas, and AI agent MCP guardrails." \
      org.opencontainers.image.licenses="Apache-2.0"

RUN apk add --no-cache ca-certificates tzdata wget && \
    addgroup -S -g 10001 ure && \
    adduser -S -D -H -u 10001 -G ure -s /sbin/nologin ure

COPY --from=builder /out/ure /usr/local/bin/ure
COPY --from=builder --chown=ure:ure /out/data /data

WORKDIR /data
ENV URE_STORAGE=/data/.ure \
    HOME=/data

VOLUME ["/data"]
EXPOSE 8420

USER ure:ure

HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 \
    CMD wget -qO- http://127.0.0.1:8420/v1/healthz >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/ure"]
# Inside a container loopback is unreachable from outside, so listen on all interfaces and
# publish the port on the host loopback only: docker run -p 127.0.0.1:8420:8420 ...
CMD ["serve", "--init", "--addr", "0.0.0.0:8420"]
