# Contributing to Universal Recovery Engine (URE)

Thank you for contributing to Universal Recovery Engine (URE). Every pull request—whether it hardens a crash-recovery state transition, optimizes FastCDC chunking, adds a storage adapter, improves an SDK, or sharpens bilingual documentation—must preserve URE's core guarantees of deterministic recovery, cryptographic integrity, and zero-CGO portability.

## Before You Start

1. Read our [Code of Conduct](CODE_OF_CONDUCT.md) and [Security Policy](SECURITY.md).
2. Review the canonical protocol contract in [`docs/13-design/protocol-specification.md`](docs/13-design/protocol-specification.md) and existing Architecture Decision Records in [`docs/13-design/architecture-decisions/`](docs/13-design/architecture-decisions/).
3. Search existing issues and pull requests before proposing major architectural changes. Any change affecting the on-disk format, wire protocol, exit codes (`0..7`), REST routes (`/v1/...`), or cryptographic primitives requires an **ADR** before merging.

## Development Environment Setup

### Core Engine (Go 1.26+, Zero-CGO)

URE deliberately uses `CGO_ENABLED=0` with pure-Go SQLite (`modernc.org/sqlite`), pure-Go PostgreSQL (`github.com/jackc/pgx/v5`), and pure-Go Zstandard (`klauspost/compress/zstd`). No GCC, Clang, or MSVC toolchain is required.

| Tool | Minimum Version | Purpose |
| --- | --- | --- |
| Go | `1.26+` | Core engine, CLI (`cmd/ure`), Go SDK (`pkg/uresdk`) |
| Python | `3.10+` | Python SDK (`sdks/python/`), E2E & MCP verification |
| Node.js | `20+` | TypeScript / Node.js SDK (`sdks/typescript/`) |
| PHP | `8.1+` | PHP SDK (`sdks/php/`), Composer validation |
| Git | `2.40+` | Source control and release tagging |
| Docker | Optional | Containerized build & PostgreSQL/MinIO integration tests |

Verify your local toolchain:

```bash
go version
python3 --version
node --version
php --version
```

On Windows PowerShell:

```powershell
go version
python --version
node --version
php --version
```

## Build & Test Commands

### 1. Core Go Engine (`github.com/universal-recovery-engine/ure`)

Build the static binary:

```bash
# Linux / macOS
CGO_ENABLED=0 go build -trimpath -o bin/ure ./cmd/ure
```

```powershell
# Windows (PowerShell)
$env:CGO_ENABLED = "0"
go build -trimpath -o bin/ure.exe ./cmd/ure
```

Run static checks, unit tests, race detection (when CGO is available on Linux/macOS CI), and benchmarks:

```bash
go vet ./...
go test -v ./...
go test -race ./...            # Run on platforms with a C compiler for race detector
go test -bench=. -benchmem ./...
```

### 2. Python SDK (`sdks/python/`)

The Python SDK has zero mandatory third-party runtime dependencies.

```bash
make test-python
# or, with an up-to-date bin/ure:
URE_BINARY="$PWD/bin/ure" python3 -m unittest discover -s sdks/python/tests -v
```

Without `URE_BINARY` the tests that need a running server are skipped. The same holds for the other SDKs.

### 3. TypeScript / Node.js SDK (`sdks/typescript/`)

```bash
cd sdks/typescript
npm ci
npm run build
npm test
```

### 4. PHP SDK (`sdks/php/`)

```bash
cd sdks/php
composer validate --strict
composer install
composer test
```

## Repository Structure & Ownership

