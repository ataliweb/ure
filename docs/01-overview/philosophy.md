# Engineering Philosophy

Universal Recovery Engine (URE) is guided by seven non-negotiable engineering principles. Every pull request, protocol revision, and Architecture Decision Record (ADR) is evaluated against them.

## 1. Recovery Must Be Strictly Safer Than Failure

A recovery tool that can destroy the last known-good state is worse than having no recovery tool at all. Traditional copy-over-target scripts violate this invariant: if a process crashes (`SIGKILL`) or exhausts disk space halfway through overwriting `/srv/app/config`, the target is left torn and the recovery retry may snapshot garbage.

URE resolves this through **Write-Ahead Intent Journaling (WAIJ)** and **Two-Phase Staged Recovery**:

1. Record intent durably in `<storage>/journal/<op_id>.json`.
2. Pin or capture a `pre_recovery_checkpoint_id` safety baseline before mutating targets (unless the operator explicitly overrides with `--skip-safety`).
3. Extract, decrypt, decompress, and cryptographically verify every chunk into `<storage>/staging/<op_id>/`.
4. Swap verified artifacts into target paths.
5. Run post-recovery health probes (`--health-http`, `--health-tcp`, `--health-sqlite`).
6. Automatically roll back to the safety checkpoint if any mandatory probe fails.

## 2. Explicitness Over Magic

Covert background crawlers and implicit "back up everything" defaults lead to accidental secret capture, unpredictable storage explosions, and confused blast radii.

URE enforces explicit contracts:

- Resources are explicitly registered (`ure resource add --id ... --kind ... --path ...`).
- Excluded paths are declared with explicit globs (`--exclude`).
- Recovery mutations require explicit approval flags (`--approve`) when policy demands it.
- Untrusted backup manifests **never** trigger executable scripts or embedded health commands.
- Exit codes (`0..7`) unambiguously encode success, validation error, missing target, crypto failure, policy block, health-probe rollback, and lock contention.

## 3. Separate Integrity, Authenticity, Confidentiality, and Audit

Conflating cryptographic primitives creates fragile systems (e.g., assuming SHA-256 proves authorship, or assuming encryption prevents rollback replay). URE separates four distinct security layers:

| Layer | Question Answered | URE Mechanism |
| --- | --- | --- |
| **Integrity** | Were these bytes modified or corrupted? | `sha256` or `blake2b-256` digests over FastCDC chunks and manifests |
| **Authenticity** | Did a trusted key seal this manifest? | Detached Ed25519 signature (`.sig`) verified against trusted public key |
| **Confidentiality** | Can a stolen storage medium reveal plaintext? | Envelope AEAD (`aes-256-gcm` / `xchacha20-poly1305`) with external KEK |
| **Auditability** | Was recovery history edited or erased? | Append-only hash-chained ledger (`ure audit verify`) |

## 4. Untested Backups Are Not Backups

A checkpoint written successfully to disk proves only that bytes were serialized—not that they can be read, decrypted, assembled, verified against SQLite `PRAGMA integrity_check`, and booted under health checks within your RTO budget.

That is why **Isolated Recovery Rehearsal** (`ure recovery rehearsal <id>`) is a first-class core command, REST endpoint (`POST /v1/recovery/rehearsal`), and MCP tool (`ure_recovery_rehearsal`).

## 5. Honest Distributed Systems Boundaries

URE refuses to market impossible ACID guarantees across heterogeneous systems:

- **Local files**: Each file is replaced by an atomic rename next to its target after staged verification, whichever mount `<storage>` is on.
- **Many files**: Not one atomic step, but a journaled sequence that `ure doctor --heal` can undo.
- **Databases (SQLite / PostgreSQL)**: Point-in-time consistent snapshots, **not** retroactive erasure of replicated writes.
- **External APIs (payments, emails, webhooks)**: Governed strictly by **Distributed Sagas & Idempotent Compensations**, never disguised as disk rollbacks.

## 6. Zero-CGO Portability & Self-Contained Deployment

A recovery engine fails its mission if it cannot be compiled or deployed quickly onto a bare rescue container, air-gapped Linux server, Windows workstation, or macOS laptop. Using Go 1.26+ with `CGO_ENABLED=0` and pure-Go SQLite (`modernc.org/sqlite`), Zstandard (`klauspost/compress/zstd`), and PostgreSQL wire drivers (`pgx/v5`) eliminates C compiler dependencies while preserving a clean, language-independent v1 protocol (see [`ADR-001`](../13-design/architecture-decisions/ADR-001-zero-cgo-go-systems-core.md)).

## 7. Deterministic Safety for Autonomous AI Agents

Autonomous coding agents and operational bots execute mutations at machine speed with probabilistic reasoning. URE deliberately applies **zero LLM dependency** inside its safety path: glob confinement, deletion-count ceilings (`--max-deleted`), Shannon entropy deltas (`--max-entropy-delta`), WORM locks, and cryptographic verification are 100% deterministic.

## Related Documents

- [Introduction](introduction.md)
- [Non-Goals](non-goals.md)
- [Limitations](limitations.md)
- [Architecture Decision Records](../13-design/architecture-decisions/ADR-001-zero-cgo-go-systems-core.md)
