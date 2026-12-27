# macOS Installation

Universal Recovery Engine (URE) builds natively as a Zero-CGO static binary on both Apple Silicon (`arm64`) and Intel (`amd64`) macOS hosts without requiring Xcode Command Line Tools C compilers for the Go build itself.

## 1. Prerequisites

- macOS 13 (Ventura) or newer recommended.
- Go `1.24+` (via official `.pkg` from `https://go.dev/dl/` or Homebrew: `brew install go`).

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

If you downloaded an unsigned release binary via a browser and macOS Gatekeeper quarantines it, first verify its SHA-256 checksum against `checksums.txt`, then remove the quarantine attribute if trusted:

```bash
shasum -a 256 -c checksums.txt --ignore-missing
xattr -d com.apple.quarantine /usr/local/bin/ure
```

## 4. APFS & macOS Filesystem Considerations

- **Case-Insensitive Default APFS**: Standard macOS APFS volumes are case-insensitive yet case-preserving. Avoid registering or renaming files that differ only in ASCII case (e.g., `Config.json` vs `config.json`) when sharing manifests between Linux and macOS hosts.
- **Same-Volume Storage**: Keep `./.ure` on the same APFS volume as registered directories to ensure atomic rename semantics during WAIJ Phase 2 swap.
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