| Path | Contents |
| --- | --- |
| `cmd/ure/` | `ure` CLI entrypoint, subcommand routing, flag parsing, exit-code mapping (`0..7`) |
| `internal/` | Core engine modules: FastCDC chunker, Merkle manifest builder, CAS & SQLite WAL metadata stores, WAIJ 12-state recovery orchestrator, crypto/AEAD/Ed25519, policy engine, audit ledger, HTTP v1 server, MCP JSON-RPC 2.0 server |
| `pkg/uresdk/` | Native Go SDK client (embedded and HTTP modes) |
| `sdks/python/` | Python 3.10+ SDK (`RecoveryEngine`, `AsyncRecoveryEngine`) |
| `sdks/typescript/` | TypeScript / Node.js 20+ SDK |
| `sdks/php/` | PHP 8.1+ PSR-4 SDK (`Ure\RecoveryEngine`) |
| `docs/` | Complete English technical documentation suite (`01-overview` .. `13-design`) |
| `docs/tr/` | Turkish technical documentation suite |

## Coding Standards

1. **Error Handling & Exit Codes**: Map every failure explicitly to one of the canonical exit codes (`0..7`) and structured error codes (`ERR_INTERNAL`, `ERR_IO`, `ERR_INVALID_INPUT`, `ERR_CONFIG`, `ERR_NOT_FOUND`, `ERR_INTEGRITY`, `ERR_SIGNATURE`, `ERR_CRYPTO`, `ERR_POLICY`, `ERR_APPROVAL_REQUIRED`, `ERR_WORM_LOCKED`, `ERR_HEALTH_CHECK_FAILED`, `ERR_LOCKED`).
2. **Crash Safety**: Every mutating recovery step must append its intent to `<storage>/journal/<op_id>.json` before modifying target paths. Never overwrite live state before verifying staged artifacts.
3. **Cryptographic Hygiene**: Use only standard or well-audited libraries (`crypto/ed25519`, `crypto/aes`, `crypto/sha256`, `golang.org/x/crypto`). Never introduce custom ciphers, nonce reuse, or non-constant-time token comparisons.
4. **Path Confinement**: Validate all restored paths against registered resource roots; reject `..` traversal and escaping symlinks.
5. **No Silent Placeholders**: Do not merge stubs claiming completion, fabricated benchmark figures, or untested error paths.
6. **Bilingual Parity**: When adding a user-facing CLI flag, REST endpoint, or MCP tool, update the English docs under `docs/` and flag the corresponding Turkish guide under `docs/tr/` for synchronization.

For deeper language-specific rules, see [`docs/10-development/coding-standards.md`](docs/10-development/coding-standards.md).

## Pull Request Workflow

1. Fork the repository and create a feature branch from `main` (e.g., `feat/s3-object-lock-headers`, `fix/waij-cross-device-rename`, `docs/adr-013-...`).
2. Keep commits focused, atomic, and well-described (Conventional Commits recommended: `feat:`, `fix:`, `security:`, `docs:`, `test:`, `perf:`, `chore:`).
3. Add automated tests covering the happy path, boundary conditions, and relevant adversarial/failure cases (see [`docs/10-development/testing.md`](docs/10-development/testing.md)).
4. Update `CHANGELOG.md` under `[Unreleased]` for user-visible changes.
5. Verify all relevant build and test suites pass locally before opening the PR.
6. Complete every checkbox in `.github/PULL_REQUEST_TEMPLATE.md`.

## Architecture Decision Record (ADR) Workflow

When proposing a change that alters wire formats, storage layouts, cryptographic choices, state machine transitions, or cross-SDK contracts:

1. Copy the structure of an existing ADR in `docs/13-design/architecture-decisions/`.
2. Number sequentially (`ADR-013-<slug>.md`).
3. Include **Status** (`Proposed` / `Accepted` / `Superseded`), **Context**, **Decision**, **Alternatives Considered**, **Consequences** (positive, negative, neutral), and **Security & Compatibility Impact**.
4. Link the ADR from the pull request description and update `docs/13-design/protocol-specification.md` if the v1 contract evolves.

## Reporting Bugs vs Security Issues

- Use GitHub Issues (`.github/ISSUE_TEMPLATE/bug_report.yml` or `feature_request.yml`) for non-security defects and enhancements.
- **Never** file security vulnerabilities publicly; follow [`SECURITY.md`](SECURITY.md).

## Licensing

By contributing to Universal Recovery Engine, you agree that your contributions will be licensed under the [Apache License, Version 2.0](LICENSE).
