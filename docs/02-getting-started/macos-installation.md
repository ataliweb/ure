# macOS Installation

Universal Recovery Engine (URE) builds natively as a Zero-CGO static binary on both Apple Silicon (`arm64`) and Intel (`amd64`) macOS hosts without requiring Xcode Command Line Tools C compilers for the Go build itself.

## 1. Prerequisites

- macOS 13 (Ventura) or newer recommended.
- Go `1.26+` (via official `.pkg` from `https://go.dev/dl/` or Homebrew: `brew install go`).

```bash
go version
```

## 2. Build from Source

```bash
git clone https://github.com/universal-recovery-engine/ure.git
cd ure
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/ure ./cmd/ure
```

To cross-compile for the opposite Mac architecture:

```bash
# Apple Silicon (M-series)
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o bin/ure-darwin-arm64 ./cmd/ure

# Intel Mac
CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -trimpath -o bin/ure-darwin-amd64 ./cmd/ure
```

## 3. Install into `/usr/local/bin` (or `/opt/homebrew/bin`)

```bash
sudo install -m 0755 bin/ure /usr/local/bin/ure
ure version
```

To install a pre-built release instead, verify the archive before unpacking it, because `SHA256SUMS.txt` lists the archives (use `amd64` on Intel):

```bash
VERSION=0.1.0
NAME=ure_${VERSION}_darwin_arm64
BASE=https://github.com/universal-recovery-engine/ure/releases/download/v${VERSION}
curl -fLO "$BASE/$NAME.tar.gz" -fLO "$BASE/SHA256SUMS.txt" -fLO "$BASE/SHA256SUMS.txt.sigstore.json"

shasum -a 256 -c SHA256SUMS.txt --ignore-missing   # must print "$NAME.tar.gz: OK"
tar -xzf "$NAME.tar.gz"
sudo install -m 0755 "$NAME/ure" /usr/local/bin/ure
ure version
```

The binaries are not notarized by Apple. If you downloaded the archive with a browser and Gatekeeper blocks `ure`, remove the quarantine attribute after the checksum matched:

```bash
sudo xattr -d com.apple.quarantine /usr/local/bin/ure
```

To check who built the release, also verify the signature of the checksum file with [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) 3 or newer:

```bash
cosign verify-blob SHA256SUMS.txt --bundle SHA256SUMS.txt.sigstore.json \
  --certificate-identity-regexp '^https://github\.com/universal-recovery-engine/ure/\.github/workflows/release\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## 4. APFS & macOS Filesystem Considerations

- **Case-Insensitive Default APFS**: Standard macOS APFS volumes are case-insensitive yet case-preserving. Avoid registering or renaming files that differ only in ASCII case (e.g., `Config.json` vs `config.json`) when sharing manifests between Linux and macOS hosts.
- **Storage Placement**: URE copies every restored file next to its target and renames it there, so each file is replaced atomically whether or not `<storage>` is on the same volume.
- **Full Disk Access**: If running `ure` against protected macOS directories (`~/Documents`, `~/Desktop`) from a `launchd` background agent, grant Full Disk Access to the binary or wrapper terminal in **System Settings -> Privacy & Security**.

## 5. Optional `launchd` Loopback Agent

Save `~/Library/LaunchAgents/org.ure.daemon.plist`:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"
  "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>org.ure.daemon</string>
  <key>ProgramArguments</key>
  <array>
    <string>/usr/local/bin/ure</string>
    <string>serve</string>
    <string>--storage</string>
    <string>/Users/YOUR_USER/.local/share/ure</string>
    <string>--addr</string>
    <string>127.0.0.1:8420</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
</dict>
</plist>
```

Load and test:

```bash
launchctl load ~/Library/LaunchAgents/org.ure.daemon.plist
curl -fsS http://127.0.0.1:8420/v1/healthz
```
