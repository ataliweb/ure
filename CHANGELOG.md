# Changelog

All notable changes to Universal Recovery Engine (URE) are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Planned
- Live integration suite for S3 Object Lock providers.
- Envelope KEK rotation tooling and external KMS/HSM providers.
- Published CI benchmark baselines with reproducible host hardware metadata.

## [0.1.0] - 2026-12-27

Initial public release of Universal Recovery Engine (URE), implementing the language-independent **URE v1 Wire, CLI, HTTP REST, MCP & Storage Protocol**.

### Added

#### Core Systems Engine & CLI (`cmd/ure`, `internal/`)
- Zero-CGO static Go 1.26+ binary (`CGO_ENABLED=0`) building cleanly across Windows (`bin/ure.exe`), Linux (`bin/ure`), and macOS (`bin/ure`) without external C/C++ compilers.
- Canonical storage layout under `<storage>` (default `./.ure`, override via `--storage` or `URE_STORAGE`): `config.json`, `api.token`, `workspace.lock`, `metadata.db`, `objects/<algo>/<2hex>/<2hex>/<digest>`, `manifests/`, `staging/`, `journal/`, and `keys/`.
- Global CLI flags (`--storage`, `--json`, `--quiet`/`-q`, `--verbose`/`-v`) and deterministic exit codes `0..7`.
- Full command suite: `init`, `status`, `keygen`, `resource`, `checkpoint`, `gc`, `history`, `recovery`, `tx`, `policy`, `agent guard`, `audit`, `doctor --heal`, `serve`, `mcp serve`, and `version`.
- Exclusive atomic workspace locking (`workspace.lock`, held as an operating-system lock and therefore never stale) and contention exit code `7` (`ERR_LOCKED`).

#### FastCDC Merkle-DAG Checkpoint Engine & Separated Storage
- Gear-hash FastCDC content-defined chunking for large files (`>= 64 KiB`) with small-file single-blob optimization (`< 64 KiB`).
- Transparent Zstandard (`zstd`) compression (configurable via `--compression zstd|none`).
- Separated metadata indexing (`metadata.db` via pure-Go SQLite WAL `modernc.org/sqlite`) and immutable content-addressed object storage (`objects/<algo>/<2hex>/<2hex>/<digest>`).
- Support for full and parent-linked incremental checkpoints (`--parent <id>`), tagging (`ure checkpoint tag`), structural diffs against another checkpoint or `working` state, deep verification, and mark-and-sweep garbage collection (`ure gc [--dry-run]`).

#### Two-Phase WAIJ Recovery Orchestrator & Isolated Rehearsal
- Write-Ahead Intent Journal (WAIJ) persisted to `<storage>/journal/<op_id>.json` before live target mutations.
- Two-phase staged restoration via `<storage>/staging/<op_id>/` with automatic pre-recovery safety checkpoint creation (unless `--skip-safety` is explicitly passed).
- Post-recovery health evaluation supporting HTTP (`--health-http`), TCP (`--health-tcp`), and SQLite integrity (`--health-sqlite`) probes, automatically rolling back on failure (exit code `6`, `ERR_HEALTH_CHECK_FAILED`).
- Zero-touch isolated recovery rehearsal (`ure recovery rehearsal <id> [--keep-sandbox]`) with empirical verification and RTO reporting.
- Crash reconciliation command (`ure doctor [--heal]`) to inspect and deterministically resolve interrupted journals and stale staging artifacts.

#### Distributed Sagas & Compensating Transactions
- Explicit transaction lifecycle commands (`tx begin`, `tx compensate`, `tx commit`, `tx abort`, `tx list`) with `--idempotency-key` support.
- Ordered compensation registration for `http`, `file_delete`, and `sql` steps executed in reverse order on abort.

#### Cryptography, Security & Ransomware Resilience
- Hash agility supporting `sha256` (default) and `blake2b-256`.
- Detached Ed25519 manifest signing and verification (`ure keygen`, `--sign-key`, `--pub-key`, `require_signed` policy).
- Envelope AEAD encryption (`aes-256-gcm` and `xchacha20-poly1305`) using external KEK derivation (Argon2id passphrase or key file) wrapping per-object 256-bit DEKs with Associated Data binding.
- Canonical path confinement rejecting `..` traversal and escaping symlinks.
- Append-only hash-chained audit ledger (`audit list`, `audit verify`, `audit export`).
- Policy-as-code controls (`policy show`, `policy set`) including `--require-approval`, `--max-recoveries-per-hour`, `--retain-count`, `--retain-max-age-hours`, `--require-signed`, `--max-entropy-delta`, and `--immutable-glob`.
- WORM retention locks (`--worm-hours`) blocking premature deletion with exit code `5` (`ERR_WORM_LOCKED`).

#### AI Agent Containment & Model Context Protocol (MCP)
- Native MCP JSON-RPC 2.0 server over stdio (`ure mcp serve`) exposing `ure_status`, `ure_resource_list`, `ure_resource_add`, `ure_checkpoint_create`, `ure_checkpoint_list`, `ure_checkpoint_diff`, `ure_checkpoint_verify`, `ure_recovery_plan`, `ure_recovery_rehearsal`, `ure_recovery_execute`, and `ure_audit_verify`.
- Deterministic agent sandbox wrapper (`ure agent guard`) with `--deny-glob`, `--max-deleted`, `--max-entropy-delta`, and `--auto-revert` blast-radius enforcement.

