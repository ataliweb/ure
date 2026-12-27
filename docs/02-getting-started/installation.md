# Installation Overview

Universal Recovery Engine (URE) distributes as a **single Zero-CGO static binary** (`ure` on Linux/macOS, `ure.exe` on Windows) with zero external runtime dependencies—no C compiler, no libsqlite3 shared library, no daemon required for local CLI operations.

## Platform Guides

| Platform | Binary Output | Guide |
| --- | --- | --- |
| **Linux** (`amd64` / `arm64`) | `bin/ure` | [Linux Installation](linux-installation.md) |
| **Windows** (`amd64` / `arm64`) | `bin/ure.exe` | [Windows Installation](windows-installation.md) |
| **macOS** (`arm64` Apple Silicon / `amd64`) | `bin/ure` | [macOS Installation](macos-installation.md) |
| **Docker / Containers** | `/usr/local/bin/ure` | [Docker Installation](docker-installation.md) |

## Prerequisites (Building from Source)

| Component | Minimum Version | Required For |
| --- | --- | --- |
| **Go** | `1.26+` | Compiling `cmd/ure` (`CGO_ENABLED=0`) and Go SDK |
| **Git** | `2.40+` | Cloning source |
| **Python** (optional) | `3.10+` | Python SDK (`sdks/python/`) |
| **Node.js** (optional) | `20+` | TypeScript / Node.js SDK (`sdks/typescript/`) |
| **PHP** (optional) | `8.1+` | PHP SDK (`sdks/php/`) |

## Quickest Source Build

```bash
git clone https://github.com/universal-recovery-engine/ure.git
cd ure
CGO_ENABLED=0 go build -trimpath -o bin/ure ./cmd/ure
./bin/ure version
```

On Windows PowerShell:

```powershell
git clone https://github.com/universal-recovery-engine/ure.git
cd ure
$env:CGO_ENABLED = "0"
go build -trimpath -o bin/ure.exe ./cmd/ure
.\bin\ure.exe version
```

## Release Archives

Each GitHub Release contains these files (example for `v0.1.0`):

| File | Content |
| --- | --- |
| `ure_0.1.0_linux_amd64.tar.gz`, `ure_0.1.0_linux_arm64.tar.gz` | `ure` for Linux |
| `ure_0.1.0_darwin_amd64.tar.gz`, `ure_0.1.0_darwin_arm64.tar.gz` | `ure` for macOS (Intel, Apple Silicon) |
| `ure_0.1.0_windows_amd64.zip`, `ure_0.1.0_windows_arm64.zip` | `ure.exe` for Windows |
| `SHA256SUMS.txt` | Checksums of the **archives**, not of the binaries inside them |
| `SHA256SUMS.txt.sigstore.json` | Sigstore signature of `SHA256SUMS.txt` |

An archive holds one directory with its own name, for example `ure_0.1.0_linux_amd64/ure`. The platform guides show how to verify and unpack it.

## Verifying Your Installation

Run `ure version --json` to confirm the binary executes cleanly and reports protocol version `v1`:

```json
{
  "build_date": "unknown",
  "commit": "dev",
  "engine": "go-static-zero-cgo",
  "protocol_version": "v1",
  "version": "0.1.0"
}
```

*(Release binaries and `make build` also fill in `commit` and `build_date`.)*

## Storage Placement Recommendation

`<storage>` may be on any local filesystem. URE copies every restored file next to its target and renames it there, so each file is replaced atomically whether or not `<storage>` is on the same filesystem. Leave enough free space on both sides: `<storage>` holds staged files and backups during a recovery, and each target filesystem needs room for the largest restored file.

A `<storage>` on another disk also survives the loss of the disk with your data. For air-gapped or ransomware-hardened setups, pair local storage with off-host replication to S3-compatible storage (see [S3-Compatible Storage](../06-integrations/s3-compatible-storage.md)).

## Next Steps

- [Initialize Your First Project](first-project.md)
- [Create Your First Checkpoint](first-checkpoint.md)
- [Execute Your First Safe Recovery](first-recovery.md)
