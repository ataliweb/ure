# Compatibility Matrix (`v0.1.0`)

Honest support status across operating systems, architectures, languages, storage backends, and cryptographic algorithms.

Status Legend: `SUPPORTED` | `PARTIAL` | `PLANNED`

## Operating Systems & Architectures (Core Binary `CGO_ENABLED=0`)

| Platform | Architecture | Build & CLI Status | Filesystem Notes |
| --- | --- | --- | --- |
| **Linux** | `amd64`, `arm64` | `SUPPORTED` | Atomic POSIX `rename(2)` per file, next to the target |
| **Windows** | `amd64`, `arm64` | `SUPPORTED` | Zero-CGO static `.exe`; quiesce open exclusive handles before swap on NTFS |
| **macOS** | `arm64`, `amd64` | `SUPPORTED` | Zero-CGO static binary; note default case-insensitive APFS |
| **Docker / Alpine / Distroless** | `amd64`, `arm64` | `SUPPORTED` | Minimal static container footprint |

## SDK Runtimes

| SDK | Path | Minimum Version | CLI-IPC Transport | HTTP REST v1 Transport |
| --- | --- | --- | --- | --- |
| **Go** | `pkg/uresdk/` | Go `1.26+` | Embedded / native | `SUPPORTED` |
| **Python** | `sdks/python/` | Python `3.10+` | `SUPPORTED` (sync & async) | `SUPPORTED` (sync & async) |
| **TypeScript / Node.js** | `sdks/typescript/` | Node.js `20+` | `SUPPORTED` | `SUPPORTED` |
| **PHP** | `sdks/php/` | PHP `8.1+` | `SUPPORTED` | `SUPPORTED` |

## Resource Adapters

| Kind | Status | Notes |
| --- | --- | --- |
| `file` | `SUPPORTED` | Regular files, metadata preservation, root confinement |
| `directory` | `SUPPORTED` | Sorted recursive walk, repeatable `--exclude` globs, symlink rejection |
| `sqlite` | `SUPPORTED` | Pure-Go `modernc.org/sqlite` online snapshot + `PRAGMA integrity_check` |
| `postgres` | `PARTIAL` | Rows and sequences via `--dsn`, no schema; tested in CI against PostgreSQL 16; validate on a staging cluster before production |
| `custom` | `SUPPORTED` | Extensible logical descriptor / Saga coordination |

## Storage Backends

| Layer | Backend | Status | Notes |
| --- | --- | --- | --- |
| **Metadata** | SQLite WAL (`metadata.db`) | `SUPPORTED` | Single-host / single-writer via `workspace.lock` |
| **Metadata** | PostgreSQL (`pgx/v5`) | `PARTIAL` | Set `URE_POSTGRES_DSN`; one writer per `<storage>`, no coordination between hosts |
| **Object CAS** | Local Sharded FS (`objects/<algo>/<2hex>/<2hex>/<digest>`) | `SUPPORTED` | Default self-contained backend |
| **Object CAS** | S3-Compatible (AWS S3 / MinIO / R2 / Ceph RGW) | `PARTIAL` | Set `URE_S3_*`; SigV4 and Object Lock tested against a mock server, not a live provider |

## Cryptography & Compression

| Feature | Options | Status |
| --- | --- | --- |
| **Hashing** | `sha256` (default), `blake2b-256` | `SUPPORTED` |
| **Compression** | `zstd` (default), `none` | `SUPPORTED` |
| **Envelope AEAD** | `none` (default), `aes-256-gcm`, `xchacha20-poly1305` | `SUPPORTED` |
| **Signatures** | Detached `Ed25519` (`.sig`) | `SUPPORTED` |
| **External KMS / HSM** | AWS KMS, Vault Transit, PKCS#11 | `PLANNED` |

## Wire & Agent Protocols

| Protocol | Version | Status |
| --- | --- | --- |
| **URE Storage & Wire Protocol** | `v1` | `SUPPORTED` |
| **HTTP REST API** | `/v1/*` + Prometheus `/v1/metrics` | `SUPPORTED` |
| **Model Context Protocol (MCP)** | JSON-RPC 2.0 over stdio (`11` tools) | `SUPPORTED` |
