# ADR-001: Zero-CGO Go 1.26+ Systems Core

- **Status**: Accepted
- **Date**: 2026-12-27
- **Deciders**: URE Architecture Maintainers

## Context

Universal Recovery Engine (URE) must compile and run reliably across **Windows, Linux, and macOS** (`amd64` and `arm64`), in air-gapped rescue environments, minimal containers (`alpine` / `distroless`), and developer laptops without demanding heavy external C/C++ toolchains (`gcc`, `clang`, `msvc`, `libsqlite3-dev`, OpenSSL headers).

The principal systems-language candidates evaluated were **Rust** and **Go (with `CGO_ENABLED=0`)**.

## Decision

Implement the reference URE Core Engine (`github.com/universal-recovery-engine/ure`, `0.1.0`) in **Go 1.26+ compiled strictly with `CGO_ENABLED=0`**, using pure-Go dependencies across the entire critical path:

- **SQLite WAL Metadata & Adapter**: `modernc.org/sqlite` (zero-CGO transpiled SQLite).
- **PostgreSQL Wire Driver**: `github.com/jackc/pgx/v5` (pure-Go).
- **Zstandard Compression**: `github.com/klauspost/compress/zstd` (pure-Go).
- **Cryptography**: Go stdlib (`crypto/sha256`, `crypto/aes`, `crypto/cipher`, `crypto/ed25519`, `crypto/rand`, `crypto/subtle`) + `golang.org/x/crypto` (`blake2b`, `argon2`, `chacha20poly1305`).
- **Observability**: Go stdlib `log/slog` and Prometheus text exposition.

Critically, the engine implements the **language-independent URE v1 Wire & Storage Protocol** (`ADR-002`), ensuring a clean-room secondary implementation in **Rust** can interoperate identically with existing v1 workspaces and polyglot SDKs in the future.

## Alternatives Considered

| Criterion | Zero-CGO Go 1.26+ | Rust (`rustc` + Cargo) | C / C++ |
| --- | --- | --- | --- |
| **Cross-platform static builds** | Single env flag (`CGO_ENABLED=0 GOOS=... GOARCH=...`) produces static binaries without C linkers | Strong on Linux musl, but Windows MSVC/MinGW linkers and OpenSSL/SQLite C crates frequently introduce toolchain friction | Highest cross-platform build complexity & linker fragility |
| **Memory safety** | Garbage-collected memory safety; zero buffer overflows / use-after-free | Compile-time ownership memory safety without GC pauses | Manual memory management; high CVEs risk in archive/parser code |
| **Pure SQLite / Zstd / TLS stack** | Mature pure-Go ecosystem (`modernc.org/sqlite`, `pgx/v5`, `klauspost/compress`, stdlib `crypto/tls`) | `rusqlite`/`zstd-sys` often compile C sources requiring C compiler toolchains | Native C deps; dynamic linking pitfalls |
| **Peak tail latency / RAM** | Bounded streaming buffers (`O(chunk_size)`); modest GC overhead | Lowest deterministic RAM & zero GC pauses | Highest theoretical speed, highest defect cost |
| **Compile & iteration speed** | Very fast cold/incremental builds across OSes | Slower cold compiles across heavy async/crypto dependency trees | Moderate to slow |

## Consequences

### Positive
- Deterministic zero-CGO builds succeed out of the box on Windows PowerShell, Linux, and macOS with zero C/C++ compiler installation.
- Tiny container runtime footprint (`scratch`/`distroless`/`alpine`).
- Rapid cross-compilation for `linux/amd64`, `linux/arm64`, `windows/amd64`, `windows/arm64`, `darwin/amd64`, `darwin/arm64`.
- Built-in memory safety protects manifest parsers, HTTP REST server, and MCP JSON-RPC handlers.

### Negative
- Garbage collection introduces small non-zero heap overhead compared to a hand-tuned Rust engine (mitigated via bounded streaming buffers and chunk pooling).
- Pure-Go `modernc.org/sqlite` carries a slight CPU overhead relative to native C `libsqlite3`, acceptable for metadata indexing workloads.
- Go's `-race` detector itself requires CGO on Linux/macOS CI runners, though production binaries ship with `CGO_ENABLED=0`.

### Neutral
- Does not lock the project permanently to Go: `ADR-002` keeps storage, crypto, CLI, HTTP REST, and MCP contracts strictly language-independent so a future Rust engine can share the exact v1 conformance suite.