#### HTTP REST v1 API & Polyglot SDKs
- Loopback-bound daemon (`ure serve --addr 127.0.0.1:8420`) with auto-generated `0600` `<storage>/api.token` (or `URE_API_TOKEN`), optional TLS (`--tls-cert`, `--tls-key`), unauthenticated `GET /v1/healthz`, authenticated `/v1/...` REST surface, and Prometheus metrics at `GET /v1/metrics`.
- Native Go SDK (`pkg/uresdk/`), Python 3.10+ SDK (`sdks/python/`), TypeScript / Node.js 20+ SDK (`sdks/typescript/`), and PHP 8.1+ SDK (`sdks/php/`) implementing aligned method semantics and `0..7` error mapping.

#### Documentation & Open-Source Governance
- Complete English technical documentation suite (`docs/01-overview/` through `docs/13-design/`), including 12 Architecture Decision Records (`ADR-001` through `ADR-012`).
- Root governance files: `LICENSE` (Apache-2.0), `CODE_OF_CONDUCT.md` (Contributor Covenant v2.1), `SECURITY.md`, `CONTRIBUTING.md`, `ROADMAP.md`, `CHANGELOG.md`, and `CITATION.cff`.

#### Completed before the release
- `ure checkpoint prune [--dry-run] [--yes]` applies the retention policy.
- `ure serve --init`, now the default of the Docker image; `ure mcp serve --allow-approve`; `--pub-key` for rehearsals.
- `URE_MASTER_KEY_FILE`, which was documented but not implemented.
- `expected_status` for HTTP health checks; type names for the Go SDK so that other modules can use it.
- S3: `--worm-hours` extends Object Lock on reused chunks.
- `ure checkpoint create --resource`, `ure policy set --clear-immutable-globs`, `ure audit verify --expect-head`; HTTP `POST /v1/checkpoints/prune`, `POST /v1/doctor`, `resource_ids`, `expect_head`.
- `URE_TRUSTED_PUBKEY`; `key_check` in `config.json`, so a wrong passphrase is refused at once.
- Go SDK: `DeleteCheckpoint`, `PruneCheckpoints`, `GC`, `Doctor`, `History`, `GetPolicy`, `SetPolicy`, `ListAudit`, and typed `*uresdk.Error`.
- Audit events `recovery.start` and `recovery.refused`; `tx.compensate` records the target.
- CI: PostgreSQL server, live `ure serve` tests for the SDKs, container smoke test.

### Changed

Compared with builds made from source before the release:

- The repository and Go module path are now `github.com/ataliweb/ure`; Go SDK users must update their imports.
- The HTTP API rejects unknown JSON fields with `400`. `PUT /v1/policy` keeps the fields you leave out.
- MCP agents can no longer approve their own recovery unless the operator allows it.
- PostgreSQL snapshots use format `ure-pg-logical-v2`; `v1` snapshots are refused because they could lose data.
- `ure init` on an existing workspace is refused if hash, cipher or compression differ. `ure keygen` never overwrites keys.
- **Recovery writes to the registered path**, not the path in the manifest. A resource that is no longer registered is refused.
- `immutable_globs` now also applies to recovery: changing a matching file needs `--approve`.
- The idempotency key of a finished transaction is refused; use a new key for each attempt.
- `ure init` chooses `aes-256-gcm` when a key is set in the environment.
- `ure checkpoint prune` refuses to run when data looks mass-encrypted, like `ure gc`.
- PostgreSQL snapshots never use `pg_dump` or `psql`. They hold rows and sequences, not the schema.
- `ure doctor` exits `1` when the workspace is unhealthy.
- `ure agent guard` removes all `URE_*` variables and ends leftover processes of the command.
- Go SDK: `Rehearse` takes a `RehearseRequest`; `AbortTransaction` returns an `AbortResult`.
- `ure doctor --heal` exits `1` if something stays unresolved.
- SDKs have no short default timeouts any more, and report a failed automatic rollback instead of hiding it.

### Fixed

Also compared with builds made from source before the release:

- Recovery: a crash, cancellation or error in the middle of the swap could lose live files or delete the backups needed for the rollback; `doctor` could report success without having restored anything.
- Rollback now restores deleted directories, symlinks, modification times, SQLite side files and PostgreSQL.
- Workspace lock: a stale or stolen lock file could let two writers in.
- `agent guard` did not revert when the agent deleted the whole directory, and passed URE secrets on to the agent.
- SDKs over HTTP: `exclude`, signing key, public key and health check options were sent under names the server ignored, so checkpoints were unsigned and signatures unchecked.
- Symlinks and Windows junctions between the resource root and a file could redirect capture, recovery and rollback out of the root.
- A manipulated manifest or journal could make recovery or rollback write to paths outside the resources.
- A registered directory containing `.ure` captured the token and signing key, and recovery could overwrite the workspace. If you did that with an earlier build, replace the token and the key.
- SQLite: capture changed the journal mode of the live database and fell back to copying the raw file when it was locked.
- A damaged chunk was kept as a duplicate, so later checkpoints of the same data could not be restored either.
- Audit: the correlation ID was not covered by the hash chain. Passwords in quotes or containing `@` were not masked.
- Moving `<storage>` broke the stored manifest paths. SQLite files lost their mode on recovery.
- PHP SDK: HTTP errors with an error code crashed with a `TypeError`; large `stderr` output could hang the CLI transport.
- npm package: entry points pointed to TypeScript sources that Node.js does not load from `node_modules`.

### Security
- Enforced strict Bearer token authentication on all HTTP REST v1 routes except `GET /v1/healthz`.
- Disabled execution of restored files and prohibited embedded shell commands inside checkpoint manifests.
- Added automated secret scrubbing across logs and audit exports.

[Unreleased]: https://github.com/ataliweb/ure/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/ataliweb/ure/releases/tag/v0.1.0
