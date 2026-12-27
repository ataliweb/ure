# Linux Installation

This guide covers building, installing, verifying, and optionally running Universal Recovery Engine (URE) as a `systemd` loopback daemon on Linux (`amd64` and `arm64`).

## 1. Install Go 1.26+ (if building from source)

Verify if Go 1.26+ is installed:

```bash
go version
```

If absent or older than `1.26`, install the official archive for your architecture (example for `linux-amd64`):

```bash
curl -LO https://go.dev/dl/go1.26.12.linux-amd64.tar.gz
sudo rm -rf /usr/local/go
sudo tar -C /usr/local -xzf go1.26.12.linux-amd64.tar.gz
export PATH="/usr/local/go/bin:${PATH}"
go version
```

*(Verify the SHA-256 checksum from `https://go.dev/dl/` before extracting in production environments.)*

## 2. Build the Zero-CGO Static Binary

```bash
git clone https://github.com/universal-recovery-engine/ure.git
cd ure
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/ure ./cmd/ure
```

Confirm static linking (`ldd` reports `not a dynamic executable`):

```bash
file bin/ure
ldd bin/ure || true
```

## 3. Install System-Wide

```bash
sudo install -m 0755 bin/ure /usr/local/bin/ure
ure version
```

## 4. Install a Pre-Built Release Instead (Optional)

`SHA256SUMS.txt` lists the archives, so verify the archive before unpacking it (use `arm64` on ARM):

```bash
VERSION=0.1.0
NAME=ure_${VERSION}_linux_amd64
BASE=https://github.com/universal-recovery-engine/ure/releases/download/v${VERSION}
curl -fLO "$BASE/$NAME.tar.gz" -fLO "$BASE/SHA256SUMS.txt" -fLO "$BASE/SHA256SUMS.txt.sigstore.json"

sha256sum -c SHA256SUMS.txt --ignore-missing   # must print "$NAME.tar.gz: OK"
tar -xzf "$NAME.tar.gz"
sudo install -m 0755 "$NAME/ure" /usr/local/bin/ure
ure version
```

To check who built the release, also verify the signature of the checksum file with [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) 3 or newer:

```bash
cosign verify-blob SHA256SUMS.txt --bundle SHA256SUMS.txt.sigstore.json \
  --certificate-identity-regexp '^https://github\.com/universal-recovery-engine/ure/\.github/workflows/release\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## 5. Run `ure serve` as a Least-Privilege `systemd` Service

Create a dedicated system user and workspace directory:

```bash
sudo useradd --system --home-dir /var/lib/ure --shell /usr/sbin/nologin ure
sudo install -d -o ure -g ure -m 0700 /var/lib/ure/workspace
sudo -u ure ure init --storage /var/lib/ure/workspace
```

Create `/etc/systemd/system/ure.service`:

```ini
[Unit]
Description=Universal Recovery Engine HTTP REST v1 Daemon
After=network.target

[Service]
Type=simple
User=ure
Group=ure
Environment=URE_STORAGE=/var/lib/ure/workspace
ExecStart=/usr/local/bin/ure serve --addr 127.0.0.1:8420 --token-env URE_API_TOKEN
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ReadWritePaths=/var/lib/ure/workspace

[Install]
WantedBy=multi-user.target
```

> **Note**: If `URE_API_TOKEN` is omitted, URE auto-generates a `0600` 256-bit hex Bearer token at `/var/lib/ure/workspace/api.token`. Grant `ReadWritePaths` to every registered resource directory that URE must restore into.

Enable and probe liveness:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now ure
curl -fsS http://127.0.0.1:8420/v1/healthz
```

Expected response:

```json
{"ok":true}
```

## 6. Cross-Compilation for `arm64`

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o bin/ure-linux-arm64 ./cmd/ure
```

## Troubleshooting

- **Permission denied restoring files**: Ensure the `ure` service user owns or has write access to target directories and `ReadWritePaths` includes them.
- **Exit code `7` (`ERR_LOCKED`)**: Another mutating `ure` process holds `<storage>/workspace.lock`. Inspect active processes or run `ure doctor` if a process crashed unexpectedly.
