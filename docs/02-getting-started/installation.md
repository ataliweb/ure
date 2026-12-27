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
| **Go** | `1.24+` | Compiling `cmd/ure` (`CGO_ENABLED=0`) and Go SDK |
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

## Verifying Your Installation

Run `ure version --json` to confirm the binary executes cleanly and reports protocol version `v1`:

```json
{
  "version": "0.1.0",
  "protocol": "v1",
  "go_version": "go1.24.x",
  "os": "linux",
  "arch": "amd64"
}
```

*(Exact `go_version`, `os`, and `arch` reflect your host build environment.)*

## Storage Placement Recommendation

When initializing a workspace with `ure init --storage <dir>`, place `<storage>` on the **same filesystem mount** as your primary protected resources whenever possible. This enables atomic same-device rename during Phase 2 of WAIJ recovery instead of falling back to cross-device copy-and-verify.

For air-gapped or ransomware-hardened setups, pair local storage with off-host replication to S3-compatible storage (see [S3-Compatible Storage](../06-integrations/s3-compatible-storage.md)).

## Next Steps

- [Initialize Your First Project](first-project.md)
- [Create Your First Checkpoint](first-checkpoint.md)
- [Execute Your First Safe Recovery](first-recovery.md)
