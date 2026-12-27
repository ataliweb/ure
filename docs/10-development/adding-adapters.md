# Adding Resource & Storage Adapters

URE separates core recovery orchestration from concrete storage backends and resource types. Follow this contract when implementing a new `ResourceAdapter` (e.g., MySQL, MongoDB, Redis RDB) or `ObjectStore` (e.g., Azure Blob, GCS).

## 1. Required Lifecycle Contract (`ResourceAdapter`)

Every new resource adapter registered under a new `--kind` must implement:

1. **Validate**: Parse descriptor (`id`, `kind`, `path`, `excludes`, `dsn`), verify permissions/safety, reject traversal or illegal options (`ERR_INVALID_INPUT`, exit `2`).
2. **Capture**: Emit a point-in-time consistent stream of normalized relative file entries (sorted lexicographically) for FastCDC chunking. Never read hot mutable database files naively without a consistent snapshot barrier.
3. **Verify / Rehearse**: Materialize entries into an isolated temporary sandbox directory and run backend-specific integrity assertions (analogous to SQLite `PRAGMA integrity_check`).
4. **Stage & Restore**: Write verified bytes into `<storage>/staging/<op_id>/`, enforce root confinement, swap safely, and preserve rollback compatibility with pinned `pre_recovery_checkpoint_id`.

## 2. Security Checklist for New Adapters

- [ ] Reject `..` path traversal, null bytes, and escaping symlinks.
- [ ] Redact DSN passwords, API keys, and tokens in errors, `resource list`, and audit payloads.
- [ ] Never execute scripts or binaries embedded inside restored snapshots.
- [ ] Bound RAM usage using streaming I/O (do not `ReadAll` multi-GB dumps).
- [ ] Respect `context.Context` cancellation cleanly.
- [ ] Do not introduce CGO dependencies.

## 3. Required Storage Backend Contract (`ObjectStore`)

New CAS object backends must preserve:
- Content-addressed immutable PUT/GET/HEAD keyed by `<algo>/<2hex>/<2hex>/<digest>`.
- Idempotent PUT (identical digest already exists -> safe no-op).
- Optional immutability/Object Lock retention header plumbing where the backend supports WORM.
- TLS verification enabled by default (no `InsecureSkipVerify`).

## 4. Required Test Suite

Before submitting a PR adding an adapter:
1. Unit tests covering capture -> diff -> verify -> restore round-trip.
2. Corruption test (bit-flip chunk -> exit `4`).
3. Path traversal adversarial test.
4. Empty/missing target handling (exit `3`).
5. Integration test gated cleanly via environment flag if it requires an external service (e.g., Dockerized database/object store).

## 5. Documentation & Protocol Updates

Update:
- [`docs/03-architecture/adapter-system.md`](../03-architecture/adapter-system.md)
- New integration guide in `docs/06-integrations/`
- [`docs/11-reference/compatibility-matrix.md`](../11-reference/compatibility-matrix.md)
- Draft an ADR if introducing a new manifest field or storage schema revision.
